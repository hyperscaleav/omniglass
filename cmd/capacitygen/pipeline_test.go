package main

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/capacity"
)

// The trace's costs (#3391), as a bench would report them per step: the
// event pass 50 ms a pass, 1 ms an evaluation and 3 more a transition; the
// calc drain 39 ms a pass, 4 ms a component calc and 2 a system calc; the
// system pass 10 ms a pass, 1 ms an evaluation and 2 more a transition; the
// sweep 75 ms a pass and 0.01 ms a pass per system.
func tracePhase(phase string, systems, seconds, changes float64) map[string]any {
	passes := seconds
	ev := map[string]any{}
	tr := map[string]any{}
	wall := 0.0
	switch phase {
	case capacity.PhaseEventPass:
		e, x := 0.002*systems*seconds*changes, 0.001*systems*seconds*changes*changes
		ev[capacity.KindComponentEvent], tr[capacity.KindComponentEvent] = e, x
		wall = 50*passes + 1*e + 3*x
	case capacity.PhaseCalcDrain:
		a, b := 0.01*systems*seconds, 0.04*systems*seconds*changes
		ev[capacity.KindComponentCalc], ev[capacity.KindSystemCalc] = a, b
		wall = 39*passes + 4*a + 2*b
	case capacity.PhaseSystemPass:
		e, x := 0.004*systems*seconds*changes, 0.002*systems*seconds*changes*changes
		ev[capacity.KindSystemEvent], tr[capacity.KindSystemEvent] = e, x
		wall = 10*passes + 1*e + 2*x
	case capacity.PhaseSweep:
		passes = seconds / 5
		wall = 75*passes + 0.01*passes*systems
	}
	return map[string]any{"phase": phase, "passes": passes, "wall_ms": wall, "evaluations": ev, "transitions": tr}
}

// withPipelineSteps is the fixture with a one-replica production capacity
// run over three fleets and a change_every dial, each step reporting its
// pipeline's phases.
func withPipelineSteps(t *testing.T, fleets []float64, dial []float64) Inputs {
	t.Helper()
	in := fixture(t)
	var eb map[string]any
	if err := json.Unmarshal(in.EvalBench.Data, &eb); err != nil {
		t.Fatal(err)
	}
	step := func(systems, changes float64) map[string]any {
		var phases []any
		for _, p := range []string{capacity.PhaseEventPass, capacity.PhaseCalcDrain, capacity.PhaseSystemPass, capacity.PhaseSweep} {
			phases = append(phases, tracePhase(p, systems, 300, changes))
		}
		return map[string]any{"systems": systems, "held": true, "evaluations_per_s": 1, "wall_seconds": 300, "pipeline_phases": phases}
	}
	var curve, dialSteps []any
	for _, n := range fleets {
		curve = append(curve, step(n, 1))
	}
	for _, c := range dial {
		dialSteps = append(dialSteps, step(3000, c))
	}
	run := map[string]any{"date": "2026-12-10", "measurement": true,
		"settings": map[string]any{"calc_tick_every_s": 1, "sweep_every_s": 5},
		"capacity": []any{
			map[string]any{"candidate": "production", "replicas": 1, "steps": curve},
			map[string]any{"candidate": "production", "replicas": 1, "dial": "change_every", "steps": dialSteps},
		}}
	eb["sections"] = append(eb["sections"].([]any), map[string]any{"id": "pipeline", "measurement": true, "runs": []any{run}})
	in.EvalBench.Data, _ = json.Marshal(eb)
	return in
}

func pipelineOf(t *testing.T, in Inputs) *capacity.PipelineRow {
	t.Helper()
	p := class(t, build(t, in), 8, 16).Pipeline
	if p == nil {
		t.Fatal("no pipeline row")
	}
	return p
}

func near(a, b float64) bool { return math.Abs(a-b) <= 1e-6*math.Max(1, math.Abs(b)) }

