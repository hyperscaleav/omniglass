package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/capacity"
)

// The trace's CPU costs (#3454), in millicores for each item a second: 0.05
// a sample, 0.1 for a system event evaluation, 0.3 for a system calc
// evaluation, 4 more for a component event transition and 2 more for a
// system event one. A component event evaluation that changes nothing is
// free.
const (
	cpuSample = 0.05
	cpuSE     = 0.1
	cpuSC     = 0.3
	cpuTCE    = 4.0
	cpuTSE    = 2.0
)

// cpuStep is one capacity step of the trace: rates a second, over 600 s,
// the CPU they cost, and the phases that carry the counts.
func cpuStep(i int, kept bool) map[string]any {
	const wall = 600.0
	f := float64(i + 1)
	samples := 1000 * f
	ce := 300 * f * float64(1+i%3)
	tce := 20 * f * float64(1+(i*2)%5)
	se := 2000 * f * float64(1+(i+1)%4)
	tse := 3 * f * float64(1+(i*3)%7)
	sc := 400 * f * float64(1+i%2)
	mc := cpuSample*samples + cpuSE*se + cpuSC*sc + cpuTCE*tce + cpuTSE*tse
	scale := func(v float64) float64 { return v * wall }
	return map[string]any{"systems": 500 * f, "held": kept, "kept_up": kept, "wall_seconds": wall,
		"samples_per_s": samples, "evaluator_millicores": mc, "evaluations_per_s": 1,
		"pipeline_phases": []any{
			map[string]any{"phase": capacity.PhaseEventPass, "passes": wall, "wall_ms": 1,
				"evaluations": map[string]any{capacity.KindComponentEvent: scale(ce)},
				"transitions": map[string]any{capacity.KindComponentEvent: scale(tce)}},
			map[string]any{"phase": capacity.PhaseCalcDrain, "passes": wall, "wall_ms": 1,
				"evaluations": map[string]any{capacity.KindSystemCalc: scale(sc)},
				"transitions": map[string]any{capacity.KindSystemCalc: scale(sc)}},
			map[string]any{"phase": capacity.PhaseSystemPass, "passes": wall, "wall_ms": 1,
				"evaluations": map[string]any{capacity.KindSystemEvent: scale(se)},
				"transitions": map[string]any{capacity.KindSystemEvent: scale(tse)}},
		}}
}

func withCPUSteps(t *testing.T, n int, extra ...map[string]any) Inputs {
	t.Helper()
	in := fixture(t)
	var eb map[string]any
	if err := json.Unmarshal(in.EvalBench.Data, &eb); err != nil {
		t.Fatal(err)
	}
	var steps []any
	for i := range n {
		steps = append(steps, cpuStep(i, true))
	}
	for _, e := range extra {
		steps = append(steps, e)
	}
	run := map[string]any{"date": "2026-12-11", "measurement": true,
		"settings": map[string]any{"calc_tick_every_s": 1, "sweep_every_s": 5},
		"capacity": []any{map[string]any{"candidate": "production", "replicas": 1, "steps": steps}}}
	eb["sections"] = append(eb["sections"].([]any), map[string]any{"id": "cpu", "measurement": true, "runs": []any{run}})
	in.EvalBench.Data, _ = json.Marshal(eb)
	return in
}

func cpuOf(t *testing.T, in Inputs) *capacity.EvaluatorCPURow {
	t.Helper()
	r := class(t, build(t, in), 8, 16).EvaluatorCPU
	if r == nil {
		t.Fatal("no evaluator_cpu row")
	}
	return r
}

func kindCPU(r *capacity.EvaluatorCPURow, kind string) capacity.EvaluatorCPUKindRow {
	for _, k := range r.Kinds {
		if k.Kind == kind {
			return k
		}
	}
	return capacity.EvaluatorCPUKindRow{}
}

