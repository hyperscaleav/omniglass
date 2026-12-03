package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// A switch port is a path dependency (#2875), and the switch's tables propose
// such edges for an operator to accept or dismiss. Discovery itself is the
// storage tier's to prove (switch_port_dependency_test.go); here proposals are
// written as a discovery pass writes them, and the routes are driven as an
// operator would: listed with their evidence, never applied until accepted,
// and seen and decided only within the caller's scope.

type proposalWire struct {
	ID        string `json:"id"`
	Component string `json:"component"`
	Upstream  string `json:"upstream"`
	Kind      string `json:"kind"`
	Port      string `json:"port"`
	Source    string `json:"source"`
	State     string `json:"state"`
	Evidence  []struct {
		Table string `json:"table"`
		Row   string `json:"row"`
		Field string `json:"field"`
		Value string `json:"value"`
		Port  string `json:"port"`
	} `json:"evidence"`
	DecidedAt *string `json:"decided_at"`
}

type proposalListWire struct {
	Proposals []proposalWire `json:"proposals"`
}

type acceptWire struct {
	Proposal   proposalWire   `json:"proposal"`
	Dependency dependencyWire `json:"dependency"`
}

// newProposalE2E is newDependencyE2E with a switch, a video bar and a camera,
// and the two proposals a pass over the switch's tables would write: the bar
// on ge1 (its LLDP neighbor) and the camera on ge2.
func newProposalE2E(t *testing.T) *dependencyE2E {
	f := newDependencyE2E(t)
	for _, c := range []string{"sw-1", "bar-1", "cam-1"} {
		f.component(c, f.display)
		f.ids[c] = entityID(t, f.c, f.owner, "/components", c)
	}
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(f.ctx)
	for comp, port := range map[string]string{"bar-1": "ge1", "cam-1": "ge2"} {
		ev := `[{"table": "lldpRemTable", "row": "0.` + port[2:] + `.1", "field": "lldpRemSysName", "value": "` + comp + `", "port": "` + port + `"}]`
		if _, err := conn.Exec(f.ctx, `insert into dependency_proposal (component_id, upstream_id, kind, port, source, evidence)
			values ($1::uuid, $2::uuid, 'path', $3, 'switch-tables', $4::jsonb)`, f.ids[comp], f.ids["sw-1"], port, ev); err != nil {
			t.Fatalf("write the %s proposal: %v", comp, err)
		}
	}
	return f
}

func (f *dependencyE2E) proposals(tok, query string) []proposalWire {
	f.t.Helper()
	var w proposalListWire
	if err := json.Unmarshal(f.c.do(tok, http.MethodGet, "/dependency-proposals"+query, nil, http.StatusOK), &w); err != nil {
		f.t.Fatalf("decode proposals: %v", err)
	}
	return w.Proposals
}

func proposedOn(ps []proposalWire) string {
	var out []string
	for _, p := range ps {
		out = append(out, p.Component+"@"+p.Port)
	}
	return strings.Join(out, ",")
}

func TestAPathEdgeNamesItsPortOverHTTP(t *testing.T) {
	t.Parallel()
	f := newProposalE2E(t)
	body := map[string]any{"upstream": "sw-1", "kind": "path", "port": "ge2"}
	var d struct {
		dependencyWire
		Port      string `json:"port"`
		PortState string `json:"port_state"`
	}
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/components/cam-1/dependencies", body, http.StatusCreated), &d); err != nil {
		t.Fatal(err)
	}
	if d.Kind != "path" || d.Port != "ge2" {
		t.Fatalf("create = %+v, want a path edge on ge2", d)
	}
	if st, raw := f.c.send(f.owner, http.MethodPost, "/components/bar-1/dependencies", map[string]any{"upstream": "pdu-1", "kind": "power", "outlet": "1", "port": "ge1"}); st != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "port") {
		t.Fatalf("a power edge naming a port = %d %s, want a 422 naming the port", st, raw)
	}
	var l struct {
		Upstreams []struct {
			Port      string `json:"port"`
			PortState string `json:"port_state"`
		} `json:"upstreams"`
	}
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodGet, "/components/cam-1/dependencies", nil, http.StatusOK), &l); err != nil {
		t.Fatal(err)
	}
	if len(l.Upstreams) != 1 || l.Upstreams[0].Port != "ge2" || l.Upstreams[0].PortState != "unknown" {
		t.Fatalf("the camera's upstreams = %+v, want ge2, its state unknown until the switch reports it", l.Upstreams)
	}
}

