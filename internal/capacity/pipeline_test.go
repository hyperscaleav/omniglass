package capacity

import (
	"math"
	"slices"
	"testing"
)

// The trace of the pipeline on the bench's host (#3391) measured a cost per
// system of 0.133 ms a second, and 114 ms a second of fixed cost, 75 ms of it
// (the event pass, the system pass and the sweep) paid by every worker. At a
// target of 50 percent one worker holds about 2,900 systems and two about
// 6,000.
func TestPipelineSystemsReproducesTheTrace(t *testing.T) {
	t.Parallel()
	const c, notSplit, split, u = 0.133, 75.0, 39.0, 0.5
	for _, tc := range []struct {
		workers int
		want    float64
	}{{1, 2902}, {2, 6098}} {
		got := PipelineSystems(c, notSplit, split, tc.workers, u)
		if math.Abs(got-tc.want) > 1 {
			t.Errorf("%d workers: %.1f systems, want about %.0f", tc.workers, got, tc.want)
		}
		// At that fleet each worker is busy the target share of a second.
		if ut := PipelineUtilization(got, c, notSplit, split, tc.workers); math.Abs(ut-u) > 1e-9 {
			t.Errorf("%d workers: %.4f busy at %.0f systems, want %.2f", tc.workers, ut, got, u)
		}
	}
	// The architect's form, (W x 1000 ms x u - F) / c, with F the fixed
	// cost every worker pays counted once per worker.
	for _, w := range []int{1, 2, 3} {
		f := float64(w)*notSplit + split
		if got, want := PipelineSystems(c, notSplit, split, w, u), (float64(w)*1000*u-f)/c; math.Abs(got-want) > 1e-9 {
			t.Errorf("%d workers: %.3f, the formula says %.3f", w, got, want)
		}
	}
	if PipelineSystems(0, notSplit, split, 1, u) != 0 || PipelineSystems(c, notSplit, split, 0, u) != 0 {
		t.Error("no cost per system or no worker says nothing")
	}
	if PipelineSystems(c, 600, split, 1, u) != 0 {
		t.Error("fixed cost past the target holds no system")
	}
}

// traceCosts is the trace's costs as a cost table: the event pass 50 ms a
// pass, the system pass 10, the sweep 75 a pass every 5 s (15 a second), the
// calc drain 39, and evaluations and transitions that come to the trace's
// cost per system at the rates of traceRates.
func traceCosts() PipelineCosts {
	return PipelineCosts{
		Phases: []PhaseCost{
			{Phase: PhaseEventPass, PassesPerSecond: 1, FixedMsPerPass: 50, Measured: true},
			{Phase: PhaseCalcDrain, PassesPerSecond: 1, FixedMsPerPass: 39, Measured: true},
			{Phase: PhaseSystemPass, PassesPerSecond: 1, FixedMsPerPass: 10, Measured: true},
			{Phase: PhaseSweep, PassesPerSecond: 0.2, FixedMsPerPass: 75, Measured: true},
		},
		Kinds: []KindCost{
			{Kind: KindComponentEvent, EvaluationMs: 1, TransitionMs: 3, Measured: true},
			{Kind: KindSystemEvent, EvaluationMs: 1, TransitionMs: 2, Measured: true},
			{Kind: KindComponentCalc, EvaluationMs: 4, Measured: true},
			{Kind: KindSystemCalc, EvaluationMs: 2, Measured: true},
		},
		TransitionShare: KindRates{ComponentEvent: 0.5, SystemEvent: 0.5},
	}
}

// traceRates are evaluations a second per system by kind that come, at
// traceCosts, to 0.132 ms a second per system, the trace's 0.133 within its
// rounding: 0.002 x (1 + 0.5 x 3) + 0.004 x (1 + 0.5 x 2) + 0.01 x 4 +
// 0.0395 x 2.
func traceRates() EvaluationRates {
	k := KindRates{ComponentEvent: 0.002, SystemEvent: 0.004, ComponentCalc: 0.01, SystemCalc: 0.0395}
	return EvaluationRates{PerSystem: k.Total(), CalcPerSystem: k.ComponentCalc + k.SystemCalc, ByKind: k, From: EvaluationsBench}
}

