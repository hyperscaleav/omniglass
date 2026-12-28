package main

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/capacity"
)

// The made-up costs the standards fixture's steps are built from, priced by
// the fixed form: the fit has to find them again.
var (
	fixtureIdle  = map[string]float64{capacity.PhaseEventPass: 2, capacity.PhaseCalcDrain: 2, capacity.PhaseSystemPass: 0.5}
	fixtureCosts = map[string][]float64{
		capacity.PhaseEventPass:  {5, 0.1, 8},
		capacity.PhaseCalcDrain:  {6, 0.4, 0},
		capacity.PhaseSystemPass: {0.4, 0.08, 18},
	}
	fixtureMembers = map[string]float64{"a-room": 3, "b-room": 5, capacity.NeverFittedStandard: 4}
)

// standardsFixture builds a small standards section whose steps cost exactly
// what fixtureCosts say: one run per standard, an idle step and five loaded
// ones, two below the band and three in it. edit, when set, changes a step
// before its busy share is read back.
func standardsFixture(t *testing.T, edit func(standard string, step map[string]any)) map[string]any {
	t.Helper()
	const wall = 100.0
	var runs []any
	for i, std := range []string{"a-room", "b-room", capacity.NeverFittedStandard} {
		m := fixtureMembers[std]
		var steps []any
		for j, k := range []float64{0, 0.1, 0.3, 1, 1.5, 1.8} {
			f := 1 + 0.3*float64((i+j)%4)
			o := capacity.StepObservation{Standard: std, Systems: int(k * 1000), Held: true, MembersPerSystem: m, Phases: map[string]capacity.PhaseRate{}}
			totals := map[string][2]int64{
				capacity.PhaseEventPass:  {int64(math.Round(200 * k * wall)), int64(math.Round(10 * k * f * wall))},
				capacity.PhaseCalcDrain:  {int64(math.Round(100 * k * wall)), int64(math.Round(2 * k * f * wall))},
				capacity.PhaseSystemPass: {int64(math.Round(50 * k * wall)), int64(math.Round(5 * k * f * wall))},
			}
			passes := map[string]float64{capacity.PhaseEventPass: 10, capacity.PhaseCalcDrain: 1, capacity.PhaseSystemPass: 1}
			for _, ph := range capacity.CostPhases {
				o.Phases[ph] = capacity.PhaseRate{Passes: passes[ph], Visits: float64(totals[ph][0]) / wall, Transitions: float64(totals[ph][1]) / wall}
			}
			var phases []any
			busy := 0.0
			form := capacity.FixedCostForm()
			for _, ph := range capacity.CostPhases {
				ms := fixtureIdle[ph] * passes[ph]
				for n, v := range capacity.TermValues(o, ph, form[ph]) {
					ms += fixtureCosts[ph][n] * v
				}
				busy += ms / 1000
				phases = append(phases, map[string]any{"phase": ph, "passes": passes[ph] * wall, "wall_ms": ms * wall,
					"visited": map[string]any{"component_event": totals[ph][0]}, "transitions": map[string]any{"component_event": totals[ph][1]}})
			}
			step := map[string]any{"systems": o.Systems, "wall_seconds": wall, "tick_busy_share": busy, "held": true,
				"members_per_system": map[string]any{"mean": m}, "pipeline_phases": phases}
			if edit != nil {
				edit(std, step)
			}
			steps = append(steps, step)
		}
		runs = append(runs, map[string]any{
			"date":        []string{"2026-12-18", "2026-12-17", "2026-12-18"}[i],
			"measurement": true,
			"build":       map[string]any{"commit": "c0ffee", "evaluator_hash": "h1", "evaluator_files": 73},
			"settings":    map[string]any{"standard": std},
			"capacity":    []any{map[string]any{"candidate": "production", "replicas": 1, "steps": steps}},
		})
	}
	return map[string]any{"id": "standards", "title": "Standards", "measurement": true, "runs": runs}
}