func TestPipelineRowFitsTheStepsPhaseByPhase(t *testing.T) {
	p := pipelineOf(t, withPipelineSteps(t, []float64{3000, 6000, 12000}, []float64{0.5, 2, 4}))
	want := map[string][2]float64{ // fixed a pass, a pass per system
		capacity.PhaseEventPass: {50, 0}, capacity.PhaseCalcDrain: {39, 0}, capacity.PhaseSystemPass: {10, 0}, capacity.PhaseSweep: {75, 0.01},
	}
	passes := map[string]float64{capacity.PhaseEventPass: 1, capacity.PhaseCalcDrain: 1, capacity.PhaseSystemPass: 1, capacity.PhaseSweep: 0.2}
	for _, ph := range p.Phases {
		w := want[ph.Phase]
		if ph.FixedMsPerPass.State != capacity.Calibrated || !near(ph.FixedMsPerPass.Value, w[0]) {
			t.Errorf("%s fixed %+v, want %v", ph.Phase, ph.FixedMsPerPass, w[0])
		}
		if ph.PassesPerSecond.State != capacity.Calibrated || !near(ph.PassesPerSecond.Value, passes[ph.Phase]) {
			t.Errorf("%s passes %+v, want %v", ph.Phase, ph.PassesPerSecond, passes[ph.Phase])
		}
		if ph.Phase == capacity.PhaseSweep {
			if ph.PerSystemMsPerPass.State != capacity.Calibrated || !near(ph.PerSystemMsPerPass.Value, w[1]) {
				t.Errorf("sweep per system %+v, want %v", ph.PerSystemMsPerPass, w[1])
			}
		} else if ph.PerSystemMsPerPass.State != capacity.NotApplicable {
			t.Errorf("%s per system %+v, want not applicable", ph.Phase, ph.PerSystemMsPerPass)
		}
	}
	kinds := map[string][2]float64{
		capacity.KindComponentEvent: {1, 3}, capacity.KindSystemEvent: {1, 2}, capacity.KindComponentCalc: {4, 0}, capacity.KindSystemCalc: {2, 0},
	}
	for _, k := range p.Kinds {
		w := kinds[k.Kind]
		if k.EvaluationMs.State != capacity.Calibrated || !near(k.EvaluationMs.Value, w[0]) {
			t.Errorf("%s evaluation %+v, want %v", k.Kind, k.EvaluationMs, w[0])
		}
		calc := k.Kind == capacity.KindComponentCalc || k.Kind == capacity.KindSystemCalc
		if calc && k.TransitionMs.State != capacity.NotApplicable {
			t.Errorf("%s transition %+v, want not applicable", k.Kind, k.TransitionMs)
		}
		if !calc && (k.TransitionMs.State != capacity.Calibrated || !near(k.TransitionMs.Value, w[1])) {
			t.Errorf("%s transition %+v, want %v", k.Kind, k.TransitionMs, w[1])
		}
	}
	// The model reads the row as measured.
	pc := p.PipelineCosts()
	for _, ph := range pc.Phases {
		if !ph.Measured {
			t.Errorf("%s not measured", ph.Phase)
		}
	}
}

// Steps that hold transitions in one share of the evaluations (and the
// kinds in one mix) cannot tell a transition's time from an evaluation's:
// the fleet curve alone is not enough, and the figures are missing, saying
// why.
func TestPipelineRowNeedsTheDialToSplitTransitions(t *testing.T) {
	p := pipelineOf(t, withPipelineSteps(t, []float64{3000, 6000, 12000, 18000}, nil))
	for _, k := range p.Kinds {
		if k.Kind != capacity.KindComponentEvent {
			continue
		}
		if k.EvaluationMs.State != capacity.Missing || !strings.Contains(k.EvaluationMs.Note, "change_every") {
			t.Errorf("component event evaluation %+v, want missing naming the dial", k.EvaluationMs)
		}
	}
	for _, ph := range p.Phases {
		if ph.Phase == capacity.PhaseSweep && (ph.FixedMsPerPass.State != capacity.Calibrated || !near(ph.FixedMsPerPass.Value, 75)) {
			t.Errorf("the sweep, whose time is its systems', fits on the fleet curve: %+v", ph.FixedMsPerPass)
		}
	}
}

