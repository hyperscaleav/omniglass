package storage_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// BenchmarkPlacement measures the one placement resolver (#3514) on a fleet of
// 3,000 endpoints over a realistic place tree: 3 campuses, 4 buildings each, 3
// floors each, 5 rooms each (180 rooms), about 17 components a room, every
// tenth a child of the one before it with no place of its own. Six outposts
// take them. It runs the same reads twice on the same fleet, first with no
// binding anywhere (the cost placement adds when nothing is bound) and then
// with bindings at every level: the platform, every campus, half the
// buildings, some floors and rooms, and a spread of components, about 130 in
// all. Like every benchmark in this package it asserts nothing and is inert
// under `make test`; run it with
//
//	go test ./internal/storage/ -run '^$' -bench BenchmarkPlacement -benchtime 20x -v
//
// and the first run logs the EXPLAIN (ANALYZE) of the worklist statement.
func BenchmarkPlacement(b *testing.B) {
	f := placementFleet(b)
	ctx := context.Background()
	all := scope.Set{All: true}
	// Start from nothing bound, whatever an earlier -count left.
	f.setBindings(b, false)

	for _, state := range []string{"unbound", "bound"} {
		if state == "bound" {
			f.setBindings(b, true)
		}
		b.Run(state+"/view-all-3000", func(b *testing.B) {
			n := 0
			for b.Loop() {
				var err error
				if n, err = f.gw.PlacementCount(ctx); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(n), "placed/op")
		})
		b.Run(state+"/worklist-pull", func(b *testing.B) {
			held := 0
			for b.Loop() {
				wl, err := f.gw.OutpostWorklist(ctx, "edge-2")
				if err != nil {
					b.Fatal(err)
				}
				held = len(wl.Tasks)
			}
			b.ReportMetric(float64(held), "tasks/op")
		})
		b.Run(state+"/resolve-task-owners-200", func(b *testing.B) {
			for b.Loop() {
				if _, err := f.gw.ResolveTaskOwners(ctx, "edge-2", f.taskIDs[:200]); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(state+"/get-one-endpoint", func(b *testing.B) {
			for b.Loop() {
				if _, err := f.gw.GetEndpoint(ctx, f.endpointIDs[1234], all); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(state+"/resolve-one-component", func(b *testing.B) {
			for b.Loop() {
				if _, err := f.gw.ResolvePlacement(ctx, f.componentIDs[1234], all); err != nil {
					b.Fatal(err)
				}
			}
		})
		plan, err := f.gw.PlacementExplain(ctx, storage.PlacementWorklistSQL(), "edge-2")
		if err != nil {
			b.Fatal(err)
		}
		b.Logf("%s: worklist statement plan:\n%s", state, plan)
	}
	// The same three hot statements as they read before bindings existed
	// (collector straight off endpoint.outpost_id), on this fleet with every
	// resolved outpost written onto its pin, so each returns what the resolver
	// does. This is the comparison the placement cost is judged against.
	if err := f.gw.PlacementMaterializePins(ctx); err != nil {
		b.Fatal(err)
	}
	b.Run("before-bindings/worklist-pull", func(b *testing.B) {
		n := 0
		for b.Loop() {
			var err error
			if n, err = f.gw.PlacementRun(ctx, storage.PlacementPinWorklistSQL(), "edge-2"); err != nil {
				b.Fatal(err)
			}
		}
		b.ReportMetric(float64(n), "tasks/op")
	})
	b.Run("before-bindings/resolve-task-owners-200", func(b *testing.B) {
		for b.Loop() {
			if _, err := f.gw.PlacementRun(ctx, storage.PlacementPinOwnersSQL(), f.taskIDs[:200], "edge-2"); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("before-bindings/get-one-endpoint", func(b *testing.B) {
		for b.Loop() {
			if _, err := f.gw.PlacementGetEndpointBefore(ctx, f.endpointIDs[1234], all); err != nil {
				b.Fatal(err)
			}
		}
	})
}

type placementBenchFleet struct {
	gw           *storage.PG
	endpointIDs  []string
	componentIDs []string
	taskIDs      []string
	// bindings are the owners to bind: kind, name, outpost.
	bindings []struct{ kind, owner, outpost string }
}

var (
	placementFleetOnce sync.Once
	placementFleetVal  *placementBenchFleet
)

func placementFleet(b *testing.B) *placementBenchFleet {
	b.Helper()
	placementFleetOnce.Do(func() { placementFleetVal = buildPlacementFleet(b) })
	return placementFleetVal
}

func buildPlacementFleet(b *testing.B) *placementBenchFleet {
	b.Helper()
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(b))
	if err != nil {
		b.Fatalf("open gateway: %v", err)
	}
	if err := seed.Run(ctx, gw); err != nil {
		b.Fatalf("seed: %v", err)
	}
	all := scope.Set{All: true}
	f := &placementBenchFleet{gw: gw}
	for i := 1; i <= 6; i++ {
		if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: fmt.Sprintf("edge-%d", i)}, all, all); err != nil {
			b.Fatal(err)
		}
	}
	outpost := func(i int) string { return fmt.Sprintf("edge-%d", i%6+1) }
	f.bindings = append(f.bindings, struct{ kind, owner, outpost string }{"platform", "", "edge-1"})
	var rooms []string
	for c := range 3 {
		campus := fmt.Sprintf("p-c%d", c)
		mustLocation(b, gw, campus, "campus", nil)
		f.bindings = append(f.bindings, struct{ kind, owner, outpost string }{"location", campus, outpost(c + 1)})
		for bl := range 4 {
			bldg := fmt.Sprintf("%s-b%d", campus, bl)
			mustLocation(b, gw, bldg, "building", strptr(campus))
			if bl%2 == 0 {
				f.bindings = append(f.bindings, struct{ kind, owner, outpost string }{"location", bldg, outpost(c + bl + 2)})
			}
			for fl := range 3 {
				floor := fmt.Sprintf("%s-f%d", bldg, fl)
				mustLocation(b, gw, floor, "floor", strptr(bldg))
				if fl == 1 && bl%2 == 1 {
					f.bindings = append(f.bindings, struct{ kind, owner, outpost string }{"location", floor, outpost(c + bl + fl)})
				}
				for r := range 5 {
					room := fmt.Sprintf("%s-r%d", floor, r)
					mustLocation(b, gw, room, "room", strptr(floor))
					rooms = append(rooms, room)
					if r == 0 && fl == 2 {
						f.bindings = append(f.bindings, struct{ kind, owner, outpost string }{"location", room, outpost(c + r + fl)})
					}
				}
			}
		}
	}
	// 3,000 components over the 180 rooms, one tcp endpoint each, built by a
	// few workers. Every tenth is a child with no room of its own.
	const total = 3000
	names := make([]string, total)
	for i := range names {
		names[i] = fmt.Sprintf("p-comp-%d", i)
	}
	f.endpointIDs = make([]string, total)
	f.componentIDs = make([]string, total)
	var wg sync.WaitGroup
	for w := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := w; i < total; i += 8 {
				if i%10 == 9 {
					continue // a child goes in once its parent is there
				}
				c, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: names[i], LocationName: strptr(rooms[i%len(rooms)])}, all, all, all, all, all)
				if err != nil {
					b.Errorf("create component %s: %v", names[i], err)
					return
				}
				f.componentIDs[i] = c.ID
			}
		}()
	}
	wg.Wait()
	if b.Failed() {
		b.FailNow()
	}
	for i := 9; i < total; i += 10 {
		c, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: names[i], ParentName: strptr(names[i-1])}, all, all, all, all, all)
		if err != nil {
			b.Fatalf("create child %s: %v", names[i], err)
		}
		f.componentIDs[i] = c.ID
	}
	for i := 0; i < total; i++ {
		if f.componentIDs[i] == "" {
			b.Fatalf("component %s was not created", names[i])
		}
	}
	for w := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := w; i < total; i += 8 {
				ep, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{
					Transport: "tcp", Component: strptr(names[i]),
					Params: []byte(fmt.Sprintf(`{"target":"10.%d.%d.%d:22"}`, i/60000, i/250%250, i%250+1)),
				}, all)
				if err != nil {
					b.Errorf("create endpoint on %s: %v", names[i], err)
					return
				}
				f.endpointIDs[i] = ep.ID
			}
		}()
	}
	wg.Wait()
	if b.Failed() {
		b.FailNow()
	}
	wl, err := gw.OutpostWorklist(ctx, storage.ServerToken)
	if err != nil {
		b.Fatal(err)
	}
	for _, t := range wl.Tasks {
		f.taskIDs = append(f.taskIDs, t.ID)
	}
	if len(f.taskIDs) < 200 {
		b.Fatalf("the server holds %d tasks, want the whole fleet", len(f.taskIDs))
	}
	// A few component bindings, over a spread of components, tenth ones in
	// particular so a child's own binding is in the mix.
	for i := 5; i < total; i += 100 {
		f.bindings = append(f.bindings, struct{ kind, owner, outpost string }{"component", names[i], outpost(i)})
	}
	return f
}

// setBindings makes the fleet's bindings stand, or removes every one.
func (f *placementBenchFleet) setBindings(b *testing.B, on bool) {
	b.Helper()
	ctx := context.Background()
	all := scope.Set{All: true}
	for _, bd := range f.bindings {
		if on {
			if _, err := f.gw.SetOutpostBinding(ctx, "", bd.kind, bd.owner, strptr(bd.outpost), storage.AnyOutpost, all, all, true, allSecrets); err != nil {
				b.Fatalf("bind %s %s: %v", bd.kind, bd.owner, err)
			}
			continue
		}
		if err := f.gw.DeleteOutpostBinding(ctx, "", bd.kind, bd.owner, all, all, true, allSecrets); err != nil && err != storage.ErrOutpostBindingNotFound {
			b.Fatalf("unbind %s %s: %v", bd.kind, bd.owner, err)
		}
	}
}
