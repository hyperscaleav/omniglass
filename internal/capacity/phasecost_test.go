package capacity

import (
	"math"
	"slices"
	"strings"
	"testing"
)

// benchReportWithSteps is a bench report in the shape eval-bench.json has:
// sections of runs, each run's capacity steps carrying their pipeline phases.
const benchReportWithSteps = `{"sections": [
 {"id": "capacity", "runs": [{"settings": {"standard": "lecture-hall"}, "capacity": [{"steps": [
   {"systems": 99, "wall_seconds": 1, "tick_busy_share": 0.5, "held": true, "pipeline_phases": []}]}]}]},
 {"id": "standards", "runs": [
  {"settings": {"standard": "small-classroom"}, "capacity": [{"candidate": "production", "steps": [
   {"systems": 0, "wall_seconds": 100, "tick_busy_share": 0.01, "held": true,
    "members_per_system": {"mean": 0},
    "pipeline_phases": [
     {"phase": "event_pass", "passes": 200, "wall_ms": 400, "visited": {"component_event": 0}, "transitions": {}},
     {"phase": "calc_drain", "passes": 100, "wall_ms": 300},
     {"phase": "sweep", "passes": 10, "wall_ms": 999}]},
   {"systems": 50, "wall_seconds": 10, "tick_busy_share": 0.42, "held": true,
    "members_per_system": {"mean": 7.5},
    "pipeline_phases": [
     {"phase": "event_pass", "passes": 20, "wall_ms": 300, "visited": {"component_event": 30, "system_event": 10}, "transitions": {"component_event": 4, "system_event": 1}},
     {"phase": "system_pass", "passes": 10, "wall_ms": 50, "visited": {"system_event": 5}, "transitions": {"system_event": 2}}]}]}]},
  {"settings": {"standard": "divisible-conference"}, "capacity": [{"steps": [
   {"systems": 10, "wall_seconds": 2, "tick_busy_share": 0.97, "held": false, "members_per_system": null,
    "pipeline_phases": [{"phase": "event_pass", "passes": 4, "wall_ms": 8}]}]}]}]}]}`

func TestStepObservationsFromBenchReadsPerSecondRatesOfOneSection(t *testing.T) {
	obs, err := StepObservationsFromBench([]byte(benchReportWithSteps), "standards")
	if err != nil {
		t.Fatal(err)
	}
	if len(obs) != 3 {
		t.Fatalf("got %d steps, want the 3 in the standards section", len(obs))
	}
	idle, busy, held := obs[0], obs[1], obs[2]
	if idle.Standard != "small-classroom" || idle.Systems != 0 || !idle.Held {
		t.Errorf("idle step = %+v", idle)
	}
	if got := idle.Phases[PhaseEventPass]; got != (PhaseRate{Passes: 2, WallMs: 4}) {
		t.Errorf("idle event pass = %+v, want 2 passes and 4 ms a second", got)
	}
	if got := idle.Phases[PhaseSystemPass]; got != (PhaseRate{}) {
		t.Errorf("a phase the step does not report reads as zero, got %+v", got)
	}
	if _, ok := idle.Phases["sweep"]; ok {
		t.Error("the sweep is not one of the fitted phases")
	}
	want := PhaseRate{Passes: 2, WallMs: 30, Visits: 4, Transitions: 0.5}
	if got := busy.Phases[PhaseEventPass]; got != want {
		t.Errorf("event pass = %+v, want %+v (visits and changes summed over rule kinds)", got, want)
	}
	if busy.BusyShare != 0.42 || busy.MembersPerSystem != 7.5 {
		t.Errorf("busy step = %+v", busy)
	}
	if held.Standard != "divisible-conference" || held.Held || held.MembersPerSystem != 0 {
		t.Errorf("a step with no member count reads 0 members, got %+v", held)
	}
}

func TestStepObservationsFromBenchRefusesAMissingSectionOrAZeroWall(t *testing.T) {
	if _, err := StepObservationsFromBench([]byte(benchReportWithSteps), "nope"); err == nil {
		t.Error("a missing section read without an error")
	}
	bad := `{"sections": [{"id": "s", "runs": [{"settings": {"standard": "x"}, "capacity": [{"steps": [{"systems": 1, "wall_seconds": 0, "pipeline_phases": []}]}]}]}]}`
	if _, err := StepObservationsFromBench([]byte(bad), "s"); err == nil {
		t.Error("a step with no wall time read without an error")
	}
}