// With no step reporting its phases, every figure is missing and names the
// bench output that fills it.
func TestPipelineRowNamesTheBenchOutputItNeeds(t *testing.T) {
	p := pipelineOf(t, fixture(t))
	for _, ph := range p.Phases {
		if ph.FixedMsPerPass.State != capacity.Missing || !strings.Contains(ph.FixedMsPerPass.Note, "pipeline_phases") {
			t.Errorf("%s fixed %+v, want missing naming pipeline_phases", ph.Phase, ph.FixedMsPerPass)
		}
	}
	for _, k := range p.Kinds {
		if k.EvaluationMs.State != capacity.Missing || !strings.Contains(k.EvaluationMs.Note, "pipeline_phases") {
			t.Errorf("%s evaluation %+v, want missing naming pipeline_phases", k.Kind, k.EvaluationMs)
		}
	}
	if len(p.Phases) != 4 || len(p.Kinds) != 4 {
		t.Errorf("%d phases and %d kinds, want 4 and 4", len(p.Phases), len(p.Kinds))
	}
}

// The transition share is the cost run's outcomes of an event kind (each a
// fire or a clear the bench timed) over its evaluations; the rates by kind
// are the evaluation rate split as the cost run's evaluations were.
func TestKindRatesAndTransitionShare(t *testing.T) {
	in := editCandidates(t, func(c map[string]any) {
		if c["name"] == "production" {
			c["outcome_latency"] = []any{
				map[string]any{"kind": "component_event", "latency": map[string]any{"n": 40}},
				map[string]any{"kind": "system_calc", "latency": map[string]any{"n": 200}},
			}
		}
	})
	c := class(t, build(t, in), 8, 16)
	got := map[string]capacity.Figure{}
	for _, r := range c.Rates {
		got[r.Kind] = r.PerSystemPerSecond
	}
	// 100 component event and 200 system calc evaluations; 0.03 a system.
	if f := got[capacity.RateEvaluationKind(capacity.KindComponentEvent)]; f.State != capacity.Calibrated || !near(f.Value, 0.01) {
		t.Errorf("component event rate %+v, want 0.01", f)
	}
	if f := got[capacity.RateEvaluationKind(capacity.KindSystemCalc)]; f.State != capacity.Calibrated || !near(f.Value, 0.02) {
		t.Errorf("system calc rate %+v, want 0.02", f)
	}
	if f := got[capacity.RateTransitionKind(capacity.KindComponentEvent)]; f.State != capacity.Calibrated || !near(f.Value, 0.01*0.4) {
		t.Errorf("component event transitions %+v, want 0.004", f)
	}
	if f := got[capacity.RateTransitionKind(capacity.KindSystemEvent)]; f.State != capacity.Missing {
		t.Errorf("system event transitions %+v, want missing: the run evaluated none", f)
	}
	for _, k := range c.Pipeline.Kinds {
		if k.Kind == capacity.KindComponentEvent && (k.TransitionShare.State != capacity.Calibrated || !near(k.TransitionShare.Value, 0.4)) {
			t.Errorf("component event share %+v, want 0.4", k.TransitionShare)
		}
		if k.Kind == capacity.KindSystemCalc && k.TransitionShare.State != capacity.NotApplicable {
			t.Errorf("a calc kind's share %+v, want not applicable", k.TransitionShare)
		}
	}
	// The model reads the rates as one split of the evaluation rate.
	costs := capacity.SizingFromFile(build(t, in))
	if !near(costs.Rates.ByKind.Total(), costs.Rates.PerSystem) || costs.Rates.TransitionsFrom != capacity.TransitionsBench {
		t.Errorf("rates %+v", costs.Rates)
	}
}

