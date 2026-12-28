package labload

import (
	"math"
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
	faulted := map[string]bool{}
	for _, r := range snap.ComponentRules {
		faulted[r.Key] = faulted[r.Key] || !r.ReadsTime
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
				i := slices.IndexFunc(bounds, func(b capacity.RateBound) bool { return b.Lane == k.Lane && b.Faulted == faulted[k.Key] })
				if i < 0 {
					t.Fatalf("%s %s: no bound of its kind", sl.Product, k.Key)
				}
				lo, hi := bounds[i].Low, bounds[i].High
				in := func(v, l, h float64) bool { return l <= v && v <= h }
				up := math.Min(1, math.Max(0, 1-k.Fault.PerS*(k.Fault.DurationS+k.Fault.QuietS)))
				ok := in(k.SamplesPerS, lo.SamplesPerS, hi.SamplesPerS) && in(k.ChangesPerS*up, lo.ChangesPerS, hi.ChangesPerS)
				if faulted[k.Key] {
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
