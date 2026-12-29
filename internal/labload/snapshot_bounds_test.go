package labload

import (
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/capacity"
)

// benchedStandards are the standards the bench's standards section ran.
func benchedStandards(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, c := range measuredSteps(t, 0) {
		if !slices.Contains(out, c.standard) {
			out = append(out, c.standard)
		}
	}
	if len(out) == 0 {
		t.Fatal("the bench ran no standard")
	}
	return out
}

// Every benched product's key sits inside its kind's bounds: the bounds are
// read from those keys and nothing else. A key's changes are read over all
// the time, its fault and the bench's hold after it included.
func TestEveryBenchedKeySitsInsideItsKindsBounds(t *testing.T) {
	t.Parallel()
	snap := benchSnapshot(t)
	benched := benchedStandards(t)
	bounds := capacity.RateBoundsOf(snap, benched)
	if len(bounds) == 0 {
		t.Fatal("no bounds")
	}
	// A product's key is faulted when a rule bound to that product, or to a
	// transport whose endpoint check lands the key, reads it by value.
	landed := map[string]bool{}
	for _, e := range snap.Endpoints {
		landed[e.Key] = true
	}
	faultedOf := func(product, key string) bool {
		for _, r := range snap.ComponentRules {
			if r.Key == key && !r.ReadsTime && (slices.Contains(r.Products, product) || (len(r.Transports) > 0 && landed[key])) {
				return true
			}
		}
		return false
	}
	products := map[string]capacity.SnapshotProduct{}
	for _, p := range snap.Products {
		products[p.Name] = p
	}
	checked := 0
	for _, s := range snap.Standards {
		if !slices.Contains(benched, s.Name) {
			continue
		}
		for _, sl := range s.Slots {
			for _, k := range products[sl.Product].Keys {
				faulted := faultedOf(sl.Product, k.Key)
				i := slices.IndexFunc(bounds, func(b capacity.RateBound) bool { return b.Lane == k.Lane && b.Faulted == faulted })
				if i < 0 {
					t.Fatalf("%s %s: no bound of its kind", sl.Product, k.Key)
				}
				lo, hi := bounds[i].Low, bounds[i].High
				in := func(v, l, h float64) bool { return l <= v && v <= h }
				up := math.Min(1, math.Max(0, 1-k.Fault.PerS*(k.Fault.DurationS+k.Fault.QuietS)))
				ok := in(k.SamplesPerS, lo.SamplesPerS, hi.SamplesPerS) && in(k.ChangesPerS*up, lo.ChangesPerS, hi.ChangesPerS)
				if faulted {
					ok = ok && in(k.Fault.PerS, lo.FaultsPerS, hi.FaultsPerS) && in(k.Fault.DurationS, lo.FaultS, hi.FaultS)
				}
				if !ok {
					t.Errorf("%s %s %+v outside %+v", sl.Product, k.Key, k, bounds[i])
				}
				checked++
			}
		}
	}
	if checked == 0 {
		t.Fatal("checked no key")
	}
}

// The range brackets the lab's own estimate: filled at the low end, each
// benched standard makes no more work of any kind than the lab's declared
// rates make, and at the high end no less. So a reader given the range is
// never told less than the high end the bench could have seen, nor more than
// its low end.
func TestTheRangeBracketsTheLabEstimate(t *testing.T) {
	t.Parallel()
	snap := benchSnapshot(t)
	benched := benchedStandards(t)
	bounds := capacity.RateBoundsOf(snap, benched)
	o := capacity.CurrentCatalogOptions()
	lab := capacity.BuildCatalogStandards(snap)
	lo := capacity.BuildCatalogStandards(capacity.FillRates(snap, bounds, capacity.RangeLow))
	hi := capacity.BuildCatalogStandards(capacity.FillRates(snap, bounds, capacity.RangeHigh))
	for _, name := range benched {
		w, l, h := capacity.EstimateCatalogWork(lab[name], o), capacity.EstimateCatalogWork(lo[name], o), capacity.EstimateCatalogWork(hi[name], o)
		for _, kind := range capacity.CatalogKinds() {
			for _, c := range []struct {
				what      string
				lo, w, hi float64
			}{
				{"visits", l.Of(kind).Visits, w.Of(kind).Visits, h.Of(kind).Visits},
				{"transitions", l.Of(kind).Transitions, w.Of(kind).Transitions, h.Of(kind).Transitions},
			} {
				if c.lo > c.w*(1+1e-9) || c.w > c.hi*(1+1e-9) {
					t.Errorf("%s %s %s: low %.6g, lab %.6g, high %.6g", name, kind, c.what, c.lo, c.w, c.hi)
				}
			}
		}
	}
}

