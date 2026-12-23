package labload

import (
	"math"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
)

// Every reference, and the held-back standard, is a standard the university
// scenario builds, named as the variant it is.
func TestTheReferencesAreTheUniversitysStandards(t *testing.T) {
	t.Parallel()
	m, err := scenario.Shipped(Scenario)
	if err != nil {
		t.Fatal(err)
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range append([]string{HeldBack}, References...) {
		if _, err := m.StandardRef(cat, ref); err != nil {
			t.Errorf("%s: %v", ref, err)
		}
	}
	for _, ref := range References {
		if ref == HeldBack {
			t.Errorf("%s is held back from the fit and is also a reference", ref)
		}
	}
}

// Each lab product has its rates: a product with a driver reports keys, each
// sampled at its driver's polls, with no more changes than samples, and the
// changes are what its simulator makes (a product with none has none).
func TestProductLoadsAreReadFromTheCatalog(t *testing.T) {
	t.Parallel()
	loads, err := ProductLoads()
	if err != nil {
		t.Fatal(err)
	}
	if len(loads) == 0 {
		t.Fatal("no product loads")
	}
	reporting := 0
	for name, l := range loads {
		if l.Product != name {
			t.Errorf("%s is named %q", name, l.Product)
		}
		if len(l.Keys) > 0 {
			reporting++
		}
		for _, k := range l.Keys {
			if k.Key == "" || k.SamplesPerS <= 0 || k.ChangesPerS < 0 || k.ChangesPerS > k.SamplesPerS+1e-12 {
				t.Errorf("%s %+v: want a key sampled at a rate with no more changes than samples", name, k)
			}
		}
	}
	if reporting < 10 {
		t.Errorf("%d products report keys, want the lab's devices", reporting)
	}
	// A projector reports its power every poll and changes it far less often
	// than it is sampled: the rates are the simulator's, not the poll's.
	any := false
	for _, l := range loads {
		for _, k := range l.Keys {
			if k.ChangesPerS > 0 && k.ChangesPerS < k.SamplesPerS/2 {
				any = true
			}
		}
	}
	if !any {
		t.Error("no key changes less often than it is sampled: the simulators' changes were not read")
	}
}

// A product's changes are spread over its keys by their share of its samples,
// and no key changes more often than it is sampled.
func TestChangesSpreadByShareOfSamples(t *testing.T) {
	t.Parallel()
	got := spreadChanges([]KeyRate{{Key: "a", SamplesPerS: 3}, {Key: "b", SamplesPerS: 1}}, 2)
	if math.Abs(got[0].ChangesPerS-1.5) > 1e-9 || math.Abs(got[1].ChangesPerS-0.5) > 1e-9 {
		t.Errorf("spread %+v, want 1.5 and 0.5 by their shares", got)
	}
	capped := spreadChanges([]KeyRate{{Key: "a", SamplesPerS: 1}, {Key: "b", SamplesPerS: 1}}, 10)
	if capped[0].ChangesPerS != 1 || capped[1].ChangesPerS != 1 {
		t.Errorf("spread %+v, want each capped at its samples", capped)
	}
	if got := spreadChanges(nil, 5); len(got) != 0 {
		t.Errorf("no keys spread to %+v", got)
	}
}
