package devseed_test

import (
	"sort"
	"strings"
	"testing"

	simcomponent "github.com/hyperscaleav/omniglass/sim/component"

	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/sim/simtest/shipped"
)

// TestEverySeededComponentIsSimulatedOrAccountedFor holds the lab to "every
// seeded component is collected" (#1359, #1266). Every component the dev fleet
// places (its sim_components included) has a product a simulator profile
// serves, or one the coverage accounting (sim/component/coverage.go) lists:
//   - unsimulated, with the issue that adds its profile;
//   - passive, with no network interface and how it is watched instead.
//
// No component is without a product: nothing can simulate one (the simulator
// serves products), so a fixture adding one fails here. The catalog test
// (sim) holds the coverage accounting (sim/component/coverage.go) itself true; this holds the fleet the lab
// actually places to it, so a fixture adding a component of an unserved,
// unlisted product fails here, naming the product and its components.
func TestEverySeededComponentIsSimulatedOrAccountedFor(t *testing.T) {
	t.Parallel()
	s, err := devseed.LookupScenario("dev")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := s.Doc()
	if err != nil {
		t.Fatal(err)
	}
	cat := shipped.Catalog(t)
	cov := simcomponent.Accounted()

	byProduct := map[string][]string{}
	// The components the seed places, and the ones it places only with the
	// simulator on (sim_components: the UCC platform, which only a simulator can
	// answer for).
	for _, c := range append(append([]devseed.Component(nil), doc.Components...), doc.SimComponents...) {
		if c.Product == "" {
			t.Errorf("component %s has no product, so nothing can simulate it: give it a product (#1368)", c.Key)
			continue
		}
		byProduct[c.Product] = append(byProduct[c.Product], c.Key)
	}
	products := make([]string, 0, len(byProduct))
	for p := range byProduct {
		products = append(products, p)
	}
	sort.Strings(products)
	simulated, pending, passive := 0, 0, 0
	pendingProducts := 0
	for _, p := range products {
		comps := byProduct[p]
		_, served := cat.ForProduct(p)
		_, isPending := cov.Unsimulated[p]
		_, isPassive := cov.Passive[p]
		switch {
		case served && isPending:
			t.Errorf("%s is simulated now; drop it from the coverage accounting's unsimulated", p)
		case served:
			simulated += len(comps)
		case isPending:
			pending += len(comps)
			pendingProducts++
		case isPassive:
			passive += len(comps)
		default:
			t.Errorf("%s is placed (%s) but no simulator profile serves it and the coverage accounting (sim/component/coverage.go) does not list it: write its profile, or list it as unsimulated with its issue (or passive, if it has no network interface)", p, strings.Join(comps, ", "))
		}
	}
	t.Logf("dev fleet: %d components simulated, %d awaiting a profile (%d products), %d passive",
		simulated, pending, pendingProducts, passive)
}

// The dev fleet places one UCC shape (#1390): the account-wide
// conduit. The per-room ucc-service component, its webhook endpoint and its
// product are retired, and the room bindings hang off the conduit.
func TestDevFleetPlacesOnlyTheUCCPlatformConduit(t *testing.T) {
	t.Parallel()
	s, err := devseed.LookupScenario("dev")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := s.Doc()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range append(append([]devseed.Component(nil), doc.Components...), doc.SimComponents...) {
		if c.Product == "ucc-service" || c.Key == "ucc-service" {
			t.Errorf("component %s is the retired per-room ucc-service (#1390)", c.Key)
		}
	}
	for _, e := range doc.SimEndpoints {
		if e.Component == "ucc-service" {
			t.Errorf("sim endpoint %q is on the retired ucc-service component (#1390)", e.Label)
		}
	}
	conduits := 0
	for _, c := range doc.SimComponents {
		if strings.HasPrefix(c.Product, "ucc-") {
			conduits++
		}
	}
	if conduits != 1 {
		t.Errorf("the dev fleet places %d UCC conduits, want 1", conduits)
	}
	for _, p := range seed.ShippedProducts() {
		if p.Name == "ucc-service" {
			t.Error("the ucc-service product is still seeded (#1390)")
		}
	}
}
