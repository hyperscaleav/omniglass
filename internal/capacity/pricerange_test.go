package capacity

import (
	"math"
	"testing"
)

// The fewest and most passes a second each phase ran, over the steps a fit
// may read: a step that did not hold, or ran over 95 percent busy, is left
// out.
func TestPassBoundsAreTheFewestAndMostPassesAFitMayRead(t *testing.T) {
	t.Parallel()
	obs := []StepObservation{
		{Held: true, BusyShare: 0.01, Phases: map[string]PhaseRate{PhaseEventPass: {Passes: 1.2}, PhaseCalcDrain: {Passes: 1.1}, PhaseSystemPass: {Passes: 1.1}}},
		{Held: true, BusyShare: 0.5, Phases: map[string]PhaseRate{PhaseEventPass: {Passes: 2.1}, PhaseCalcDrain: {Passes: 0.9}, PhaseSystemPass: {Passes: 0.9}}},
		{Held: false, BusyShare: 0.5, Phases: map[string]PhaseRate{PhaseEventPass: {Passes: 9}}},
		{Held: true, BusyShare: 0.97, Phases: map[string]PhaseRate{PhaseEventPass: {Passes: 0.1}}},
	}
	got := PassBounds(obs)
	want := map[string]PhaseModelPasses{
		PhaseEventPass:  {Low: 1.2, High: 2.1},
		PhaseCalcDrain:  {Low: 0.9, High: 1.1},
		PhaseSystemPass: {Low: 0.9, High: 1.1},
	}
	for ph, w := range want {
		if got[ph] != w {
			t.Errorf("%s: got %+v, want %+v", ph, got[ph], w)
		}
	}
}

// priceModelHash is the evaluator hash priceModel's runs measured.
const priceModelHash = "measured-evaluator"

// priceModel is a phase model with round costs, so a price can be worked out
// by hand, measured on the evaluator priceModelHash.
func priceModel() PhaseModel {
	return PhaseModel{
		Source:  PhaseModelSource{Builds: []BenchBuild{{Commit: "c0ffee", EvaluatorHash: priceModelHash}}},
		HeldOut: PhaseModelHeldOut{Verdict: VerdictProven},
		Phases: []PhaseModelPhase{
			{Phase: PhaseEventPass, IdleMsPerPass: 2, PassesPerS: PhaseModelPasses{Low: 1, High: 2},
				Terms: []PhaseModelTerm{{Term: "BF1", MsPerUnit: 10}, {Term: "V", MsPerUnit: 0}, {Term: "Tr", MsPerUnit: 5}}},
			{Phase: PhaseCalcDrain, IdleMsPerPass: 1, PassesPerS: PhaseModelPasses{Low: 1, High: 2},
				Terms: []PhaseModelTerm{{Term: "BF1", MsPerUnit: 4}, {Term: "V", MsPerUnit: 0.5}, {Term: "Tr", MsPerUnit: 0}}},
			{Phase: PhaseSystemPass, IdleMsPerPass: 0.5, PassesPerS: PhaseModelPasses{Low: 1, High: 2},
				Terms: []PhaseModelTerm{{Term: "BM100", MsPerUnit: 0.4}, {Term: "VM", MsPerUnit: 0.1}, {Term: "Tr", MsPerUnit: 20}}},
		},
	}
}