// A step that could not keep up measures its overrun, not its work: the
// worker's passes run long while the backlog grows. The fit reads only the
// steps that kept up, so such a step moves no figure (#3454).
func TestPipelineRowFitsOnlyStepsThatKeptUp(t *testing.T) {
	in := withPipelineSteps(t, []float64{3000, 6000, 12000}, []float64{0.5, 2, 4})
	var eb map[string]any
	if err := json.Unmarshal(in.EvalBench.Data, &eb); err != nil {
		t.Fatal(err)
	}
	secs := eb["sections"].([]any)
	run := secs[len(secs)-1].(map[string]any)["runs"].([]any)[0].(map[string]any)
	curve := run["capacity"].([]any)[0].(map[string]any)
	var phases []any
	for _, p := range []string{capacity.PhaseEventPass, capacity.PhaseCalcDrain, capacity.PhaseSystemPass, capacity.PhaseSweep} {
		ph := tracePhase(p, 24000, 300, 1)
		ph["wall_ms"] = ph["wall_ms"].(float64) * 3
		phases = append(phases, ph)
	}
	curve["steps"] = append(curve["steps"].([]any), map[string]any{"systems": 24000, "held": false, "kept_up": false,
		"evaluations_per_s": 1, "wall_seconds": 300, "pipeline_phases": phases})
	in.EvalBench.Data, _ = json.Marshal(eb)
	p := pipelineOf(t, in)
	for _, ph := range p.Phases {
		if ph.Phase == capacity.PhaseEventPass && (ph.FixedMsPerPass.State != capacity.Calibrated || !near(ph.FixedMsPerPass.Value, 50)) {
			t.Errorf("event pass fixed %+v, want 50 from the steps that kept up", ph.FixedMsPerPass)
		}
	}
	for _, k := range p.Kinds {
		if k.Kind == capacity.KindSystemEvent && (!near(k.EvaluationMs.Value, 1) || !near(k.TransitionMs.Value, 2)) {
			t.Errorf("system event %+v %+v, want 1 and 2 from the steps that kept up", k.EvaluationMs, k.TransitionMs)
		}
	}
}

// A time cannot be below zero. Where the least-squares answer puts a figure
// there (the steps' noise is larger than that part of the work), the fit
// holds it at zero and fits the rest again without it, saying so.
func TestFitPhaseHoldsAFigureAtZeroRatherThanBelow(t *testing.T) {
	var pts []phasePoint
	for i, e := range []float64{1000, 2000, 4000, 8000} {
		x := e * (0.1 + 0.02*float64(i))
		pts = append(pts, phasePoint{systems: e, benchPhase: benchPhase{Phase: capacity.PhaseEventPass, Passes: 300,
			WallMs:      50*300 - 0.2*e + 10*x,
			Evaluations: map[string]float64{capacity.KindComponentEvent: e},
			Transitions: map[string]float64{capacity.KindComponentEvent: x}}})
	}
	fit := fitPhase(pts, []string{capacity.KindComponentEvent}, false)
	if !fit.ok {
		t.Fatalf("fit not ok: %s", fit.why)
	}
	if e, ok := fit.eval[capacity.KindComponentEvent]; !ok || e != 0 {
		t.Errorf("evaluation %v (%v), want held at 0", e, ok)
	}
	if !fit.zero["eval:"+capacity.KindComponentEvent] {
		t.Errorf("the evaluation is not marked as held at zero")
	}
	if x := fit.trans[capacity.KindComponentEvent]; x <= 0 {
		t.Errorf("transition %v, want above zero", x)
	}
}

// Two figures that move almost together cannot be told apart: the fit
// refuses rather than report large figures that cancel out.
func TestLeastSquaresRefusesFiguresThatMoveTogether(t *testing.T) {
	t.Parallel()
	x := [][]float64{{1, 1.001}, {2, 2.0005}, {3, 3.003}, {4, 4.001}}
	y := []float64{2, 4.1, 5.9, 8}
	if b, ok := leastSquares(x, y); ok {
		t.Errorf("fit %v from two columns that move together", b)
	}
	if _, ok := leastSquares([][]float64{{1, 0}, {2, 1}, {3, 0}, {4, 2}}, []float64{1, 3, 3, 6}); !ok {
		t.Error("refused two columns that do not move together")
	}
}
