package capacity

import "testing"

// The gate (#3621): the evaluation queue's forecast is shown only when the
// phase model passed its held-out check and the install's catalog could be
// priced as a range. Shown, the row reads the range, not the old single
// figure from the bench's evaluations per system.

// gateCosts is the unit costs with a phase model whose verdict is verdict,
// with rate bounds to price at, read by a binary built from the evaluator the
// model measured.
func gateCosts(verdict string) SizingCosts {
	c := unitCosts()
	m := priceModel()
	m.HeldOut.Verdict = verdict
	m.RateBounds = rangeBounds()
	c.PhaseModel = &m
	c.BuildEvaluatorHash = priceModelHash
	return c
}

func gateCatalog(systems int) *EvaluationCatalog {
	return &EvaluationCatalog{Snapshot: rangeSnapshot(), SystemsByStandard: map[string]int{"room": systems}}
}

func TestTheGateReadsTheVerdictAndThePrice(t *testing.T) {
	t.Parallel()
	proven, unproven, blank, unbounded := priceModel(), priceModel(), priceModel(), priceModel()
	unproven.HeldOut.Verdict, blank.HeldOut.Verdict = VerdictUnproven, ""
	for _, m := range []*PhaseModel{&proven, &unproven, &blank} {
		m.RateBounds = rangeBounds()
	}
	twoEvaluators, noBuilds := proven, proven
	twoEvaluators.Source.Builds = []BenchBuild{{EvaluatorHash: priceModelHash}, {EvaluatorHash: "another"}}
	noBuilds.Source.Builds = nil
	const other = "other-evaluator"
	for _, c := range []struct {
		name   string
		m      *PhaseModel
		priced bool
		build  string
		want   string
	}{
		{"proven and priced", &proven, true, priceModelHash, ""},
		{"unproven", &unproven, true, priceModelHash, ForecastNotProven},
		{"no verdict", &blank, true, priceModelHash, ForecastNotProven},
		{"no phase model", nil, false, priceModelHash, ForecastNotPriced},
		{"proven but not priced", &proven, false, priceModelHash, ForecastNotPriced},
		// The binary was built from other evaluation code than the model
		// measured (#3620): stale, checked before the verdict, after a
		// model with nothing to price at.
		{"stale", &proven, true, other, ForecastStale},
		{"stale and unproven", &unproven, true, other, ForecastStale},
		{"stale and not priced", &proven, false, other, ForecastStale},
		{"stale with no rate bounds", &unbounded, false, other, ForecastNotPriced},
		// A binary with no stamp (a plain go build, go test or go run) does
		// not know its evaluation code: unknown is not current.
		{"unstamped", &proven, true, "", ForecastStale},
		{"unstamped and unproven", &unproven, true, "", ForecastStale},
		// A model whose runs name no evaluator, or more than one, was not
		// measured on any one build.
		{"runs of two evaluators", &twoEvaluators, true, priceModelHash, ForecastStale},
		{"runs with no build", &noBuilds, true, priceModelHash, ForecastStale},
	} {
		if got := EvaluationGate(c.m, c.priced, c.build); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// The model's measured evaluator is the one hash its runs name; it is current
// only for a binary stamped with that same hash.
func TestTheModelIsCurrentOnlyForTheBuildItMeasured(t *testing.T) {
	t.Parallel()
	m := priceModel()
	if got := MeasuredEvaluatorHash(&m); got != priceModelHash {
		t.Errorf("measured hash %q, want %q", got, priceModelHash)
	}
	if MeasuredEvaluatorHash(nil) != "" {
		t.Error("no model has a measured hash")
	}
	for _, c := range []struct {
		build string
		want  bool
	}{{priceModelHash, true}, {"other", false}, {"", false}} {
		if got := MeasuredOnBuild(&m, c.build); got != c.want {
			t.Errorf("build %q: current %v, want %v", c.build, got, c.want)
		}
	}
	empty := priceModel()
	empty.Source.Builds = []BenchBuild{{Commit: "c0ffee"}}
	if MeasuredOnBuild(&empty, "") {
		t.Error("a model with no measured hash is current for an unstamped binary")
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

// A model measured on other evaluation code than the binary was built from
// withholds the range as stale, whatever its verdict (#3620): its costs are of
// code that has changed. A binary with no stamp withholds it too.
func TestAStaleModelWithholdsTheRange(t *testing.T) {
	t.Parallel()
	for _, build := range []string{"other-evaluator", ""} {
		costs := gateCosts(VerdictProven)
		costs.BuildEvaluatorHash = build
		v := BuildLiveView(nil, benchVolume(100), costs, planDep(), nil, gateCatalog(100000))
		e := vq(v, QueueEvaluation)
		if e.Withheld != ForecastStale || e.FullAtSystems != 0 || e.LateAtSystems != 0 || e.Bottleneck || e.Action != ScaleNone {
			t.Errorf("build %q: evaluation row = %+v, want withheld as stale", build, e)
		}
		if v.Bottleneck == QueueEvaluation {
			t.Errorf("build %q: a withheld forecast is the bottleneck", build)
		}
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
