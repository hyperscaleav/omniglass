package storage_test

import (
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// An outpost's detail lists only what that outpost collects (#3579), each
// endpoint with its component, the component's primary system and place,
// whether a task collects it, its reach verdict and when it was last heard,
// in one read, filtered by the caller's component read scope.
func TestListOutpostEndpoints(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	gw, ctx, dsn := seededGatewayDSN(t)
	all := scope.Set{All: true}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(ctx) })

	east := makeRoomIn(t, gw, ctx, "oe-east")
	west := makeRoomIn(t, gw, ctx, "oe-west")
	for _, n := range []string{"edge-a", "edge-b"} {
		if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: n}, all, all); err != nil {
			t.Fatalf("outpost %s: %v", n, err)
		}
	}
	codec, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "oe-codec", Label: "Room codec", LocationName: &east.Name}, all, all, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "oe-display", LocationName: &west.Name}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "oe-huddle", LocationName: &east.Name}, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `insert into membership_relationship (upstream_component_id, downstream_system_id, is_primary, by)
		values ($1, (select id from system where name = 'oe-huddle'), true, 'hand')`, codec.ID); err != nil {
		t.Fatal(err)
	}
	mk := func(comp, outpost, target string) *storage.Endpoint {
		t.Helper()
		ep, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: "icmp", Component: &comp, Outpost: &outpost, Choice: storage.AnyOutpost,
			Params: []byte(`{"target":"` + target + `"}`)}, all)
		if err != nil {
			t.Fatalf("endpoint on %s: %v", comp, err)
		}
		return ep
	}
	codecEp := mk("oe-codec", "edge-a", "10.0.0.1")
	displayEp := mk("oe-display", "edge-a", "10.0.0.2")
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "oe-panel", LocationName: &west.Name}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	mk("oe-panel", "edge-b", "10.0.0.3") // another outpost's: never listed on edge-a

	// The codec's verdict lands down through the ingest path, and it is heard.
	if _, err := gw.LandBatch(ctx, storage.IngestBatch{BatchID: "oe-down", Writer: storage.OutpostWriter(codec.ID, codecEp.Name),
		Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: codec.ID, Key: "endpoint-reachable",
			Instance: codecEp.Name, Source: codecEp.Name, Value: "down", TS: time.Now().UTC()}}}); err != nil {
		t.Fatalf("land the verdict: %v", err)
	}
	if err := gw.StampEndpointsSeen(ctx, []string{codecEp.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `update task set enabled = false where endpoint_id = $1`, displayEp.ID); err != nil {
		t.Fatal(err)
	}

	got, err := gw.ListOutpostEndpoints(ctx, "edge-a", all, all)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if got.OutpostID == "" || len(got.Endpoints) != 2 {
		t.Fatalf("edge-a lists %d endpoints (outpost %q), want its own 2", len(got.Endpoints), got.OutpostID)
	}
	byID := map[string]storage.OutpostEndpoint{}
	for _, e := range got.Endpoints {
		byID[e.ID] = e
	}
	c := byID[codecEp.ID]
	if c.Component == nil || *c.Component != "oe-codec" || c.ComponentLabel == nil || *c.ComponentLabel != "Room codec" {
		t.Errorf("the codec row's component = %v / %v", c.Component, c.ComponentLabel)
	}
	if c.System == nil || *c.System != "oe-huddle" || c.Location == nil || *c.Location != east.Name {
		t.Errorf("the codec row's system %v, location %v", c.System, c.Location)
	}
	if c.Reach == nil || *c.Reach != "down" || c.ReachAt == nil || c.LastSeenAt == nil || !c.TaskEnabled {
		t.Errorf("the codec row: reach %v at %v, seen %v, task %v", c.Reach, c.ReachAt, c.LastSeenAt, c.TaskEnabled)
	}
	d := byID[displayEp.ID]
	if d.System != nil || d.Reach != nil || d.LastSeenAt != nil || d.TaskEnabled {
		t.Errorf("the display row: system %v, reach %v, seen %v, task %v; want none, none, never, disabled", d.System, d.Reach, d.LastSeenAt, d.TaskEnabled)
	}

	// A caller who reads only the east room sees only the codec.
	narrow, err := gw.ListOutpostEndpoints(ctx, "edge-a", all, scope.Set{LocationIDs: []string{east.ID}})
	if err != nil {
		t.Fatalf("scoped list: %v", err)
	}
	if len(narrow.Endpoints) != 1 || narrow.Endpoints[0].ID != codecEp.ID {
		t.Fatalf("an east-only reader lists %+v, want the codec alone", narrow.Endpoints)
	}
	if none, err := gw.ListOutpostEndpoints(ctx, "edge-a", all, scope.Set{}); err != nil || len(none.Endpoints) != 0 {
		t.Fatalf("an empty component scope lists %v (%v), want none", none, err)
	}

	// An outpost out of scope and one that does not exist are the one answer.
	for _, tc := range []struct {
		name string
		read scope.Set
	}{{"edge-a", scope.Set{IDs: []string{east.ID}}}, {"no-such-edge", all}} {
		if _, err := gw.ListOutpostEndpoints(ctx, tc.name, tc.read, all); !errors.Is(err, storage.ErrOutpostNotFound) {
			t.Errorf("%s under %+v: %v, want ErrOutpostNotFound", tc.name, tc.read, err)
		}
	}
}

// At campus size (#3579's 2,500 endpoints on one outpost) the read is one
// statement that answers well inside a second, so the detail opens without
// a stall. The bound is loose on purpose: it guards against a read that
// works out the placement of the whole fleet per row, not a benchmark.
func TestListOutpostEndpointsAtCampusSize(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	gw, ctx, dsn := seededGatewayDSN(t)
	all := scope.Set{All: true}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(ctx) })
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "campus-edge"}, all, all); err != nil {
		t.Fatal(err)
	}
	const rooms, perRoom = 278, 9 // 2,502 endpoints
	model, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "campus-model"}, all, all, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `
		insert into component (name, product_id)
		select 'room-' || r || '-dev-' || d, (select product_id from component where id = $3)
		from generate_series(1, $1) r, generate_series(1, $2) d`, rooms, perRoom, model.ID); err != nil {
		t.Fatalf("components: %v", err)
	}
	if _, err := conn.Exec(ctx, `
		insert into endpoint (name, transport, component, outpost_id, params)
		select 'icmp', 'icmp', c.id, (select user_id from outpost where name = 'campus-edge'), '{"target":"10.0.0.1"}'::jsonb
		from component c where c.name like 'room-%-dev-%'`); err != nil {
		t.Fatalf("endpoints: %v", err)
	}
	start := time.Now()
	got, err := gw.ListOutpostEndpoints(ctx, "campus-edge", all, all)
	took := time.Since(start)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(got.Endpoints) != rooms*perRoom {
		t.Fatalf("listed %d endpoints, want %d", len(got.Endpoints), rooms*perRoom)
	}
	t.Logf("%d endpoints on one outpost read in %s", len(got.Endpoints), took)
	if took > 3*time.Second {
		t.Fatalf("the campus-size read took %s, want well under a second", took)
	}
}
