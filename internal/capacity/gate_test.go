package capacity

import "testing"

// The gate (#3621): the evaluation queue's forecast is shown only when the
// phase model passed its held-out check and the install's catalog could be
// priced as a range. Shown, the row reads the range, not the old single
// figure from the bench's evaluations per system.

// gateCosts is the unit costs with a phase model whose verdict is verdict,
// with rate bounds to price at.
func gateCosts(verdict string) SizingCosts {
	c := unitCosts()
	m := priceModel()
	m.HeldOut.Verdict = verdict
	m.RateBounds = rangeBounds()
	c.PhaseModel = &m
	return c
}

func gateCatalog(systems int) *EvaluationCatalog {
	return &EvaluationCatalog{Snapshot: rangeSnapshot(), SystemsByStandard: map[string]int{"room": systems}}
}

func TestTheGateReadsTheVerdictAndThePrice(t *testing.T) {
	t.Parallel()
	proven, unproven, blank, stale, staleUnproven := priceModel(), priceModel(), priceModel(), priceModel(), priceModel()
	unproven.HeldOut.Verdict, blank.HeldOut.Verdict = VerdictUnproven, ""
	stale.MeasuredOnCurrentEvaluator = false
	staleUnproven.MeasuredOnCurrentEvaluator, staleUnproven.HeldOut.Verdict = false, VerdictUnproven
	for _, m := range []*PhaseModel{&proven, &unproven, &blank, &stale, &staleUnproven} {
		m.RateBounds = rangeBounds()
	}
	unbounded := priceModel()
	unbounded.MeasuredOnCurrentEvaluator = false
	for _, c := range []struct {
		name   string
		m      *PhaseModel
		priced bool
		want   string
	}{
		{"proven and priced", &proven, true, ""},
		{"unproven", &unproven, true, ForecastNotProven},
		{"no verdict", &blank, true, ForecastNotProven},
		{"no phase model", nil, false, ForecastNotPriced},
		{"proven but not priced", &proven, false, ForecastNotPriced},
		// Measured on older evaluation code (#3620): stale, checked before
		// the verdict, after a model with nothing to price at.
		{"stale", &stale, true, ForecastStale},
		{"stale and unproven", &staleUnproven, true, ForecastStale},
		{"stale and not priced", &stale, false, ForecastStale},
		{"stale with no rate bounds", &unbounded, false, ForecastNotPriced},
	} {
		if got := EvaluationGate(c.m, c.priced); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestAProvenModelShowsTheEvaluationRange(t *testing.T) {
	t.Parallel()
	costs := gateCosts(VerdictProven)
	old := q(Model(benchVolume(100), costs, planDep(), nil), QueueEvaluation)
	v := BuildLiveView(nil, benchVolume(100), costs, planDep(), nil, gateCatalog(100))
	e := vq(v, QueueEvaluation)
	r, err := PriceEvaluationRange(rangeSnapshot(), rangeBounds(), *costs.PhaseModel, map[string]int{"room": 100}, planDep().Speed.Ratio)
	if err != nil {
		t.Fatal(err)
	}
	if e.Withheld != "" || !e.HasRange || !e.Calibrated {
		t.Fatalf("evaluation row = %+v, want its range shown", e)
	}
	if e.ForecastLow != r.LowBusy || e.ForecastHigh != r.HighBusy {
		t.Errorf("range %v..%v, want %v..%v", e.ForecastLow, e.ForecastHigh, r.LowBusy, r.HighBusy)
	}
	// The row's one figure is the range's high end, never the old figure.
	if e.Forecast != r.HighBusy || near(e.Forecast, old.Forecast) {
		t.Errorf("forecast %v, want the high end %v (the old figure was %v)", e.Forecast, r.HighBusy, old.Forecast)
	}
	if !near(e.Headroom, HeadroomTo(r.HighBusy, e.Target)) {
		t.Errorf("headroom %v, want %v", e.Headroom, HeadroomTo(r.HighBusy, e.Target))
	}
	// The database pool and the server CPU still lean on the old costs.
	for _, name := range []Queue{QueueDatabasePool, QueueServerCPU} {
		if got := vq(v, name); got.Withheld != ForecastNotProven {
			t.Errorf("%s withheld %q, want %q", name, got.Withheld, ForecastNotProven)
		}
	}
}

// Full at and late at are read from the high end: the fewest systems, at the
// install's own mix, at which the high end reaches 100 percent and the target.
func TestFullAtAndLateAtReadTheHighEnd(t *testing.T) {
	t.Parallel()
	costs := gateCosts(VerdictProven)
	costs.MeasuredUpTo = 0
	v := BuildLiveView(nil, benchVolume(100), costs, planDep(), nil, gateCatalog(100))
	e := vq(v, QueueEvaluation)
	high := func(n int) float64 {
		r, err := PriceEvaluationRange(rangeSnapshot(), rangeBounds(), *costs.PhaseModel, map[string]int{"room": n}, 1)
		if err != nil {
			t.Fatal(err)
		}
		return r.HighBusy
	}
	for _, c := range []struct {
		name string
		at   int
		mark float64
	}{{"full", e.FullAtSystems, 1}, {"late", e.LateAtSystems, e.Target}} {
		if c.at <= 0 {
			t.Fatalf("%s at %d systems, want a fleet size", c.name, c.at)
		}
		if high(c.at+1) < c.mark || high(c.at-1) >= c.mark {
			t.Errorf("%s at %d: high end %v there, %v one system before, mark %v", c.name, c.at, high(c.at+1), high(c.at-1), c.mark)
		}
	}
	if e.FullAtSystems <= e.LateAtSystems {
		t.Errorf("full at %d is not past late at %d", e.FullAtSystems, e.LateAtSystems)
	}
	// Never past the largest fleet the bench measured.
	costs.MeasuredUpTo = e.LateAtSystems / 2
	capped := vq(BuildLiveView(nil, benchVolume(100), costs, planDep(), nil, gateCatalog(100)), QueueEvaluation)
	if capped.FullAtSystems != costs.MeasuredUpTo || !capped.FullAtLeast || capped.LateAtSystems != costs.MeasuredUpTo || !capped.LateAtLeast {
		t.Errorf("capped at %d: full %d (%v), late %d (%v)", costs.MeasuredUpTo, capped.FullAtSystems, capped.FullAtLeast, capped.LateAtSystems, capped.LateAtLeast)
	}
}

// The bottleneck is read from the range's high end: a small fleet leaves the
// evaluation queue well under its target, a large one puts it first.
func TestTheBottleneckReadsTheHighEnd(t *testing.T) {
	t.Parallel()
	costs := gateCosts(VerdictProven)
	small := BuildLiveView(nil, benchVolume(12000), costs, planDep(), nil, gateCatalog(1))
	if e := vq(small, QueueEvaluation); e.ForecastHigh/e.Target >= vq(small, QueueIngest).Forecast/vq(small, QueueIngest).Target {
		t.Fatalf("fixture: evaluation %v of %v should sit under ingest %+v", e.ForecastHigh, e.Target, vq(small, QueueIngest))
	}
	if small.Bottleneck == QueueEvaluation {
		t.Error("a small range is the bottleneck")
	}
	big := BuildLiveView(nil, benchVolume(100), costs, planDep(), nil, gateCatalog(100000))
	if big.Bottleneck != QueueEvaluation || !vq(big, QueueEvaluation).Bottleneck {
		t.Errorf("bottleneck %s, want the evaluation queue at its high end %v", big.Bottleneck, vq(big, QueueEvaluation).ForecastHigh)
	}
	if e := vq(big, QueueEvaluation); e.Action != ScaleOut {
		t.Errorf("action %s past scale at %v, want %s", e.Action, e.ScaleAt, ScaleOut)
	}
	// The plan names the gap the high end makes.
	gap := false
	for _, g := range big.Plan.Gaps {
		gap = gap || (g.Queue == QueueEvaluation && g.Forecast == vq(big, QueueEvaluation).ForecastHigh)
	}
	if !gap || big.Plan.Fits {
		t.Errorf("plan %+v, want the evaluation gap at the high end", big.Plan)
	}
	// The reference ceiling is the old figure's: it is not shown beside the
	// range.
	if big.Ceiling.HasReference {
		t.Errorf("ceiling %+v carries a reference from the old figure", big.Ceiling)
	}
}

func TestAnUnprovenModelWithholdsTheRange(t *testing.T) {
	t.Parallel()
	v := BuildLiveView(nil, benchVolume(100), gateCosts(VerdictUnproven), planDep(), nil, gateCatalog(100000))
	e := vq(v, QueueEvaluation)
	if e.Withheld != ForecastNotProven || e.FullAtSystems != 0 || e.LateAtSystems != 0 || e.Bottleneck || e.Action != ScaleNone {
		t.Errorf("evaluation row = %+v, want withheld as not proven", e)
	}
	if v.Bottleneck == QueueEvaluation {
		t.Error("a withheld forecast is the bottleneck")
	}
	for _, g := range v.Plan.Gaps {
		if g.Queue == QueueEvaluation {
			t.Errorf("the plan names a gap from a withheld forecast: %+v", g)
		}
	}
}

// A model measured on older evaluation code withholds the range as stale,
// whatever its verdict (#3620): its costs are of code that has changed.
func TestAStaleModelWithholdsTheRange(t *testing.T) {
	t.Parallel()
	costs := gateCosts(VerdictProven)
	costs.PhaseModel.MeasuredOnCurrentEvaluator = false
	v := BuildLiveView(nil, benchVolume(100), costs, planDep(), nil, gateCatalog(100000))
	e := vq(v, QueueEvaluation)
	if e.Withheld != ForecastStale || e.FullAtSystems != 0 || e.LateAtSystems != 0 || e.Bottleneck || e.Action != ScaleNone {
		t.Errorf("evaluation row = %+v, want withheld as stale", e)
	}
	if v.Bottleneck == QueueEvaluation {
		t.Error("a withheld forecast is the bottleneck")
	}
}

func TestNoPhaseModelWithholdsAsNotPriced(t *testing.T) {
	t.Parallel()
	costs := gateCosts(VerdictProven)
	costs.PhaseModel = nil
	e := vq(BuildLiveView(nil, benchVolume(100), costs, planDep(), nil, gateCatalog(100)), QueueEvaluation)
	if e.Withheld != ForecastNotPriced || e.HasRange || e.FullAtSystems != 0 {
		t.Errorf("evaluation row = %+v, want withheld as not priced", e)
	}
	// A proven model with no rate bounds, or no catalog read, prices nothing.
	costs = gateCosts(VerdictProven)
	costs.PhaseModel.RateBounds = nil
	if e := vq(BuildLiveView(nil, benchVolume(100), costs, planDep(), nil, gateCatalog(100)), QueueEvaluation); e.Withheld != ForecastNotPriced {
		t.Errorf("no rate bounds: withheld %q, want %q", e.Withheld, ForecastNotPriced)
	}
	if e := vq(BuildLiveView(nil, benchVolume(100), gateCosts(VerdictProven), planDep(), nil, nil), QueueEvaluation); e.Withheld != ForecastNotPriced {
		t.Errorf("no catalog: withheld %q, want %q", e.Withheld, ForecastNotPriced)
	}
}

// A system built to no standard has slots and rules the range does not price
// (#4227), so while one exists the forecast is withheld as not priced; with
// none it shows.
func TestASystemBuiltToNoStandardWithholdsAsNotPriced(t *testing.T) {
	t.Parallel()
	cat := gateCatalog(100)
	cat.SystemsWithoutStandard = 1
	e := vq(BuildLiveView(nil, benchVolume(100), gateCosts(VerdictProven), planDep(), nil, cat), QueueEvaluation)
	if e.Withheld != ForecastNotPriced || e.HasRange || e.FullAtSystems != 0 || e.Bottleneck {
		t.Errorf("one system with no standard: evaluation row = %+v, want withheld as not priced", e)
	}
	cat.SystemsWithoutStandard = 0
	if e := vq(BuildLiveView(nil, benchVolume(100), gateCosts(VerdictProven), planDep(), nil, cat), QueueEvaluation); e.Withheld != "" || !e.HasRange {
		t.Errorf("no system with no standard: evaluation row = %+v, want the range shown", e)
	}
}