// withStandards is the fixture with a standards section appended.
func withStandards(t *testing.T, sec map[string]any) Inputs {
	t.Helper()
	in := fixture(t)
	var eb map[string]any
	if err := json.Unmarshal(in.EvalBench.Data, &eb); err != nil {
		t.Fatal(err)
	}
	eb["sections"] = append(eb["sections"].([]any), sec)
	b, err := json.Marshal(eb)
	if err != nil {
		t.Fatal(err)
	}
	in.EvalBench.Data = b
	// The fixture's runs measured evaluator h1, and the tree is at h1 too.
	in.EvaluatorHash = "h1"
	return in
}

func TestTheStandardsWriteThePhaseCostModel(t *testing.T) {
	c := class(t, build(t, withStandards(t, standardsFixture(t, nil))), 8, 16)
	pm := c.PhaseModel
	if pm == nil {
		t.Fatal("no phase cost model on the bench's host class")
	}
	src := pm.Source
	if src.File != "docs/src/generated/eval-bench.json" || src.Section != "standards" || src.Runs != 3 || src.NeverFittedStandard != capacity.NeverFittedStandard {
		t.Errorf("source = %+v", src)
	}
	if !slices.Equal(src.Dates, []string{"2026-12-17", "2026-12-18"}) {
		t.Errorf("dates = %v, want each run date once, in order", src.Dates)
	}
	if !slices.Equal(src.Standards, []string{"a-room", "b-room", capacity.NeverFittedStandard}) {
		t.Errorf("standards = %v", src.Standards)
	}
	if want := []capacity.BenchBuild{{Commit: "c0ffee", EvaluatorHash: "h1", EvaluatorFiles: 73}}; !slices.Equal(src.Builds, want) {
		t.Errorf("builds = %+v, want %+v", src.Builds, want)
	}
	form := capacity.FixedCostForm()
	if len(pm.Phases) != len(capacity.CostPhases) {
		t.Fatalf("phases = %+v", pm.Phases)
	}
	for i, ph := range capacity.CostPhases {
		p := pm.Phases[i]
		if p.Phase != ph || math.Abs(p.IdleMsPerPass-fixtureIdle[ph]) > 1e-9 || len(p.Terms) != len(form[ph]) {
			t.Fatalf("phase %d = %+v, want %s idle %v", i, p, ph, fixtureIdle[ph])
		}
		if p.PassesPerS.Low <= 0 || p.PassesPerS.Low > p.PassesPerS.High {
			t.Errorf("%s passes a second %+v, want the fewest and most the steps ran", ph, p.PassesPerS)
		}
		for n, term := range p.Terms {
			if term.Term != form[ph][n].String() || math.Abs(term.MsPerUnit-fixtureCosts[ph][n]) > 1e-6 {
				t.Errorf("%s term %d = %+v, want %s at %v ms", ph, n, term, form[ph][n], fixtureCosts[ph][n])
			}
		}
	}
	h := pm.HeldOut
	if h.Verdict != capacity.VerdictProven || h.Reason != "" {
		t.Errorf("verdict = %q %q, want proven", h.Verdict, h.Reason)
	}
	if h.BandSteps != 9 || h.BandPassed != 9 || h.BelowSteps != 9 || h.BelowPassed != 9 {
		t.Errorf("held out = %+v, want 9/9 in the band and 9/9 below", h)
	}
	if math.Abs(h.MinBandRatio-1) > 1e-6 || math.Abs(h.MaxBandRatio-1) > 1e-6 {
		t.Errorf("band ratio %v..%v, want 1", h.MinBandRatio, h.MaxBandRatio)
	}
	g := h.Gate
	if g.BandLowBusy != capacity.BandLowBusy || g.BandHighBusy != capacity.BandHighBusy || g.LowRatio != capacity.GateLowRatio ||
		g.HighRatio != capacity.GateHighRatio || g.BelowPoints != capacity.GateBelowPoints || g.MinBandStepsPerStandard != capacity.MinBandStepsPerStandard {
		t.Errorf("gate = %+v", g)
	}
}