// A fleet's work is priced phase by phase, as the bench's steps were fitted:
// each phase's idle cost per pass times its passes, plus each term's cost
// times its amount. The event pass reads the component event rules, the calc
// drain both calc kinds, and the system pass the system event rules, its
// member visits each system's visits times its members.
func TestAFleetsWorkIsPricedPhaseByPhase(t *testing.T) {
	t.Parallel()
	var f FleetWork
	// Two standards: 4 systems of 5 members and 6 of 0.
	f.Add(CatalogWork{Members: 5, ComponentEvent: CatalogKindWork{Visits: 0.5, Transitions: 0.05},
		ComponentCalc: CatalogKindWork{Visits: 0.25, Transitions: 0.25}, SystemCalc: CatalogKindWork{Visits: 0.75, Transitions: 0.75},
		SystemEvent: CatalogKindWork{Visits: 0.5, Transitions: 0.025}}, 4)
	f.Add(CatalogWork{ComponentEvent: CatalogKindWork{Visits: 1.0 / 6}}, 6)
	// Totals: event visits 3, changes 0.2; calc visits 4, changes 4; system
	// visits 2, member visits 10, changes 0.1.
	got, err := priceModel().PhaseMs(f, RangeLow)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]float64{
		PhaseEventPass:  2*1 + 10*1*(1-math.Exp(-3)) + 5*0.2,
		PhaseCalcDrain:  1*1 + 4*1*(1-math.Exp(-4)) + 0.5*4,
		PhaseSystemPass: 0.5*1 + 0.4*100*(1-math.Exp(-10.0/100)) + 0.1*10 + 20*0.1,
	}
	for ph, w := range want {
		if !closeTo(got[ph], w, 1e-9) {
			t.Errorf("%s low = %v ms a second, want %v", ph, got[ph], w)
		}
	}
	hi, err := priceModel().PhaseMs(f, RangeHigh)
	if err != nil {
		t.Fatal(err)
	}
	if w := 2*2 + 10*2*(1-math.Exp(-3.0/2)) + 5*0.2; !closeTo(hi[PhaseEventPass], w, 1e-9) {
		t.Errorf("event pass high = %v ms a second, want %v (two passes a second)", hi[PhaseEventPass], w)
	}
}

// A model with a term it cannot read, or with no passes a second, prices
// nothing.
func TestAModelItCannotReadPricesNothing(t *testing.T) {
	t.Parallel()
	m := priceModel()
	m.Phases[0].Terms[0].Term = "Q7"
	if _, err := m.PhaseMs(FleetWork{}, RangeLow); err == nil {
		t.Error("an unknown term priced")
	}
	m = priceModel()
	m.Phases[1].PassesPerS = PhaseModelPasses{}
	if _, err := m.PhaseMs(FleetWork{}, RangeLow); err == nil {
		t.Error("a phase with no passes a second priced")
	}
	m = priceModel()
	m.Phases = m.Phases[:2]
	if _, err := m.PhaseMs(FleetWork{}, RangeLow); err == nil {
		t.Error("a model missing a phase priced")
	}
}

// rangeSnapshot is one standard of two displays whose power a rule reads by
// value, a calc rule over their temperature, a system rule over their power,
// and a platform of one server reporting one metric.
func rangeSnapshot() CatalogSnapshot {
	return CatalogSnapshot{
		Products: []SnapshotProduct{
			{Name: "display", Keys: []SnapshotKey{{Key: "power", Lane: LaneProperty}, {Key: "temp", Lane: LaneMetric}}},
			{Name: "server", Keys: []SnapshotKey{{Key: "load", Lane: LaneMetric}}},
		},
		Standards: []SnapshotStandard{{Name: "room",
			Slots: []SnapshotSlot{{Name: "display", Product: "display", Count: 2, Quorum: 1}},
			Rules: []SnapshotSystemRule{{Name: "dark", Reads: []CatalogRead{{Slot: "display", Key: "power"}}, Fires: true}}}},
		ComponentRules: []SnapshotComponentRule{{Name: "power-off", Key: "power", Fires: true, Effect: EffectOutage, Products: []string{"display"}}},
		CalcRules:      []SnapshotCalcRule{{Name: "mean-temp", Keys: []string{"temp"}}},
		Platform:       SnapshotStandard{Slots: []SnapshotSlot{{Product: "server", Count: 1}}},
	}
}

