package storage_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// backdateAdding moves a marked component's start back by age, as if its Add a
// component page had been closed that long ago. A finished one has no start to
// move.
func backdateAdding(t *testing.T, dsn, id string, age time.Duration) {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `update component set adding_since = now() - make_interval(secs => $2) where id = $1 and adding_since is not null`,
		id, age.Seconds()); err != nil {
		t.Fatalf("backdate %s: %v", id, err)
	}
}

// TestSweepRemovesAnAbandonedAdd is #3546: a component the Add a component page
// made and never finished (the tab was closed or reloaded) is removed by the
// server, with its endpoint, once it has been marked longer than
// storage.AddingTimeout. A fresh mark and a finished component stay.
func TestSweepRemovesAnAbandonedAdd(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	withEndpoint := func(name string, adding bool) (*storage.Component, *storage.Endpoint) {
		c := mustCreateComponent(t, gw, storage.ComponentSpec{Name: name, BeingAdded: adding}, all)
		ep, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{
			Transport: "http", Component: strptr(name), Params: []byte(`{"target":"127.0.0.1:1"}`), ComponentRead: all,
		}, all)
		if err != nil {
			t.Fatalf("create endpoint on %s: %v", name, err)
		}
		return c, ep
	}
	left, leftEp := withEndpoint("left-behind", true)
	fresh, freshEp := withEndpoint("still-adding", true)
	done, doneEp := withEndpoint("finished-long-ago", true)
	plain, _ := withEndpoint("never-marked", false)

	if left.AddingSince == nil || plain.AddingSince != nil {
		t.Fatalf("marks: left=%v plain=%v, want left marked and plain not", left.AddingSince, plain.AddingSince)
	}
	if _, err := gw.FinishAddingComponent(ctx, "", done.Name, all, all); err != nil {
		t.Fatalf("finish %s: %v", done.Name, err)
	}
	old := storage.AddingTimeout + time.Minute
	backdateAdding(t, dsn, left.ID, old)
	backdateAdding(t, dsn, done.ID, old) // finished: no mark left to move

	n, err := gw.SweepAbandonedAdds(ctx)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if n != 1 {
		t.Errorf("swept %d components, want 1", n)
	}
	if _, err := gw.GetComponent(ctx, left.ID, all); !errors.Is(err, storage.ErrComponentNotFound) {
		t.Errorf("the abandoned component after the sweep = %v, want ErrComponentNotFound", err)
	}
	if _, err := gw.GetEndpoint(ctx, leftEp.ID, all); !errors.Is(err, storage.ErrEndpointNotFound) {
		t.Errorf("the abandoned endpoint after the sweep = %v, want ErrEndpointNotFound", err)
	}
	for _, kept := range []struct {
		c  *storage.Component
		ep *storage.Endpoint
	}{{fresh, freshEp}, {done, doneEp}} {
		if _, err := gw.GetComponent(ctx, kept.c.ID, all); err != nil {
			t.Errorf("%s after the sweep: %v, want it kept", kept.c.Name, err)
		}
		if _, err := gw.GetEndpoint(ctx, kept.ep.ID, all); err != nil {
			t.Errorf("%s's endpoint after the sweep: %v, want it kept", kept.c.Name, err)
		}
	}
	if _, err := gw.GetComponent(ctx, plain.ID, all); err != nil {
		t.Errorf("an unmarked component after the sweep: %v, want it kept", err)
	}
	// The removal is the system's: audited with no actor.
	if row := latestAudit(t, dsn, "component", left.ID, "delete"); row.Old == nil {
		t.Error("the sweep's delete wrote no audit row naming the component")
	}

	// A second pass finds nothing more.
	if n, err := gw.SweepAbandonedAdds(ctx); err != nil || n != 0 {
		t.Errorf("second sweep = %d, %v; want 0, nil", n, err)
	}
}

// TestFinishAddingClearsTheMarkAndIsAudited: the finish call clears the mark in
// one audited transaction, a second finish is a no-op, and a mark already past
// the timeout cannot be finished (it is the sweep's), so the two never race.
func TestFinishAddingClearsTheMarkAndIsAudited(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	c := mustCreateComponent(t, gw, storage.ComponentSpec{Name: "adding-now", BeingAdded: true}, all)
	got, err := gw.FinishAddingComponent(ctx, "", c.Name, all, all)
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	if got.AddingSince != nil {
		t.Errorf("after finish adding_since = %v, want nil", got.AddingSince)
	}
	row := latestAudit(t, dsn, "component", c.ID, "finish_adding")
	if row.Old == nil || row.New == nil {
		t.Errorf("finish audit row = %+v, want both images", row)
	}
	if _, err := gw.FinishAddingComponent(ctx, "", c.Name, all, all); err != nil {
		t.Errorf("a second finish = %v, want a no-op", err)
	}

	late := mustCreateComponent(t, gw, storage.ComponentSpec{Name: "adding-too-long", BeingAdded: true}, all)
	backdateAdding(t, dsn, late.ID, storage.AddingTimeout+time.Minute)
	if _, err := gw.FinishAddingComponent(ctx, "", late.Name, all, all); !errors.Is(err, storage.ErrComponentAddingExpired) {
		t.Errorf("finish past the timeout = %v, want ErrComponentAddingExpired", err)
	}
}

// TestMarkedComponentsStayOutOfLists: a component still being added is left out
// of the component list and the fleet canvas until it is finished, and its own
// page (a GET by name) still reads it, since the Add a component page reads it.
func TestMarkedComponentsStayOutOfLists(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	sys, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "hall"}, all, all, all)
	if err != nil {
		t.Fatalf("create system: %v", err)
	}
	marked := mustCreateComponent(t, gw, storage.ComponentSpec{Name: "half-made", SystemName: strptr(sys.Name), BeingAdded: true}, all)
	mustCreateComponent(t, gw, storage.ComponentSpec{Name: "whole", SystemName: strptr(sys.Name)}, all)

	listed := func() map[string]bool {
		cs, err := gw.ListComponents(ctx, all)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		out := map[string]bool{}
		for _, c := range cs {
			out[c.Name] = true
		}
		return out
	}
	dotted := func() map[string]bool {
		v, err := gw.FleetProjection(ctx, all, all, all)
		if err != nil {
			t.Fatalf("fleet: %v", err)
		}
		out := map[string]bool{}
		for _, s := range v.Systems {
			for _, d := range s.Dots {
				out[d.Name] = true
			}
		}
		return out
	}
	if l, d := listed(), dotted(); l["half-made"] || d["half-made"] || !l["whole"] || !d["whole"] {
		t.Errorf("before finish: list %v, fleet %v; want whole and not half-made", l, d)
	}
	if _, err := gw.GetComponent(ctx, marked.Name, all); err != nil {
		t.Errorf("a marked component by name = %v, want it read", err)
	}
	if _, err := gw.FinishAddingComponent(ctx, "", marked.Name, all, all); err != nil {
		t.Fatalf("finish: %v", err)
	}
	if l, d := listed(), dotted(); !l["half-made"] || !d["half-made"] {
		t.Errorf("after finish: list %v, fleet %v; want half-made in both", l, d)
	}
}
