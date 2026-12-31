package api_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// outpostRig is the views fixture with an outpost, edge-1, collecting one
// endpoint on each of its two codecs (codec-a in loc-a, codec-b in loc-b).
type outpostRig struct {
	*viewsFixture
	conn         *pgx.Conn
	codecA, epA  string // codec-a's id and its endpoint's name
	codecB, epB  string
	epAID, epBID string
}

func newOutpostRig(t *testing.T, opts ...api.Option) *outpostRig {
	t.Helper()
	f := newViewsFixture(t, opts...)
	all := scope.Set{All: true}
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(f.ctx) })
	if _, err := f.gw.CreateOutpost(f.ctx, "", storage.OutpostSpec{Name: "edge-1"}, all, all); err != nil {
		t.Fatalf("outpost: %v", err)
	}
	r := &outpostRig{viewsFixture: f, conn: conn}
	for _, g := range []struct {
		comp     string
		id, name *string
		epID     *string
		target   string
	}{{"codec-a", &r.codecA, &r.epA, &r.epAID, "10.0.0.1"}, {"codec-b", &r.codecB, &r.epB, &r.epBID, "10.0.0.2"}} {
		comp, outpost := g.comp, "edge-1"
		ep, err := f.gw.CreateEndpoint(f.ctx, "", storage.EndpointSpec{Transport: "icmp", Component: &comp, Outpost: &outpost, Choice: storage.AnyOutpost,
			Params: []byte(`{"target":"` + g.target + `"}`)}, all)
		if err != nil {
			t.Fatalf("endpoint on %s: %v", comp, err)
		}
		*g.id, *g.name, *g.epID = *ep.ComponentID, ep.Name, ep.ID
	}
	return r
}

// verdict lands an endpoint's reach verdict through the ingest path, the
// outpost's lane with its transition guard.
func (r *outpostRig) verdict(t *testing.T, comp, ep, v string) {
	t.Helper()
	r.verdictAt(t, comp, ep, v, time.Now().UTC())
}

// verdictAt lands a reach verdict read at a time.
func (r *outpostRig) verdictAt(t *testing.T, comp, ep, v string, ts time.Time) {
	t.Helper()
	if _, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: "v-" + comp + "-" + ep + "-" + v + "-" + ts.Format(time.RFC3339Nano),
		Writer: storage.OutpostWriter(comp, ep),
		Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: comp, Key: "endpoint-reachable",
			Instance: ep, Source: ep, Value: v, TS: ts}}}); err != nil {
		t.Fatalf("land %s's verdict %s: %v", ep, v, err)
	}
}

// quiet reads the stream for d and fails on any event matching bad.
func (w *watch) quiet(t *testing.T, what string, d time.Duration, bad func(sseEvent) bool) {
	t.Helper()
	deadline := time.After(d)
	for {
		select {
		case ev, ok := <-w.events:
			if !ok {
				t.Fatalf("the stream ended during %s", what)
			}
			if bad(ev) {
				t.Fatalf("%s: the stream sent %s %s", what, ev.Event, ev.Data)
			}
		case <-deadline:
			return
		}
	}
}

type outpostEndpointsWire struct {
	Outpost         string `json:"outpost"`
	FreshForSeconds int    `json:"fresh_for_seconds"`
	Endpoints       []struct {
		ID          string  `json:"id"`
		Component   string  `json:"component"`
		System      *string `json:"system"`
		SystemID    *string `json:"system_id"`
		Location    *string `json:"location"`
		LocationID  *string `json:"location_id"`
		TaskEnabled bool    `json:"task_enabled"`
		Reach       *struct {
			Value string `json:"value"`
		} `json:"reach"`
	} `json:"endpoints"`
}

