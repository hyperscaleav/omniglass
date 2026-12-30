package api_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/jackc/pgx/v5"
)

// The connections a switch proposes, driven over the approvals routes (#4167).
// Discovery itself is the storage tier's to prove (approval_connections_test.go);
// here proposals are written as a pass writes them.

type proposedWire struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Subject struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
	} `json:"subject"`
	Upstream struct {
		Name string `json:"name"`
	} `json:"upstream"`
	Choices []struct {
		Name string `json:"name"`
	} `json:"choices"`
	MatchedOn  *struct{} `json:"matched_on"`
	Connection *struct {
		Kind     string `json:"kind"`
		Port     string `json:"upstream_port"`
		Evidence []struct {
			Table string `json:"table"`
			Port  string `json:"port"`
		} `json:"evidence"`
		Ends []struct {
			RelationshipID string `json:"relationship_id"`
			Port           string `json:"upstream_port"`
		} `json:"ends"`
		AlsoProposed []struct {
			Name string `json:"name"`
		} `json:"also_proposed"`
	} `json:"connection"`
	CanApprove bool          `json:"can_approve"`
	Missing    []missingWire `json:"missing"`
}

// proposedE2E is a building with a switch in its closet and two rooms: a bar
// and a camera in one, a secret panel in the other. The switch proposes each on
// a port.
type proposedE2E struct {
	*dependencyE2E
	conn *pgx.Conn
}

func newProposedE2E(t *testing.T) *proposedE2E {
	f := &proposedE2E{dependencyE2E: newDependencyE2E(t)}
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(f.ctx) })
	f.conn = conn
	for _, l := range []string{"closet", "room-1", "room-2"} {
		if err := conn.QueryRow(f.ctx, `insert into location (name, location_type) select $1, id from location_type order by name limit 1 returning id::text`, l).Scan(new(string)); err != nil {
			t.Fatalf("location %s: %v", l, err)
		}
	}
	for _, c := range [][3]string{{"sw-1", "closet", ""}, {"bar-1", "room-1", "ge1"}, {"cam-1", "room-1", "ge2"}, {"secret-panel", "room-2", "ge3"}} {
		f.component(c[0], f.display)
		f.ids[c[0]] = entityID(t, f.c, f.owner, "/components", c[0])
		if _, err := conn.Exec(f.ctx, `update component set location_id = (select id from location where name = $2) where name = $1`, c[0], c[1]); err != nil {
			t.Fatalf("place %s: %v", c[0], err)
		}
		if c[2] != "" {
			f.propose(c[0], c[2])
		}
	}
	return f
}

func (f *proposedE2E) propose(comp, port string) {
	f.t.Helper()
	if err := storagetest.ProposeNetworkLink(f.ctx, f.conn, f.ids["sw-1"], port, f.ids[comp]); err != nil {
		f.t.Fatalf("propose %s: %v", comp, err)
	}
}

func (f *proposedE2E) at(location string) string {
	f.t.Helper()
	return entityID(f.t, f.c, f.owner, "/locations", location)
}

func (f *proposedE2E) items(tok, query string) []proposedWire {
	f.t.Helper()
	var w struct {
		Approvals []proposedWire `json:"approvals"`
	}
	mustJSON(f.t, f.c.do(tok, http.MethodGet, "/approvals?kind=proposed_connection"+query, nil, http.StatusOK), &w)
	return w.Approvals
}

func proposedOn(items []proposedWire) string {
	var out []string
	for _, a := range items {
		out = append(out, a.Choices[0].Name+"@"+a.Subject.Name)
	}
	slices.Sort(out)
	return strings.Join(out, ",")
}