func TestIdleMsPerPassAveragesTheEmptyFleetSteps(t *testing.T) {
	obs := []StepObservation{
		{Systems: 0, Phases: map[string]PhaseRate{PhaseEventPass: {Passes: 2, WallMs: 4}}},
		{Systems: 0, Phases: map[string]PhaseRate{PhaseEventPass: {Passes: 1, WallMs: 4}, PhaseCalcDrain: {Passes: 1, WallMs: 3}}},
		{Systems: 5, Phases: map[string]PhaseRate{PhaseEventPass: {Passes: 1, WallMs: 100}}},
	}
	idle := IdleMsPerPass(obs)
	if idle[PhaseEventPass] != 3 || idle[PhaseCalcDrain] != 3 || idle[PhaseSystemPass] != 0 {
		t.Fatalf("idle = %v, want event 3 (mean of 2 and 4), calc 3, system 0 (never seen)", idle)
	}
}

func TestFittableStepsKeepsHeldStepsAtMost95PercentBusy(t *testing.T) {
	obs := []StepObservation{
		{Systems: 1, Held: true, BusyShare: 0.95},
		{Systems: 2, Held: true, BusyShare: 0.951},
		{Systems: 3, Held: false, BusyShare: 0.2},
	}
	got := FittableSteps(obs)
	if len(got) != 1 || got[0].Systems != 1 {
		t.Fatalf("got %+v, want only the held step at 95%%", got)
	}
}

func TestTermValuesOnFixedInputs(t *testing.T) {
	o := StepObservation{MembersPerSystem: 4, Phases: map[string]PhaseRate{
		PhaseEventPass: {Passes: 2, Visits: 6, Transitions: 0.5},
	}}
	terms := []Term{BatchFill(1), BatchFill(10), MemberBatchFill(100), MemberVisits(), Visits(), Transitions()}
	got := TermValues(o, PhaseEventPass, terms)
	want := []float64{
		2 * 1 * (1 - math.Exp(-6.0/2/1)),       // 3 visits a pass, batches of 1: nearly 2 a second
		2 * 10 * (1 - math.Exp(-6.0/2/10)),     // batches of 10: close to the 6 visits
		2 * 100 * (1 - math.Exp(-6.0*4/2/100)), // member visits, batches of 100
		24, 6, 0.5,
	}
	for i := range want {
		if !closeTo(got[i], want[i], 1e-12) {
			t.Errorf("%s = %v, want %v", terms[i], got[i], want[i])
		}
	}
	if none := TermValues(StepObservation{}, PhaseEventPass, terms); none[0] != 0 || none[2] != 0 {
		t.Errorf("a phase with no passes fills no batches, got %v", none)
	}
}

func TestTermNamesMatchTheAnalysis(t *testing.T) {
	names := map[Term]string{BatchFill(1): "BF1", MemberBatchFill(100): "BM100", BatchFill(2.5): "BF2.5", MemberVisits(): "VM", Visits(): "V", Transitions(): "Tr"}
	for term, want := range names {
		if term.String() != want {
			t.Errorf("%#v named %q, want %q", term, term.String(), want)
		}
	}
	form := FixedCostForm()
	if got := form[PhaseSystemPass]; len(got) != 3 || got[0] != MemberBatchFill(100) || got[1] != MemberVisits() || got[2] != Transitions() {
		t.Errorf("system pass terms = %v, want BM100 VM Tr", got)
	}
}

func TestWithinGate(t *testing.T) {
	cases := []struct {
		measured, predicted float64
		want                bool
	}{
		{0.5, 0.4, true},    // ratio 0.8, the low edge
		{0.4, 0.5, true},    // ratio 1.25, the high edge
		{0.5, 0.39, false},  // under 0.8, busy enough to count
		{0.4, 0.51, false},  // over 1.25
		{0.1, 0.129, true},  // ratio 1.29 but within 3 points under 30% busy
		{0.1, 0.132, false}, // more than 3 points off
		{0.3, 0.23, false},  // 30% busy is in the band: ratio alone
	}
	for _, c := range cases {
		if got := WithinGate(c.measured, c.predicted); got != c.want {
			t.Errorf("WithinGate(%v, %v) = %v, want %v", c.measured, c.predicted, got, c.want)
		}
	}
}

// pricedStep is a step whose phase walls come from known costs, so a fit
// on such steps must find those costs again.
func pricedStep(standard string, systems int, visits, changes float64) StepObservation {
	ev := PhaseRate{Passes: 30, Visits: visits, Transitions: changes}
	ev.WallMs = 2*ev.Passes + 3*ev.Visits + 20*ev.Transitions
	o := StepObservation{Standard: standard, Systems: systems, Held: true, Phases: map[string]PhaseRate{
		PhaseEventPass: ev, PhaseCalcDrain: {Passes: 1, WallMs: 1}, PhaseSystemPass: {Passes: 1, WallMs: 1},
	}}
	o.BusyShare = (ev.WallMs + 2) / 1000
	return o
}

