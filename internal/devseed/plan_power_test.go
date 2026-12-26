package devseed_test

import (
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/scope"
)

// #2915, the one declaration: a scenario's feeds are the room's wiring, and
// the platform's power dependencies and the simulator's outlets both come
// from it. Seeding the corporate plan records each feed as a power dependency
// of the fed component, and each site's simulator is handed, for every
// component it serves, exactly the outlets the manifest's feeds name: the
// first PDU of its room by name and the outlet. A component no feed names is
// handed none. The test fails if the two disagree in either direction.
func TestSeedPlanHandsTheSimulatorTheOutletsTheScenarioDeclares(t *testing.T) {
	t.Parallel()
	ctx, gw, _ := openSeededGateway(t)
	p := corporatePlan(t, 20)
	outpostOf := func(site string) string { return "edge-" + site }
	var names []string
	for _, s := range p.Sites {
		names = append(names, outpostOf(s.Name))
	}
	planOutposts(t, ctx, gw, names...)
	if _, err := devseed.SeedPlan(ctx, gw, "", p, devseed.PlanOptions{Endpoints: true, OutpostFor: outpostOf}); err != nil {
		t.Fatal(err)
	}

	// What the manifest declares, by fed component name: "<pdu> outlet <n>".
	want := map[string][]string{}
	for _, s := range p.Sites {
		for _, sys := range s.Systems {
			for _, fill := range sys.Slots {
				for n := 1; n <= fill.Count; n++ {
					for _, f := range fill.PoweredBy {
						name := scenario.ComponentName(sys.Name, fill.Slot, n)
						want[name] = append(want[name], fmt.Sprintf("%s outlet %s", scenario.ComponentName(sys.Name, f.Slot, 1), f.Outlet))
					}
				}
			}
		}
	}
	if len(want) == 0 {
		t.Fatal("the corporate plan declares no feeds")
	}

	got := map[string][]string{}
	nameOf := map[string]string{}
	for _, s := range p.Sites {
		devices, err := gw.OutpostSimDevices(ctx, outpostOf(s.Name), scope.Set{All: true}, scope.Set{All: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range devices {
			nameOf[d.ComponentID] = d.Name
		}
		for _, d := range devices {
			for _, f := range d.PoweredBy {
				got[d.Name] = append(got[d.Name], fmt.Sprintf("%s outlet %s", nameOf[f.Source], f.Outlet))
			}
		}
	}
	for _, m := range []map[string][]string{want, got} {
		for k := range m {
			slices.Sort(m[k])
		}
	}
	if !maps.EqualFunc(want, got, slices.Equal) {
		for name := range want {
			if !slices.Equal(want[name], got[name]) {
				t.Errorf("%s: the scenario declares %v, the simulator is handed %v", name, want[name], got[name])
			}
		}
		for name := range got {
			if _, ok := want[name]; !ok {
				t.Errorf("%s: the simulator is handed %v, which the scenario does not declare", name, got[name])
			}
		}
	}
}