func TestADependencyProposalIsAppliedOnlyOnceAcceptedOverHTTP(t *testing.T) {
	t.Parallel()
	f := newProposalE2E(t)
	open := f.proposals(f.owner, "?state=open")
	if proposedOn(open) != "bar-1@ge1,cam-1@ge2" {
		t.Fatalf("open = %s, want bar-1@ge1,cam-1@ge2", proposedOn(open))
	}
	bar := open[0]
	if bar.Upstream != "sw-1" || bar.Kind != "path" || bar.Source != "switch-tables" || bar.State != "open" ||
		len(bar.Evidence) != 1 || bar.Evidence[0].Table != "lldpRemTable" || bar.Evidence[0].Value != "bar-1" {
		t.Fatalf("the bar's proposal = %+v, want a path edge on sw-1 with its LLDP evidence", bar)
	}
	if l := f.list(f.owner, "bar-1"); len(l.Upstreams) != 0 {
		t.Fatalf("an open proposal is an edge already: %+v", l.Upstreams)
	}
	if got := f.proposals(f.owner, "?component=cam-1"); proposedOn(got) != "cam-1@ge2" {
		t.Fatalf("the camera's proposals = %s", proposedOn(got))
	}

	var a acceptWire
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/dependency-proposals/"+bar.ID+":accept", nil, http.StatusOK), &a); err != nil {
		t.Fatal(err)
	}
	if a.Proposal.State != "accepted" || a.Proposal.DecidedAt == nil || a.Dependency.Upstream != "sw-1" || a.Dependency.Kind != "path" {
		t.Fatalf("accept = %+v, want the proposal accepted and a path edge on sw-1", a)
	}
	if l := f.list(f.owner, "bar-1"); len(l.Upstreams) != 1 || l.Upstreams[0].Upstream != "sw-1" {
		t.Fatalf("after accept the bar's upstreams = %+v, want sw-1", l.Upstreams)
	}
	f.c.do(f.owner, http.MethodPost, "/dependency-proposals/"+bar.ID+":accept", nil, http.StatusConflict)

	var d proposalWire
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/dependency-proposals/"+open[1].ID+":dismiss", nil, http.StatusOK), &d); err != nil {
		t.Fatal(err)
	}
	if d.State != "dismissed" {
		t.Fatalf("dismiss = %+v", d)
	}
	if l := f.list(f.owner, "cam-1"); len(l.Upstreams) != 0 {
		t.Fatalf("a dismissed proposal recorded an edge: %+v", l.Upstreams)
	}
	if got := f.proposals(f.owner, "?state=dismissed"); proposedOn(got) != "cam-1@ge2" {
		t.Fatalf("dismissed = %s", proposedOn(got))
	}
	if got := f.proposals(f.owner, "?state=open"); len(got) != 0 {
		t.Fatalf("open after deciding both = %s", proposedOn(got))
	}
	f.c.do(f.owner, http.MethodGet, "/dependency-proposals?state=pending", nil, http.StatusUnprocessableEntity)
	f.c.do(f.owner, http.MethodPost, "/dependency-proposals/not-a-uuid:accept", nil, http.StatusNotFound)
}

// A proposal is seen within the caller's component read on both its ends, and
// decided at component:update on its dependent: one end outside read hides it
// and a decision on it is the non-disclosing 404; read without update is a 403.
func TestDependencyProposalScopeOverHTTP(t *testing.T) {
	t.Parallel()
	f := newProposalE2E(t)
	open := f.proposals(f.owner, "?state=open")
	barOnly := userWithGrants(t, f.ctx, f.dsn, "bar-only",
		[]grant{{role: "dependency-editor", scopeKind: "component", scopeID: f.ids["bar-1"]}})
	readAll := userWithGrants(t, f.ctx, f.dsn, "proposal-viewer",
		[]grant{{role: "viewer", scopeKind: "all"}})

	if got := f.proposals(barOnly, ""); len(got) != 0 {
		t.Fatalf("a viewer who cannot read the switch sees %s, want none", proposedOn(got))
	}
	if st, raw := f.c.send(barOnly, http.MethodPost, "/dependency-proposals/"+open[0].ID+":accept", nil); st != http.StatusNotFound {
		t.Fatalf("accept with the switch outside read = %d %s, want 404", st, raw)
	}
	if got := f.proposals(readAll, ""); proposedOn(got) != "bar-1@ge1,cam-1@ge2" {
		t.Fatalf("a fleet viewer sees %s", proposedOn(got))
	}
	if st, raw := f.c.send(readAll, http.MethodPost, "/dependency-proposals/"+open[0].ID+":dismiss", nil); st != http.StatusForbidden {
		t.Fatalf("dismiss by a viewer = %d %s, want 403", st, raw)
	}
	if got := f.proposals(f.owner, "?state=open"); len(got) != 2 {
		t.Fatalf("refused decisions changed the proposals: %s", proposedOn(got))
	}
}

// Declaring the proposed edge by hand takes the proposal off the list in the
// same request, and a proposal of another shape stays.
func TestDeclaringAProposedEdgeWithdrawsItOverHTTP(t *testing.T) {
	t.Parallel()
	f := newProposalE2E(t)
	f.c.do(f.owner, http.MethodPost, "/components/cam-1/dependencies", map[string]any{"upstream": "sw-1", "kind": "path", "port": "ge7"}, http.StatusCreated)
	if got := proposedOn(f.proposals(f.owner, "?state=open")); got != "bar-1@ge1,cam-1@ge2" {
		t.Fatalf("after declaring the camera on ge7, open = %s, want both proposals kept", got)
	}
	f.c.do(f.owner, http.MethodDelete, "/components/cam-1/dependencies/path/sw-1", nil, http.StatusNoContent)
	f.c.do(f.owner, http.MethodPost, "/components/cam-1/dependencies", map[string]any{"upstream": "sw-1", "kind": "path", "port": "ge2"}, http.StatusCreated)
	if got := proposedOn(f.proposals(f.owner, "?state=open")); got != "bar-1@ge1" {
		t.Fatalf("after declaring the camera on ge2, open = %s, want its proposal gone", got)
	}
}
