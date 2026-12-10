package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// giveTheBuiltInAComponent hands the built-in outpost a platform component, a
// check-in and a heartbeat, the way a real outpost has them. Today the built-in
// has none, so a read that leans on "no component" to skip it would pass; these
// tests take that crutch away, so each read has to leave the built-in out on
// purpose (#3513). It returns the component id.
func giveTheBuiltInAComponent(t *testing.T, ctx context.Context, gw *storage.PG, dsn string) string {
	t.Helper()
	donor := platformOutpost(t, ctx, gw, "edge-donor")
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `update outpost set platform_component_id = null where name = 'edge-donor'`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `update outpost set platform_component_id = $1, enrolled_at = now(), last_heartbeat_at = now() where built_in`, donor.ID); err != nil {
		t.Fatal(err)
	}
	return donor.ID
}

// The platform reads that name outposts never name the built-in one: not the
// check-in age that raises an outpost-down state, not the command queue
// figures, and not the delivery pipeline's per-outpost rows.
func TestPlatformReadsNeverNameTheBuiltInOutpost(t *testing.T) {
	t.Parallel()
	gw, ctx, dsn := platformGatewayDSN(t)
	componentID := giveTheBuiltInAComponent(t, ctx, gw, dsn)
	platformOutpost(t, ctx, gw, "edge-real")

	checkins, err := gw.OutpostCheckins(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range checkins {
		if c.ComponentID == componentID || c.Outpost == storage.BuiltinOutpostName {
			t.Errorf("check-ins name the built-in outpost: %+v", c)
		}
	}

	queues, err := gw.CommandQueueHealth(ctx, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range queues.Outposts {
		if q.ComponentID == componentID || q.Outpost == storage.BuiltinOutpostName {
			t.Errorf("command queue health names the built-in outpost: %+v", q)
		}
	}

	now := time.Now().UTC().Truncate(time.Second)
	if err := gw.RecordPlatformMetrics(ctx, deliveryWindow(componentID, "metric", 10, 5, now.Add(-time.Minute))); err != nil {
		t.Fatal(err)
	}
	v, err := gw.PlatformView(ctx, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range v.Outposts {
		if n.Name == storage.BuiltinOutpostName {
			t.Errorf("the platform view lists the built-in outpost: %+v", n)
		}
	}
	for _, h := range v.Pipeline.Hops {
		for _, c := range h.ByComponent {
			if c.ComponentID == componentID {
				t.Errorf("hop %s reads the built-in outpost's component: %+v", h.Hop.ID, c)
			}
		}
	}
}

// A simulator, and the closed-loop check, belong to a real outpost. An endpoint
// pinned to the server is the server's, so no simulator serves it and no outpost
// owns its poll target.
func TestSimulationAndClosedLoopLeaveOutTheBuiltInOutpost(t *testing.T) {
	t.Parallel()
	r := newServerCollectionRig(t)
	ctx := context.Background()
	if comp, err := r.gw.ComponentSimOutpost(ctx, *r.pinned.ComponentID); err != nil || comp != "" {
		t.Errorf("sim outpost of a server-pinned component = %q, %v, want none", comp, err)
	}
	devices, err := r.gw.OutpostSimDevices(ctx, storage.BuiltinOutpostName, all)
	if err != nil || len(devices) != 0 {
		t.Errorf("sim devices of the built-in outpost = %v, %v, want none", devices, err)
	}
	targets, err := r.gw.ListClosedLoopPollTargets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, tg := range targets {
		if tg.Outpost == storage.BuiltinOutpostName {
			t.Errorf("closed-loop poll targets name the built-in outpost: %+v", tg)
		}
	}
	var sawEdge bool
	for _, tg := range targets {
		sawEdge = sawEdge || tg.Outpost == "edge-a"
	}
	if !sawEdge {
		t.Errorf("closed-loop poll targets = %v, want edge-a's still there", targets)
	}
}