// decide sends every item to :approve or :reject in one request, and returns
// what became of each, by the component it is about.
func (f *proposedE2E) decide(tok, verb string, items []proposedWire) (map[string]string, string) {
	f.t.Helper()
	ids := make([]string, len(items))
	asked := make([]map[string]any, len(items))
	for i, a := range items {
		ids[i], asked[i] = a.ID, map[string]any{"id": a.ID}
	}
	body := map[string]any{"items": asked}
	if verb == "reject" {
		body = map[string]any{"ids": ids}
	}
	raw := f.c.do(tok, http.MethodPost, "/approvals:"+verb, body, http.StatusOK)
	var res approvalResults
	mustJSON(f.t, raw, &res)
	out := map[string]string{}
	for i, r := range res.Results {
		out[items[i].Choices[0].Name] = strings.TrimSpace(r.Outcome + " " + r.Reason)
	}
	return out, string(raw)
}

func TestASwitchesConnectionsAreApprovedTogetherOverHTTP(t *testing.T) {
	t.Parallel()
	f := newProposedE2E(t)
	items := f.items(f.owner, "&upstream=sw-1")
	if proposedOn(items) != "bar-1@ge1,cam-1@ge2,secret-panel@ge3" {
		t.Fatalf("pending = %s", proposedOn(items))
	}
	a := items[slices.IndexFunc(items, func(a proposedWire) bool { return a.Choices[0].Name == "bar-1" })]
	if a.Kind != "proposed_connection" || a.Subject.Kind != "port" || a.Upstream.Name != "sw-1" || !a.CanApprove || a.MatchedOn != nil || a.Connection == nil ||
		a.Connection.Kind != "network-link" || a.Connection.Port != "ge1" || len(a.Connection.Evidence) != 1 || a.Connection.Evidence[0].Table != "lldpRemTable" || len(a.Connection.Ends) != 0 {
		t.Fatalf("the bar's item = %+v, connection %+v", a, a.Connection)
	}
	if l := f.connections(f.owner, "bar-1"); len(l) != 0 {
		t.Fatalf("a pending item is a connection already: %+v", l)
	}
	if got := proposedOn(f.items(f.owner, "&component=cam-1")); got != "cam-1@ge2" {
		t.Errorf("the camera's = %s", got)
	}
	if got := proposedOn(f.items(f.owner, "&location=room-1")); got != "bar-1@ge1,cam-1@ge2" {
		t.Errorf("the room's = %s", got)
	}
	done, _ := f.decide(f.owner, "approve", items)
	if done["bar-1"] != "approved" || done["cam-1"] != "approved" || done["secret-panel"] != "approved" {
		t.Fatalf("approving them all = %v", done)
	}
	l := f.connections(f.owner, "bar-1")
	if len(l) != 1 || l[0].Upstream != "sw-1" || l[0].UpstreamPort != "ge1" || l[0].By != "proposal" {
		t.Fatalf("the bar's connections = %+v, want sw-1 on ge1, by a proposal", l)
	}

	// Seen on another port, it is a move, and says which connection it ends.
	f.propose("bar-1", "ge7")
	items = f.items(f.owner, "")
	if len(items) != 1 || len(items[0].Connection.Ends) != 1 || items[0].Connection.Ends[0].RelationshipID != l[0].ID || items[0].Connection.Ends[0].Port != "ge1" {
		t.Fatalf("the move = %+v", items)
	}
	if done, _ := f.decide(f.owner, "approve", items); done["bar-1"] != "approved" {
		t.Fatalf("approving the move = %v", done)
	}
	if l := f.connections(f.owner, "bar-1"); len(l) != 1 || l[0].UpstreamPort != "ge7" {
		t.Fatalf("after the move the bar's connections = %+v, want ge7 alone", l)
	}

	// The routes proposals had are gone.
	for _, path := range []string{"/dependency-proposals", "/dependency-proposals/" + f.ids["bar-1"] + ":accept"} {
		if st, _ := f.c.send(f.owner, http.MethodGet, path, nil); st != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, st)
		}
	}
}