func TestBuildPipelineFormulaSumsThePhases(t *testing.T) {
	t.Parallel()
	f := BuildPipelineFormula(traceCosts(), traceRates(), 1000, 1, 0.5, true, 1)
	if !f.Complete || len(f.Missing) > 0 {
		t.Fatalf("formula not complete: missing %v", f.Missing)
	}
	// c: 0.002*(1+0.5*3) + 0.004*(1+0.5*2) + 0.01*4 + 0.0395*2
	if want := 0.002*2.5 + 0.004*2 + 0.04 + 0.079; math.Abs(f.CostPerSystemMs-want) > 1e-9 || math.Abs(f.CostPerSystemMs-0.132) > 1e-9 {
		t.Errorf("cost per system %.4f ms, want %.4f", f.CostPerSystemMs, want)
	}
	// The sweep runs on its own loop beside the worker (#3454): its 15 ms a
	// second is not the worker's, so F is the event pass's 50, the system
	// pass's 10 and the calc drain's 39.
	if f.FixedNotSplitMs != 60 || f.FixedSplitMs != 39 || f.FixedMs != 99 {
		t.Errorf("fixed: %.1f not split, %.1f split, F %.1f; want 60, 39, 99", f.FixedNotSplitMs, f.FixedSplitMs, f.FixedMs)
	}
	if !slices.Equal(f.NotSplit, []string{PhaseEventPass, PhaseSystemPass}) {
		t.Errorf("not split: %v", f.NotSplit)
	}
	for _, ph := range f.Phases {
		if ph.Phase == PhaseSweep {
			t.Errorf("the sweep is a term of the worker's formula: %+v", ph)
		}
	}
	if f.TransitionsFrom != TransitionsBenchShare {
		t.Errorf("transitions from %q, want the bench's share", f.TransitionsFrom)
	}
	if want := int(PipelineSystems(f.CostPerSystemMs, 60, 39, 1, 0.5)); f.Systems != want {
		t.Errorf("systems %d, want %d", f.Systems, want)
	}
	if want := PipelineUtilization(1000, f.CostPerSystemMs, 60, 39, 1); math.Abs(f.Utilization-want) > 1e-12 {
		t.Errorf("utilization %.4f, want %.4f", f.Utilization, want)
	}
	// Two workers: the fixed cost of the phases that do not split is paid
	// by each, so F counts it twice.
	two := BuildPipelineFormula(traceCosts(), traceRates(), 1000, 2, 0.5, true, 1)
	if two.FixedMs != 2*60+39 || two.Systems <= 2*f.Systems || two.Systems >= 3*f.Systems {
		t.Errorf("two workers: F %.1f, %d systems (one worker %d)", two.FixedMs, two.Systems, f.Systems)
	}
	// A host twice as slow takes twice as long on every part.
	slow := BuildPipelineFormula(traceCosts(), traceRates(), 1000, 1, 0.5, true, 2)
	if math.Abs(slow.CostPerSystemMs-2*f.CostPerSystemMs) > 1e-12 || slow.FixedMs != 2*f.FixedMs {
		t.Errorf("slow host: c %.4f, F %.1f", slow.CostPerSystemMs, slow.FixedMs)
	}
}

func TestBuildPipelineFormulaReadsTheLoadsOwnTransitions(t *testing.T) {
	t.Parallel()
	r := traceRates()
	r.TransitionsByKind, r.TransitionsFrom = KindRates{ComponentEvent: 0.002, SystemEvent: 0}, TransitionsBench
	f := BuildPipelineFormula(traceCosts(), r, 1000, 1, 0.5, true, 1)
	if want := 0.002*(1+3) + 0.004*1 + 0.04 + 0.079; math.Abs(f.CostPerSystemMs-want) > 1e-12 || f.TransitionsFrom != TransitionsBench {
		t.Errorf("c %.4f from %q, want %.4f from the bench", f.CostPerSystemMs, f.TransitionsFrom, want)
	}
}

func TestBuildPipelineFormulaPricesThePlatformsOwnRules(t *testing.T) {
	t.Parallel()
	r := traceRates()
	r.PlatformPerSecond = 2
	f := BuildPipelineFormula(traceCosts(), r, 1000, 1, 0.5, true, 1)
	// Two evaluations a second at the mix's mean cost of one, whatever the
	// fleet: fixed, and divided between the workers.
	if want := 39 + 2*f.CostPerSystemMs/r.PerSystem; math.Abs(f.FixedSplitMs-want) > 1e-9 {
		t.Errorf("fixed split %.3f, want %.3f", f.FixedSplitMs, want)
	}
}