// A standard whose busiest-but-one step measured half again what its costs
// say is a forecast outside the gate: the model is unproven, and says where.
func TestAStandardOutsideTheBandIsUnproven(t *testing.T) {
	sec := standardsFixture(t, func(std string, step map[string]any) {
		if std == "b-room" && step["systems"] == 1000 {
			step["tick_busy_share"] = step["tick_busy_share"].(float64) * 1.5
		}
	})
	h := class(t, build(t, withStandards(t, sec)), 8, 16).PhaseModel.HeldOut
	if h.Verdict != capacity.VerdictUnproven {
		t.Fatalf("verdict = %q, want unproven", h.Verdict)
	}
	if h.BandPassed != h.BandSteps-1 {
		t.Errorf("band %d/%d, want one step to miss", h.BandPassed, h.BandSteps)
	}
	if !strings.Contains(h.Reason, "b-room") || !strings.Contains(h.Reason, "1000 systems") {
		t.Errorf("reason %q does not name the standard and step that missed", h.Reason)
	}
}

// Too few steps in the band is not proof, however well they forecast.
func TestTooFewStepsInTheBandIsUnproven(t *testing.T) {
	sec := standardsFixture(t, func(std string, step map[string]any) {
		if std == "a-room" && step["systems"] == 1800 {
			step["held"] = false
		}
	})
	h := class(t, build(t, withStandards(t, sec)), 8, 16).PhaseModel.HeldOut
	if h.Verdict != capacity.VerdictUnproven || !strings.Contains(h.Reason, "a-room") || !strings.Contains(h.Reason, "2 steps") {
		t.Errorf("verdict = %q %q, want unproven naming a-room's 2 steps", h.Verdict, h.Reason)
	}
}

// Runs of two evaluators are two different things to price: refuse them.
func TestTwoEvaluatorsInTheStandardsRefuse(t *testing.T) {
	sec := standardsFixture(t, nil)
	sec["runs"].([]any)[1].(map[string]any)["build"].(map[string]any)["evaluator_hash"] = "h2"
	_, err := Generate(withStandards(t, sec))
	if err == nil || !strings.Contains(err.Error(), "h1") || !strings.Contains(err.Error(), "h2") {
		t.Fatalf("err = %v, want a refusal naming both evaluator hashes", err)
	}
}

func TestNoStandardsNoPhaseModel(t *testing.T) {
	for _, c := range build(t, fixture(t)).Classes {
		if c.PhaseModel != nil {
			t.Errorf("%s has a phase model with no standards section", c.Host.Name)
		}
	}
}

// A phase model measured on an older evaluator is written and marked, never
// refused (#3620): make gen and CI keep running, and the forecast it prices
// is hidden instead. Runs of the evaluator in the tree are marked current;
// runs of another, or a tree whose evaluator could not be read, are not. The
// table names the evaluator in the tree beside the runs' own.
func TestAPhaseModelRecordsWhetherItsEvaluatorIsCurrent(t *testing.T) {
	for _, c := range []struct {
		name, current string
		want          bool
	}{
		{"the same evaluator", "h1", true},
		{"another evaluator", "h9", false},
		{"no evaluator read", "", false},
	} {
		in := withStandards(t, standardsFixture(t, nil))
		in.EvaluatorHash = c.current
		pm := class(t, build(t, in), 8, 16).PhaseModel
		if pm == nil {
			t.Fatalf("%s: no phase model written", c.name)
		}
		if pm.MeasuredOnCurrentEvaluator != c.want || pm.CurrentEvaluatorHash != c.current {
			t.Errorf("%s: measured on current %v, current hash %q; want %v, %q", c.name, pm.MeasuredOnCurrentEvaluator, pm.CurrentEvaluatorHash, c.want, c.current)
		}
		warn := staleWarning(pm)
		if c.want {
			if warn != "" {
				t.Errorf("%s: warned %q", c.name, warn)
			}
			continue
		}
		for _, want := range []string{"h1", "make eval-bench", "make eval-bench-merge", "make gen"} {
			if !strings.Contains(warn, want) {
				t.Errorf("%s: warning %q does not name %q", c.name, warn, want)
			}
		}
		if c.current != "" && !strings.Contains(warn, c.current) {
			t.Errorf("%s: warning %q does not name the current evaluator %q", c.name, warn, c.current)
		}
		if strings.Contains(warn, "\n") {
			t.Errorf("%s: warning %q is more than one line", c.name, warn)
		}
	}
	// With no standards section there is no phase model, and nothing to warn.
	if staleWarning(nil) != "" {
		t.Error("warned with no phase model")
	}
}