// A trace with known costs is recovered exactly: the fit reads the CPU of
// each step against its samples, evaluations and transitions a second.
func TestEvaluatorCPURowRecoversTheTracesCosts(t *testing.T) {
	r := cpuOf(t, withCPUSteps(t, 12))
	if r.PerSampleMs.State != capacity.Calibrated || !near(r.PerSampleMs.Value, cpuSample) {
		t.Errorf("per sample %+v, want %v", r.PerSampleMs, cpuSample)
	}
	want := map[string][2]float64{
		capacity.KindComponentEvent: {0, cpuTCE}, capacity.KindSystemEvent: {cpuSE, cpuTSE},
		capacity.KindSystemCalc: {cpuSC, 0},
	}
	for k, w := range want {
		got := kindCPU(r, k)
		if got.EvaluationMs.State != capacity.Calibrated || !near(got.EvaluationMs.Value, w[0]) {
			t.Errorf("%s evaluation %+v, want %v", k, got.EvaluationMs, w[0])
		}
		if k == capacity.KindSystemCalc {
			if got.TransitionMs.State != capacity.NotApplicable {
				t.Errorf("%s transition %+v, want not applicable", k, got.TransitionMs)
			}
		} else if got.TransitionMs.State != capacity.Calibrated || !near(got.TransitionMs.Value, w[1]) {
			t.Errorf("%s transition %+v, want %v", k, got.TransitionMs, w[1])
		}
	}
	if len(r.Kinds) != 4 {
		t.Errorf("%d kinds, want 4", len(r.Kinds))
	}
}

// A step that could not keep up measures its overrun, not its work, and
// moves nothing.
func TestEvaluatorCPURowFitsOnlyStepsThatKeptUp(t *testing.T) {
	bad := cpuStep(20, false)
	bad["evaluator_millicores"] = 99999.0
	r := cpuOf(t, withCPUSteps(t, 12, bad))
	if !near(r.PerSampleMs.Value, cpuSample) || !near(kindCPU(r, capacity.KindSystemEvent).TransitionMs.Value, cpuTSE) {
		t.Errorf("a step that did not keep up moved the fit: %+v", r)
	}
}

// With no step reporting its phases, every figure is missing and names the
// bench output that fills it; with too few steps the fit says so.
func TestEvaluatorCPURowNamesWhatItNeeds(t *testing.T) {
	r := cpuOf(t, fixture(t))
	if r.PerSampleMs.State != capacity.Missing || !strings.Contains(r.PerSampleMs.Note, "evaluator_millicores") {
		t.Errorf("per sample %+v, want missing naming evaluator_millicores", r.PerSampleMs)
	}
	for _, k := range r.Kinds {
		if k.EvaluationMs.State != capacity.Missing || !strings.Contains(k.EvaluationMs.Note, "evaluator_millicores") {
			t.Errorf("%s evaluation %+v, want missing", k.Kind, k.EvaluationMs)
		}
	}
	few := cpuOf(t, withCPUSteps(t, 3))
	if few.PerSampleMs.State != capacity.Missing || !strings.Contains(few.PerSampleMs.Note, "steps") {
		t.Errorf("three steps: %+v, want missing naming the steps", few.PerSampleMs)
	}
}

// The model reads the generated row and prices the evaluator by it.
func TestEvaluatorCPURowIsReadByTheModel(t *testing.T) {
	c := capacity.SizingFromFile(build(t, withCPUSteps(t, 12)))
	if !c.EvaluatorCPU.Measured {
		t.Fatalf("the model does not read the row: %+v", c.EvaluatorCPU)
	}
}

// A CPU cannot be below zero. Where the least-squares answer puts a figure
// there (the steps' noise is larger than that part of the work), the fit
// holds it at zero and fits the rest again without it, saying so.
func TestFitCPUHoldsAFigureAtZeroRatherThanBelow(t *testing.T) {
	var pts []cpuPoint
	for i, e := range []float64{1000, 2000, 4000, 8000, 16000, 32000} {
		x := e * (0.1 + 0.02*float64(i))
		samples := 1000 * float64(1+(i*i)%5)
		pts = append(pts, cpuPoint{samples: samples, millicores: 0.05*samples - 0.2*e + 10*x,
			evaluations: map[string]float64{capacity.KindComponentEvent: e},
			transitions: map[string]float64{capacity.KindComponentEvent: x}})
	}
	fit := fitCPU(pts)
	if !fit.ok {
		t.Fatalf("fit not ok: %s", fit.why)
	}
	if v, ok := fit.at["eval:"+capacity.KindComponentEvent]; !ok || v != 0 || !fit.zero["eval:"+capacity.KindComponentEvent] {
		t.Errorf("evaluation %v (%v), want held at 0 and marked", v, ok)
	}
	if fit.at["trans:"+capacity.KindComponentEvent] <= 0 {
		t.Errorf("transition %v, want above zero", fit.at["trans:"+capacity.KindComponentEvent])
	}
}