func rangeBounds() []RateBound {
	return []RateBound{
		{Lane: LaneProperty, Faulted: true,
			Low:  RateValue{SamplesPerS: 1.0 / 60, ChangesPerS: 0.001, FaultsPerS: 0.0005, FaultS: 300},
			High: RateValue{SamplesPerS: 1.0 / 10, ChangesPerS: 0.01, FaultsPerS: 0.002, FaultS: 600}},
		{Lane: LaneMetric, Faulted: false,
			Low:  RateValue{SamplesPerS: 1.0 / 60, ChangesPerS: 1.0 / 120},
			High: RateValue{SamplesPerS: 1.0 / 10, ChangesPerS: 1.0 / 10}},
	}
}

// The range is the fleet priced with every rate at its low end and again at
// its high end: the standards' work times their systems, the platform's once.
// Low is never above high, phase by phase, and busy is the milliseconds a
// second over the worker's thousand, times how much slower this host is.
func TestTheRangePricesTheFleetAtBothEnds(t *testing.T) {
	t.Parallel()
	snap, bounds, m := rangeSnapshot(), rangeBounds(), priceModel()
	got, err := PriceEvaluationRange(snap, bounds, m, map[string]int{"room": 100, "gone": 7}, 1)
	if err != nil {
		t.Fatal(err)
	}
	// By hand: the same sum PriceEvaluationRange makes.
	for _, e := range []RangeEnd{RangeLow, RangeHigh} {
		filled := FillRates(snap, bounds, e)
		var f FleetWork
		f.Add(EstimateCatalogWork(BuildCatalogStandards(filled)["room"], CurrentCatalogOptions()), 100)
		f.Add(EstimateCatalogWork(BuildPlatformStandard(filled), CurrentCatalogOptions()), 1)
		want, err := m.PhaseMs(f, e)
		if err != nil {
			t.Fatal(err)
		}
		total := 0.0
		for i, ph := range CostPhases {
			if got.Phases[i].Phase != ph {
				t.Fatalf("phase %d is %s, want %s", i, got.Phases[i].Phase, ph)
			}
			v := got.Phases[i].LowMs
			if e == RangeHigh {
				v = got.Phases[i].HighMs
			}
			if !closeTo(v, want[ph], 1e-9) {
				t.Errorf("%s end %d = %v ms, want %v", ph, e, v, want[ph])
			}
			total += want[ph]
		}
		gotTotal, busy := got.LowMs, got.LowBusy
		if e == RangeHigh {
			gotTotal, busy = got.HighMs, got.HighBusy
		}
		if !closeTo(gotTotal, total, 1e-9) || !closeTo(busy, total/1000, 1e-12) {
			t.Errorf("end %d total %v ms busy %v, want %v ms busy %v", e, gotTotal, busy, total, total/1000)
		}
	}
	for _, p := range got.Phases {
		if p.LowMs > p.HighMs || p.LowMs <= 0 {
			t.Errorf("%s: low %v, high %v", p.Phase, p.LowMs, p.HighMs)
		}
	}
	if got.LowBusy > got.HighBusy || got.HighBusy <= 0 {
		t.Errorf("busy low %v, high %v", got.LowBusy, got.HighBusy)
	}
	// A host twice as slow is twice as busy; the milliseconds are the
	// bench's.
	slow, err := PriceEvaluationRange(snap, bounds, m, map[string]int{"room": 100}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if !closeTo(slow.HighBusy, 2*got.HighBusy, 1e-12) || slow.HighMs != got.HighMs {
		t.Errorf("a slower host: busy %v, ms %v; want %v, %v", slow.HighBusy, slow.HighMs, 2*got.HighBusy, got.HighMs)
	}
	// No systems: the platform's work and the idle passes alone.
	empty, err := PriceEvaluationRange(snap, bounds, m, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	if empty.HighMs >= got.HighMs || empty.LowMs < 2*1+1*1+0.5*1 {
		t.Errorf("no systems: %+v", empty)
	}
}

// With no rate bounds there is no range to price.
func TestNoBoundsNoRange(t *testing.T) {
	t.Parallel()
	if _, err := PriceEvaluationRange(rangeSnapshot(), nil, priceModel(), map[string]int{"room": 1}, 1); err == nil {
		t.Error("priced a range with no bounds")
	}
}