// An outpost's endpoints read in one request (#3579): the owner sees both,
// a reader of loc-a's components who may read outposts sees codec-a's
// alone, and a reader who may not read outposts gets a 404, as for an outpost
// that does not exist.
func TestOutpostEndpointsRouteIsScoped(t *testing.T) {
	t.Parallel()
	r := newOutpostRig(t)
	// A role that reads outposts and nothing else, inserted before the first
	// request reads the role catalog.
	if _, err := r.conn.Exec(r.ctx, `insert into role (name, official, permissions, inherits) values ('fleet-outposts', false, $1, '{}')`,
		[]string{"outpost:read"}); err != nil {
		t.Fatal(err)
	}
	r.verdict(t, r.codecA, r.epA, "down")

	got := decode[outpostEndpointsWire](t, r.c.do(r.ownerTok, http.MethodGet, "/outposts/edge-1/endpoints", nil, http.StatusOK))
	if got.Outpost != "edge-1" || got.FreshForSeconds != int(storage.EndpointFreshFor.Seconds()) || len(got.Endpoints) != 2 {
		t.Fatalf("the owner's read: %+v, want edge-1's two endpoints and the freshness window", got)
	}
	for _, e := range got.Endpoints {
		if e.Component == "codec-a" && (e.Reach == nil || e.Reach.Value != "down" || !e.TaskEnabled) {
			t.Fatalf("codec-a's row: %+v, want its down verdict and its enabled task", e)
		}
	}

	var locA string
	if err := r.conn.QueryRow(r.ctx, `select id::text from location where name = 'loc-a'`).Scan(&locA); err != nil {
		t.Fatal(err)
	}
	roomA := userWithGrants(t, r.ctx, r.dsn, "room-a-outposts", []grant{
		{role: "viewer", scopeKind: "location", scopeID: locA},
		{role: "fleet-outposts", scopeKind: "all"},
	})
	narrow := decode[outpostEndpointsWire](t, r.c.do(roomA, http.MethodGet, "/outposts/edge-1/endpoints", nil, http.StatusOK))
	if len(narrow.Endpoints) != 1 || narrow.Endpoints[0].ID != r.epAID {
		t.Fatalf("a loc-a reader's read: %+v, want codec-a's endpoint alone", narrow.Endpoints)
	}

	locOnly := setupScopedViewer(t, r.ctx, r.dsn, "room-a-only", "viewer", "location", locA)
	r.c.do(locOnly, http.MethodGet, "/outposts/edge-1/endpoints", nil, http.StatusNotFound)
	r.c.do(r.ownerTok, http.MethodGet, "/outposts/no-such-edge/endpoints", nil, http.StatusNotFound)

	// The topic answers the same way: a reader who cannot read the outpost
	// has it dropped and named gone, as one that does not exist is.
	for _, tok := range []string{locOnly, r.ownerTok} {
		topic := "outpost:edge-1"
		if tok == r.ownerTok {
			topic = "outpost:no-such-edge"
		}
		w := r.openWatchQuery(t, tok, topicsQuery("component:codec-a,"+topic, ""), "")
		if w.status != http.StatusOK {
			t.Fatalf("a watch naming %s answered %d, want the stream open", topic, w.status)
		}
		var gone string
		w.until(t, "the gone event for "+topic, func(ev sseEvent) bool {
			gone = ev.Data
			return ev.Event == "gone"
		})
		if want := `{"topics":["` + topic + `"]}`; gone != want {
			t.Fatalf("gone event %s, want %s", gone, want)
		}
		w.cancel()
	}
}

// A stream following outpost:<name> hears what changes the outpost's detail
// (#3579): a reach verdict that moves, within a second; an endpoint created
// on it; the outpost relabelled. It hears nothing for steady ingest: a
// verdict that did not move, a last-seen stamp, a heartbeat on the same
// release. A burst of verdict changes reaches it coalesced to the topic's
// window.
func TestOutpostTopicNamesWhatChangesTheDetail(t *testing.T) {
	t.Parallel()
	r := newOutpostRig(t)
	var outpostID string
	if err := r.conn.QueryRow(r.ctx, `select user_id::text from outpost where name = 'edge-1'`).Scan(&outpostID); err != nil {
		t.Fatal(err)
	}
	r.verdict(t, r.codecA, r.epA, "up")
	if err := r.gw.RecordHeartbeat(r.ctx, "edge-1", "0.2.0"); err != nil {
		t.Fatal(err)
	}
	w := r.openWatchQuery(t, r.ownerTok, topicsQuery("outpost:edge-1", ""), "")
	if w.status != http.StatusOK {
		t.Fatalf("the watch answered %d", w.status)
	}
	w.until(t, "the stream's opening mark", func(ev sseEvent) bool { return ev.Event == "mark" })
	isOutpost := func(ev sseEvent) bool { return ev.Event == "changed" && changedOf(t, ev).Topic == "outpost:edge-1" }

	at := time.Now()
	r.verdict(t, r.codecA, r.epA, "down")
	w.until(t, "the verdict's change", func(ev sseEvent) bool {
		if !isOutpost(ev) {
			return false
		}
		c := changedOf(t, ev)
		return c.Kind == "outpost" && c.ID == outpostID && c.Op == "update"
	})
	if took := time.Since(at); took > time.Second {
		t.Fatalf("the verdict's change reached the stream %s after the write, want within a second", took)
	}

	// Steady ingest: the same verdict again, a last-seen stamp, a heartbeat
	// on the release it already reports. Past the coalescing window, nothing.
	time.Sleep(300 * time.Millisecond)
	for range 5 {
		r.verdict(t, r.codecA, r.epA, "down")
		if err := r.gw.StampEndpointsSeen(r.ctx, []string{r.epAID, r.epBID}); err != nil {
			t.Fatal(err)
		}
		if err := r.gw.RecordHeartbeat(r.ctx, "edge-1", "0.2.0"); err != nil {
			t.Fatal(err)
		}
	}
	w.quiet(t, "steady ingest", time.Second, isOutpost)

	// A burst of verdict flips on the outpost's endpoints reaches the stream
	// as at most one notice at once and one at each window's end: the writes
	// take as long as the machine makes them, so the limit counts the windows
	// they spanned (#3699). The grouping itself is held to a fixed clock in
	// views_topics_internal_test.go.
	time.Sleep(300 * time.Millisecond)
	burst := time.Now()
	for i := range 10 {
		v := []string{"up", "down"}[i%2]
		r.verdict(t, r.codecB, r.epB, v)
	}
	took := time.Since(burst)
	most := 4 + int(took/(250*time.Millisecond))
	notices := 0
	deadline := time.After(1500 * time.Millisecond)
	for done := false; !done; {
		select {
		case ev := <-w.events:
			if isOutpost(ev) {
				notices++
			}
		case <-deadline:
			done = true
		}
	}
	if notices < 1 || notices > most {
		t.Fatalf("a burst of 10 verdict changes over %s reached the stream as %d notices, want 1 to %d", took, notices, most)
	}

	// What the outpost collects changing, and the outpost itself.
	comp, outpost := "codec-b", "edge-1"
	if _, err := r.gw.CreateEndpoint(r.ctx, "", storage.EndpointSpec{Transport: "tcp", Component: &comp, Outpost: &outpost, Choice: storage.AnyOutpost,
		Params: []byte(`{"target":"10.0.0.2:80"}`)}, scope.Set{All: true}); err != nil {
		t.Fatalf("endpoint: %v", err)
	}
	w.until(t, "the new endpoint's change", isOutpost)
	time.Sleep(300 * time.Millisecond)
	label := "Edge one"
	if _, err := r.gw.UpdateOutpost(r.ctx, "", "edge-1", storage.OutpostPatch{Label: &label}, scope.Set{All: true}, scope.Set{All: true}, scope.Set{All: true}); err != nil {
		t.Fatalf("relabel: %v", err)
	}
	w.until(t, "the relabel's change", isOutpost)
	time.Sleep(300 * time.Millisecond)
	if err := r.gw.RecordHeartbeat(r.ctx, "edge-1", "0.3.0"); err != nil {
		t.Fatal(err)
	}
	w.until(t, "the new release's change", isOutpost)
}