func TestFitPhaseCostsFindsKnownCosts(t *testing.T) {
	steps := []StepObservation{pricedStep("a", 10, 10, 1), pricedStep("a", 20, 40, 3), pricedStep("b", 30, 70, 2), pricedStep("b", 40, 120, 9)}
	idle := map[string]float64{PhaseEventPass: 2}
	got := FitPhaseCosts(steps, PhaseEventPass, []Term{Visits(), Transitions()}, idle)
	if !closeTo(got[0], 3, 1e-6) || !closeTo(got[1], 20, 1e-6) {
		t.Fatalf("costs = %v, want 3 a visit and 20 a change", got)
	}
}

func TestHeldOutTestPredictsEachStandardFromTheOthers(t *testing.T) {
	steps := []StepObservation{
		pricedStep("a", 10, 10, 1), pricedStep("a", 20, 40, 3),
		pricedStep("b", 30, 70, 2), pricedStep("b", 40, 120, 9),
		pricedStep("c", 50, 90, 4), pricedStep("c", 60, 30, 8),
		pricedStep("never", 5, 300, 1),
	}
	// "never" is wrong on purpose: were it fitted, the others would miss.
	steps[6].Phases[PhaseEventPass] = PhaseRate{Passes: 30, Visits: 300, Transitions: 1, WallMs: 9000}
	steps[6].BusyShare = 9.002
	form := CostForm{PhaseEventPass: {Visits(), Transitions()}, PhaseCalcDrain: {Visits()}, PhaseSystemPass: {Visits()}}
	idle := map[string]float64{PhaseEventPass: 2, PhaseCalcDrain: 1, PhaseSystemPass: 1}
	res := HeldOutTest(steps, form, idle, "never")
	if len(res.Steps) != 7 {
		t.Fatalf("got %d steps, want every step predicted once", len(res.Steps))
	}
	if res.Steps[0].Standard != "a" || res.Steps[6].Standard != "never" {
		t.Errorf("steps run standard by standard in name order: %+v", res.Steps)
	}
	for _, s := range res.Steps[:6] {
		if !closeTo(s.PredictedBusy, s.MeasuredBusy, 1e-6) {
			t.Errorf("%s %d: predicted %v, measured %v", s.Standard, s.Systems, s.PredictedBusy, s.MeasuredBusy)
		}
	}
	if res.BandSteps+res.BelowSteps != 6 || res.BandPassed != res.BandSteps || res.BelowPassed != res.BelowSteps {
		t.Errorf("counts = %+v, want the six priced steps all in the gate and the 900%% step in neither", res)
	}
}

func TestHeldOutVerdict(t *testing.T) {
	band := func(std string, measured, predicted float64) HeldOutStep {
		return HeldOutStep{Standard: std, Systems: 100, MeasuredBusy: measured, PredictedBusy: predicted}
	}
	three := []HeldOutStep{band("a", 0.4, 0.4), band("a", 0.5, 0.55), band("a", 0.6, 0.6), band("a", 0.1, 0.11), band("a", 0.95, 2)}
	cases := map[string]struct {
		steps  []HeldOutStep
		want   string
		reason string
	}{
		"every step within the gate, three in the band": {steps: three, want: VerdictProven},
		"a band step outside the gate": {steps: append(slices.Clone(three), band("a", 0.5, 0.3)),
			want: VerdictUnproven, reason: "the a step at 100 systems was forecast 30 percent busy but measured 50 percent, outside the gate"},
		"a quiet step outside the gate":           {steps: append(slices.Clone(three), band("a", 0.1, 0.2)), want: VerdictUnproven, reason: "measured 10 percent"},
		"a band miss is named before a quiet one": {steps: append(slices.Clone(three), band("a", 0.1, 0.2), band("b", 0.5, 0.3)), want: VerdictUnproven, reason: "the b step"},
		"two band steps is too few":               {steps: three[1:], want: VerdictUnproven, reason: "a has 2 steps between 30 and 90 percent busy"},
		"nothing forecast":                        {want: VerdictUnproven, reason: "no step"},
	}
	for name, c := range cases {
		v, why := HeldOutResult{Steps: c.steps}.Verdict()
		if v != c.want || !strings.Contains(why, c.reason) || (v == VerdictProven) != (why == "") {
			t.Errorf("%s: %s %q, want %s containing %q", name, v, why, c.want, c.reason)
		}
	}
}
