package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The platform reads that name outposts never list the server as one: not the
// check-in age that raises an outpost-down state, not the platform view's
// outposts, and not the delivery pipeline's per-outpost rows. The server's own
// collection reports on the server's platform component, and its command queue
// is read there and nowhere else (#3513).
func TestPlatformReadsNeverListTheServerAsAnOutpost(t *testing.T) {
	t.Parallel()
	gw, ctx := platformGateway(t)
	serverComponent, err := gw.EnsureServerComponent(ctx, "test-server")
	if err != nil {
		t.Fatal(err)
	}
	platformOutpost(t, ctx, gw, "edge-real")

	checkins, err := gw.OutpostCheckins(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range checkins {
		if c.ComponentID == serverComponent || c.Outpost == storage.ServerToken {
			t.Errorf("check-ins name the server: %+v", c)
		}
	}

	queues, err := gw.CommandQueueHealth(ctx, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	var sawServer bool
	for _, q := range queues.Outposts {
		if q.Outpost == storage.ServerToken {
			sawServer = true
			if q.ComponentID != serverComponent {
				t.Errorf("the server's command queue is on component %s, want the server's own %s", q.ComponentID, serverComponent)
			}
		} else if q.ComponentID == serverComponent {
			t.Errorf("outpost %s's command queue is on the server's component", q.Outpost)
		}
	}
	if !sawServer {
		t.Errorf("command queue health = %+v, want the server's own queue, on its component", queues.Outposts)
	}

	now := time.Now().UTC().Truncate(time.Second)
	if err := gw.RecordPlatformMetrics(ctx, deliveryWindow(serverComponent, "metric", 10, 5, now.Add(-time.Minute))); err != nil {
		t.Fatal(err)
	}
	v, err := gw.PlatformView(ctx, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range v.Outposts {
		if n.Name == storage.ServerToken {
			t.Errorf("the platform view lists the server as an outpost: %+v", n)
		}
	}
}

// A simulator, and the closed-loop check, belong to a real outpost. An endpoint
// pinned to the server is the server's, so no simulator serves it and no outpost
// owns its poll target.
func TestSimulationAndClosedLoopLeaveOutTheServer(t *testing.T) {
	t.Parallel()
	r := newServerCollectionRig(t)
	ctx := context.Background()
	if comp, err := r.gw.ComponentSimOutposts(ctx, *r.pinned.ComponentID); err != nil || len(comp) != 0 {
		t.Errorf("sim outpost of a server-pinned component = %q, %v, want none", comp, err)
	}
	devices, err := r.gw.OutpostSimDevices(ctx, storage.ServerToken, all, all)
	if err != nil || len(devices) != 0 {
		t.Errorf("sim devices of the server token = %v, %v, want none", devices, err)
	}
	targets, err := r.gw.ListClosedLoopPollTargets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, tg := range targets {
		if tg.Outpost == storage.ServerToken {
			t.Errorf("closed-loop poll targets name the server token: %+v", tg)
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