// A row names its component's system and location only when its reader could
// open them (#3040): a reader scoped to codec-a alone, who may read outposts,
// sees codec-a's endpoint without the system it belongs to or the location it
// sits in, while the owner sees both.
func TestOutpostEndpointsNameOnlyWhatTheReaderCanOpen(t *testing.T) {
	t.Parallel()
	r := newOutpostRig(t)
	if _, err := r.conn.Exec(r.ctx, `insert into role (name, official, permissions, inherits) values ('fleet-outposts', false, $1, '{}')`,
		[]string{"outpost:read"}); err != nil {
		t.Fatal(err)
	}
	r.c.do(r.ownerTok, http.MethodPost, "/systems", map[string]any{"name": "zq-sys", "location": "loc-a"}, http.StatusCreated)
	r.c.do(r.ownerTok, http.MethodPut, "/systems/zq-sys/members/codec-a", nil, http.StatusNoContent)

	rowA := func(w outpostEndpointsWire) (sys, loc *string) {
		t.Helper()
		for _, e := range w.Endpoints {
			if e.ID == r.epAID {
				if (e.System == nil) != (e.SystemID == nil) || (e.Location == nil) != (e.LocationID == nil) {
					t.Fatalf("codec-a's row names half a related row: %+v", e)
				}
				return e.System, e.Location
			}
		}
		t.Fatalf("codec-a's endpoint missing from %+v", w.Endpoints)
		return nil, nil
	}
	sys, loc := rowA(decode[outpostEndpointsWire](t, r.c.do(r.ownerTok, http.MethodGet, "/outposts/edge-1/endpoints", nil, http.StatusOK)))
	if sys == nil || *sys != "zq-sys" || loc == nil || *loc != "loc-a" {
		t.Fatalf("the owner's codec-a row names system %v and location %v, want zq-sys in loc-a", sys, loc)
	}

	codecOnly := userWithGrants(t, r.ctx, r.dsn, "codec-a-outposts", []grant{
		{role: "viewer", scopeKind: "component", scopeID: r.codecA},
		{role: "fleet-outposts", scopeKind: "all"},
	})
	body := r.c.do(codecOnly, http.MethodGet, "/outposts/edge-1/endpoints", nil, http.StatusOK)
	narrow := decode[outpostEndpointsWire](t, body)
	if len(narrow.Endpoints) != 1 {
		t.Fatalf("a codec-a reader's read: %+v, want codec-a's endpoint alone", narrow.Endpoints)
	}
	if sys, loc := rowA(narrow); sys != nil || loc != nil {
		t.Fatalf("a codec-a reader's row names system %v and location %v, want neither", sys, loc)
	}
	if strings.Contains(string(body), "zq-sys") || strings.Contains(string(body), "loc-a") {
		t.Fatalf("a codec-a reader's read names a row it cannot open: %s", body)
	}
}