// Someone with every right in one room, and none on the switch, learns nothing
// from what the switch proposes there until they may see the switch. Once they
// may, they are told the rights they lack on it. What is proposed in the other
// room is never told them, by the list, a refusal or a count.
func TestSomeoneScopedToOneRoomOverHTTP(t *testing.T) {
	t.Parallel()
	f := newProposedE2E(t)
	all := f.items(f.owner, "")
	// A location grant reads and builds what is placed there; editing it takes a
	// grant on the component (#10).
	room := []grant{{role: "operator", scopeKind: "location", scopeID: f.at("room-1")},
		{role: "operator", scopeKind: "component", scopeID: f.ids["bar-1"]}, {role: "operator", scopeKind: "component", scopeID: f.ids["cam-1"]}}
	silent := func(who, raw string, names ...string) {
		t.Helper()
		for _, n := range names {
			if strings.Contains(raw, n) || strings.Contains(raw, f.ids[n]) {
				t.Errorf("%s is told of %s: %s", who, n, raw)
			}
		}
	}

	roomOnly := userWithGrants(t, f.ctx, f.dsn, "room-only", room)
	if raw := string(f.c.do(roomOnly, http.MethodGet, "/approvals", nil, http.StatusOK)); !strings.Contains(raw, `"approvals":[]`) {
		t.Errorf("someone who cannot see the switch lists %s", raw)
	}
	for _, verb := range []string{"approve", "reject"} {
		done, raw := f.decide(roomOnly, verb, all)
		silent("someone who cannot see the switch", raw, "sw-1", "bar-1", "cam-1", "secret-panel")
		if done["bar-1"] != done["secret-panel"] || !strings.HasPrefix(done["bar-1"], "refused it is gone, or outside") {
			t.Errorf("%s with the switch out of view = %v, want one answer for all", verb, done)
		}
	}
	f.c.do(roomOnly, http.MethodGet, "/approvals?upstream=sw-1", nil, http.StatusNotFound)

	reader := userWithGrants(t, f.ctx, f.dsn, "room-reads-switch", append(slices.Clone(room), grant{role: "viewer", scopeKind: "component", scopeID: f.ids["sw-1"]}))
	mine := f.items(reader, "")
	silent("someone who reads the switch", string(f.c.do(reader, http.MethodGet, "/approvals", nil, http.StatusOK)), "secret-panel")
	if proposedOn(mine) != "bar-1@ge1,cam-1@ge2" || mine[0].CanApprove || len(mine[0].Missing) != 2 || mine[0].Missing[0].On.Name != "sw-1" || mine[0].Missing[0].Permission != "component:update" {
		t.Fatalf("someone who reads the switch lists %+v", mine)
	}
	for _, verb := range []string{"approve", "reject"} {
		done, raw := f.decide(reader, verb, all)
		silent("someone who reads the switch", raw, "secret-panel")
		if !strings.Contains(done["bar-1"], "you need component:update and command:issue on sw-1") || !strings.HasPrefix(done["secret-panel"], "refused it is gone, or outside") {
			t.Errorf("%s with no rights on the switch = %v", verb, done)
		}
	}
	if got := proposedOn(f.items(f.owner, "")); got != proposedOn(all) {
		t.Fatalf("refused decisions changed what is pending: %s", got)
	}

	// With the rights on the switch too, their room goes through and the other
	// does not.
	full := userWithGrants(t, f.ctx, f.dsn, "room-and-switch", append(slices.Clone(room), grant{role: "operator", scopeKind: "component", scopeID: f.ids["sw-1"]}))
	done, raw := f.decide(full, "approve", all)
	silent("someone with the rights on both", raw, "secret-panel")
	if done["bar-1"] != "approved" || done["cam-1"] != "approved" || !strings.HasPrefix(done["secret-panel"], "refused it is gone, or outside") {
		t.Fatalf("approving with rights on the room and the switch = %v", done)
	}
	if got := proposedOn(f.items(f.owner, "")); got != "secret-panel@ge3" {
		t.Fatalf("still pending = %s, want the other room's", got)
	}
}