func TestBuildPipelineFormulaNamesWhatIsMissing(t *testing.T) {
	t.Parallel()
	pc := traceCosts()
	pc.Phases[0].Measured = false
	pc.Kinds[1].Measured = false
	pc.TransitionShare = KindRates{}
	r := traceRates()
	f := BuildPipelineFormula(pc, r, 1000, 1, 0.5, true, 1)
	want := []string{"pipeline:event_pass:fixed_ms_per_pass", "pipeline:system_event:evaluation_ms", "pipeline:transitions"}
	if f.Complete || !slices.Equal(f.Missing, want) {
		t.Errorf("complete %v, missing %v; want %v", f.Complete, f.Missing, want)
	}
	if f.Systems != 0 {
		t.Errorf("an incomplete formula says %d systems", f.Systems)
	}
	// Rates with no split by kind cannot be priced by kind.
	r.ByKind = KindRates{}
	if g := BuildPipelineFormula(traceCosts(), r, 1000, 1, 0.5, true, 1); g.Complete || !slices.Contains(g.Missing, "pipeline:evaluations_by_kind") {
		t.Errorf("missing %v, want the evaluations by kind", g.Missing)
	}
	// No worker count: nothing to divide by.
	if g := BuildPipelineFormula(traceCosts(), traceRates(), 1000, 0, 0.5, true, 1); g.Complete || !slices.Contains(g.Missing, "pipeline:workers") {
		t.Errorf("missing %v, want the workers", g.Missing)
	}
	// A kind the fleet never runs needs no cost.
	pc = traceCosts()
	pc.Kinds[3].Measured = false
	r = traceRates()
	r.PerSystem -= r.ByKind.SystemCalc
	r.ByKind.SystemCalc = 0
	if g := BuildPipelineFormula(pc, r, 1000, 1, 0.5, true, 1); !g.Complete {
		t.Errorf("missing %v for a kind the fleet does not run", g.Missing)
	}
}

func TestModelPricesThePipelineByTheFormulaOnceComplete(t *testing.T) {
	t.Parallel()
	costs := fullCosts()
	costs.Pipeline = traceCosts()
	costs.Rates = traceRates()
	costs.Queues = map[Queue]QueueCapacity{QueueEvaluation: {Target: 0.5, TargetMeasured: true}}
	dep := deployment()
	v := Volume{SystemsByType: map[string]int{"a": 1000}}
	for _, w := range []int{1, 2} {
		dep.EvaluatorConcurrency = w
		f := Model(v, costs, dep, nil)
		if !f.Pipeline.Complete {
			t.Fatalf("missing %v", f.Pipeline.Missing)
		}
		e := q(f, QueueEvaluation)
		if want := f.Pipeline.Utilization; math.Abs(e.Forecast-want) > 1e-9 {
			t.Errorf("%d workers: the pipeline's forecast %.4f, the formula's %.4f", w, e.Forecast, want)
		}
		if d := e.LateAtSystems - f.Pipeline.Systems; d < -1 || d > 1 {
			t.Errorf("%d workers: late at %d systems, the formula says %d", w, e.LateAtSystems, f.Pipeline.Systems)
		}
		if f.SystemsPerServer > f.Pipeline.Systems+1 {
			t.Errorf("%d workers: one server holds %d, more than the pipeline's %d", w, f.SystemsPerServer, f.Pipeline.Systems)
		}
	}
}

// The evaluation queue's cost of one evaluation is its kinds' weighted by
// the mix the fleet runs, not their plain mean (#3391).
func TestEvaluationCostIsWeightedByTheMix(t *testing.T) {
	t.Parallel()
	costs := fullCosts()
	costs.Operations = []OperationCost{op("ingest", 0.2), op("evaluation:component_event", 10), op("evaluation:system_calc", 2), op("calc_tick", 10), op("poll", 5)}
	v := Volume{SystemsByType: map[string]int{"a": 100}}
	dep := deployment()
	at := func(k KindRates) float64 {
		v.Rates = EvaluationRates{PerSystem: k.Total(), ByKind: k, From: EvaluationsMeasured}
		return q(Model(v, costs, dep, nil), QueueEvaluation).MaxPerSecond
	}
	// Every evaluation a system calc: 2 ms each, 8 workers.
	if got := at(KindRates{SystemCalc: 0.01}); math.Abs(got-8/0.002) > 1e-6 {
		t.Errorf("all system calc: 100%% at %.1f a second, want %.1f", got, 8/0.002)
	}
	// Three system calcs to one component event: (3 x 2 + 10) / 4 = 4 ms.
	if got := at(KindRates{SystemCalc: 0.03, ComponentEvent: 0.01}); math.Abs(got-8/0.004) > 1e-6 {
		t.Errorf("a mix: 100%% at %.1f a second, want %.1f", got, 8/0.004)
	}
	// No split by kind: the plain mean, 6 ms.
	v.Rates = EvaluationRates{PerSystem: 0.01, From: EvaluationsMeasured}
	if got := q(Model(v, costs, dep, nil), QueueEvaluation).MaxPerSecond; math.Abs(got-8/0.006) > 1e-6 {
		t.Errorf("no mix: 100%% at %.1f a second, want %.1f", got, 8/0.006)
	}
}