// phaseModel is the phase model the unit-cost table ships.
func phaseModel(t *testing.T) capacity.PhaseModel {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "src", "generated", "unitcosts.json"))
	if err != nil {
		t.Fatal(err)
	}
	f, err := capacity.ParseUnitCosts(b)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range f.Classes {
		if c.PhaseModel != nil {
			return *c.PhaseModel
		}
	}
	t.Fatal("the unit-cost table has no phase model")
	return capacity.PhaseModel{}
}

// The range brackets the lab's own price too: priced by the phase model, each
// benched standard's milliseconds a second in every phase, at any fleet size,
// are no more at the low end than at the lab's declared rates, and no less at
// the high end. The passes a second are held the same across the three so
// the rates alone are compared; the range itself, low passes at the low end
// and high at the high, is wider still.
func TestTheRangeBracketsTheLabPrice(t *testing.T) {
	t.Parallel()
	snap := benchSnapshot(t)
	benched := benchedStandards(t)
	bounds := capacity.RateBoundsOf(snap, benched)
	m := phaseModel(t)
	o := capacity.CurrentCatalogOptions()
	lab := capacity.BuildCatalogStandards(snap)
	lo := capacity.BuildCatalogStandards(capacity.FillRates(snap, bounds, capacity.RangeLow))
	hi := capacity.BuildCatalogStandards(capacity.FillRates(snap, bounds, capacity.RangeHigh))
	price := func(st capacity.CatalogStandard, n float64, passes capacity.RangeEnd) map[string]float64 {
		var f capacity.FleetWork
		f.Add(capacity.EstimateCatalogWork(st, o), n)
		ms, err := m.PhaseMs(f, passes)
		if err != nil {
			t.Fatal(err)
		}
		return ms
	}
	for _, name := range benched {
		for _, n := range []float64{1, 100, 1000, 10000} {
			for _, passes := range []capacity.RangeEnd{capacity.RangeLow, capacity.RangeHigh} {
				l, w, h := price(lo[name], n, passes), price(lab[name], n, passes), price(hi[name], n, passes)
				for _, ph := range capacity.CostPhases {
					if l[ph] > w[ph]*(1+1e-9) || w[ph] > h[ph]*(1+1e-9) {
						t.Errorf("%s at %v systems, %s (passes end %d): low %.6g ms, lab %.6g, high %.6g", name, n, ph, passes, l[ph], w[ph], h[ph])
					}
				}
			}
			l, h := price(lo[name], n, capacity.RangeLow), price(hi[name], n, capacity.RangeHigh)
			for _, ph := range capacity.CostPhases {
				if l[ph] > h[ph] {
					t.Errorf("%s at %v systems, %s: low %.6g ms above high %.6g", name, n, ph, l[ph], h[ph])
				}
			}
		}
	}
	// The whole lab fleet, a thousand systems of every benched standard and
	// the platform once, priced as an install's range.
	systems := map[string]int{}
	for _, name := range benched {
		systems[name] = 1000
	}
	r, err := capacity.PriceEvaluationRange(snap, bounds, m, systems, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range r.Phases {
		if p.LowMs > p.HighMs || p.LowMs <= 0 {
			t.Errorf("%s: low %v ms, high %v ms", p.Phase, p.LowMs, p.HighMs)
		}
	}
	t.Logf("%d systems of each of %d standards: %.1f..%.1f ms a second, busy %.3f..%.3f", 1000, len(benched), r.LowMs, r.HighMs, r.LowBusy, r.HighBusy)
}
