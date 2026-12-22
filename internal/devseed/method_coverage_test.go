package devseed_test

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/transport"
	"github.com/hyperscaleav/omniglass/sim/simtest/shipped"
)

// everyMethodRunsHealthy holds a seeded fleet to every built collection
// method running on a healthy simulated component, planted faults aside.
func everyMethodRunsHealthy(t *testing.T, ctx context.Context, gw storage.Gateway, faults []devseed.PlantedFault, lab string) {
	t.Helper()
	all := scope.Set{All: true}
	cat := shipped.Catalog(t)
	planted := map[string]bool{}
	for _, f := range faults {
		planted[f.Label] = true
	}
	comps, err := gw.ListComponents(ctx, all)
	if err != nil {
		t.Fatal(err)
	}
	simulated := map[string]bool{}
	for _, c := range comps {
		if c.ProductHandle == nil {
			continue
		}
		if _, ok := cat.ForProduct(*c.ProductHandle); ok {
			simulated[c.ID] = true
		}
	}
	drivers, err := gw.ListDrivers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	collects, pushed := map[string]bool{}, map[string]bool{}
	for _, d := range drivers {
		if len(d.Spec) == 0 {
			continue // a stub cannot be attached
		}
		spec, err := driver.Parse(d.Spec)
		if err != nil {
			t.Fatalf("driver %s: %v", d.Name, err)
		}
		collects[d.Name] = readsCollectedValues(spec)
		pushed[d.Name] = spec.PushedOnly()
	}
	products, err := gw.ListProducts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	driverOf := map[string]string{}
	for _, p := range products {
		if p.DriverName != nil {
			driverOf[p.ID] = *p.DriverName
		}
	}
	endpoints, err := gw.ListEndpoints(ctx, all)
	if err != nil {
		t.Fatal(err)
	}

	// What each method is exercised by: the healthy simulated endpoints.
	by := map[string][]string{}
	for _, e := range endpoints {
		if e.ComponentID == nil || !simulated[*e.ComponentID] || planted[e.Label] {
			continue
		}
		where := fmt.Sprintf("%s on %s", e.Name, *e.ComponentID)
		if e.Driver == nil {
			by[e.Transport] = append(by[e.Transport], where)
			continue
		}
		if !collects[*e.Driver] {
			continue // a driver that only connects does not count
		}
		by[*e.Driver] = append(by[*e.Driver], where)
		by[e.Transport] = append(by[e.Transport], where)
	}

	// A driver that only receives pushes has no endpoint (#3633): it runs on
	// each simulated component of its product.
	for _, c := range comps {
		if c.ProductID == nil || !simulated[c.ID] {
			continue
		}
		if d := driverOf[*c.ProductID]; pushed[d] {
			by[d] = append(by[d], "pushed by "+c.Name)
		}
	}

	methods := map[string]string{}
	for name := range collects {
		methods[name] = "driver"
	}
	for _, tr := range transport.All() {
		methods[tr.Name] = "transport"
	}
	names := make([]string, 0, len(methods))
	for n := range methods {
		names = append(names, n)
	}
	sort.Strings(names)
	exercised := 0
	for _, n := range names {
		gap, gapped := devseed.MethodGaps[n]
		switch {
		case len(by[n]) > 0 && gapped:
			t.Errorf("%s %s is exercised now (%s): drop it from devseed.MethodGaps (%s)", methods[n], n, strings.Join(by[n], ", "), gap.Issue)
		case len(by[n]) > 0:
			exercised++
		case gapped && gap.Unbuilt:
			t.Errorf("%s %s is built now: MethodGaps still calls it unbuilt (%s)", methods[n], n, gap.Issue)
		case !gapped:
			t.Errorf("%s %s runs on no healthy simulated component in %s: attach it (the scenario's scene, sim_endpoints), or list it in devseed.MethodGaps with its issue", methods[n], n, lab)
		}
	}
	for n, gap := range devseed.MethodGaps {
		if _, known := methods[n]; !known && !gap.Unbuilt {
			t.Errorf("MethodGaps lists %s (%s), which is no driver or transport: delete its line", n, gap.Issue)
		}
	}
	t.Logf("%d of %d collection methods run healthy in %s; %d listed as gaps", exercised, len(methods), lab, len(devseed.MethodGaps))
}

// readsCollectedValues reports a driver that reads values off the device: a
// poll or a listener that emits.
func readsCollectedValues(spec *driver.Spec) bool {
	for _, p := range spec.Polls {
		if len(p.Emits) > 0 {
			return true
		}
	}
	for _, l := range spec.Listeners {
		if len(l.Emits) > 0 {
			return true
		}
	}
	return false
}
