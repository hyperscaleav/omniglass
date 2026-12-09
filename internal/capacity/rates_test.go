package capacity

import (
	"testing"
)

// The evaluation queue's arrival is the evaluations the pipeline runs, not
// the samples that land (#3281): with a rate per system the samples drop out
// of it, and only with no rate at all is every sample counted, labelled as
// the upper bound it is.
func TestModelEvaluationsFollowTheRate(t *testing.T) {
	v := vol(230, 10, 12) // 920 samples/s
	v.Rates = EvaluationRates{PerSystem: 0.02, CalcPerSystem: 0.005, From: EvaluationsMeasured}
	f := Model(v, fullCosts(), deployment(), nil)
	const evals = 230 * 0.02
	if !near(f.EvaluationsPerSecond, evals) || f.EvaluationsFrom != EvaluationsMeasured || f.EvaluationsLabel != MeasuredLabel {
		t.Fatalf("evaluations = %v from %q (%q), want %v measured", f.EvaluationsPerSecond, f.EvaluationsFrom, f.EvaluationsLabel, evals)
	}
	if got, want := q(f, QueueEvaluation).Forecast, evals*0.0005/8; !near(got, want) {
		t.Errorf("evaluation forecast = %v, want %v", got, want)
	}
	// The calc tick runs the calc rules' share of them, not every calc rule.
	if got, want := q(f, QueueCalcTick).Forecast, 230*0.005*0.010/8; !near(got, want) {
		t.Errorf("calc tick forecast = %v, want %v", got, want)
	}
	if got, want := q(f, QueueDatabasePool).Forecast, (920*0.05+evals*0.5)/1000/4; !near(got, want) {
		t.Errorf("database forecast = %v, want %v", got, want)
	}
	// The calc evaluations are among the evaluations: their CPU is not
	// counted twice.
	if want := 920*0.0002 + evals*0.0005; !near(f.ServerCPUCores, want) {
		t.Errorf("server CPU = %v, want %v", f.ServerCPUCores, want)
	}

	none := Model(vol(230, 10, 12), fullCosts(), deployment(), nil)
	if none.EvaluationsFrom != EvaluationsEverySample || none.EvaluationsLabel != UpperBoundLabel || !near(none.EvaluationsPerSecond, 920) {
		t.Errorf("no rate: %v from %q (%q), want every sample", none.EvaluationsPerSecond, none.EvaluationsFrom, none.EvaluationsLabel)
	}
	if none.SystemsPerServer != 0 {
		t.Errorf("no rate says a server holds %d; counting every sample cannot say", none.SystemsPerServer)
	}
}

func TestModelReadsTheBenchRateWhenTheVolumeHasNone(t *testing.T) {
	c := fullCosts()
	c.Rates = EvaluationRates{PerSystem: 0.01, CalcPerSystem: 0.004, From: EvaluationsBench}
	f := Model(vol(100, 10, 12), c, deployment(), nil)
	if f.EvaluationsFrom != EvaluationsBench || f.EvaluationsLabel != BenchRateLabel || !near(f.EvaluationsPerSecond, 1) {
		t.Errorf("bench: %v from %q", f.EvaluationsPerSecond, f.EvaluationsFrom)
	}
	v := vol(100, 10, 12)
	v.Rates = EvaluationRates{PerSystem: 0.03, From: EvaluationsMeasured}
	if g := Model(v, c, deployment(), nil); g.EvaluationsFrom != EvaluationsMeasured || !near(g.EvaluationsPerSecond, 3) {
		t.Errorf("the install's own rate wins: %v from %q", g.EvaluationsPerSecond, g.EvaluationsFrom)
	}
}

// One server holds the systems at which its busiest queue reaches the
// sizing target; it grows straight with the systems, so the answer does not
// move with the fleet it is read at.
func TestSystemsPerServer(t *testing.T) {
	c := fullCosts()
	c.Rates = EvaluationRates{PerSystem: 0.5, CalcPerSystem: 0.1, From: EvaluationsBench}
	d := deployment()
	d.EvaluatorConcurrency = 1
	small, large := Model(vol(100, 1, 1), c, d, nil), Model(vol(200, 1, 1), c, d, nil)
	// The calc tick is busiest: 100 x 0.1 x 10 ms = 0.1 on one worker (the
	// evaluation queue is 100 x 0.5 x 0.5 ms = 0.025).
	if want := int(100 * TargetUtilization / 0.1); small.SystemsPerServer != want {
		t.Errorf("holds %d, want %d", small.SystemsPerServer, want)
	}
	if d := small.SystemsPerServer - large.SystemsPerServer; d < -1 || d > 1 {
		t.Errorf("holds %d at 100 systems and %d at 200", small.SystemsPerServer, large.SystemsPerServer)
	}
	if z := Model(Volume{}, c, d, nil); z.SystemsPerServer != 0 {
		t.Errorf("no systems holds %d", z.SystemsPerServer)
	}
}

// A queue whose rows have no measured wall time has no service time: it is
// not yet calibrated, never forecast as free.
func TestNoWallTimeIsNotCalibrated(t *testing.T) {
	c := fullCosts()
	for i := range c.Operations {
		if c.Operations[i].Kind == "evaluation:threshold" || c.Operations[i].Kind == "evaluation:window" {
			c.Operations[i].WallMs = 0
		}
	}
	f := Model(vol(10, 1, 1), c, deployment(), nil)
	if q(f, QueueEvaluation).Calibrated || !contains(f.NotYetCalibrated, string(QueueEvaluation)) {
		t.Errorf("evaluation = %+v", q(f, QueueEvaluation))
	}
}

func TestMeasuredRates(t *testing.T) {
	live := []QueueReading{
		{Queue: "evaluation:component_event", ArrivalPerSecond: 8},
		{Queue: "evaluation:system_calc", ArrivalPerSecond: 2},
		{Queue: QueueIngest, ArrivalPerSecond: 4},
	}
	r, ok := MeasuredRates(live, 20, 100, 150)
	if !ok || r.From != EvaluationsMeasured || !near(r.PerSystem, 10*1.5/20) || !near(r.CalcPerSystem, 2*1.5/20) {
		t.Errorf("rates = %+v %v", r, ok)
	}
	if r, _ := MeasuredRates(live, 20, 0, 150); !near(r.PerSystem, 0.5) {
		t.Errorf("with no observed samples there is nothing to scale by: %+v", r)
	}
	if r, _ := MeasuredRates(live, 20, 150, 100); !near(r.PerSystem, 0.5) {
		t.Errorf("a cadence under what lands does not hide measured evaluations: %+v", r)
	}
	if _, ok := MeasuredRates(live[2:], 20, 100, 100); ok {
		t.Error("no evaluation reading is no measured rate")
	}
	if _, ok := MeasuredRates(live, 0, 100, 100); ok {
		t.Error("no systems is no rate per system")
	}
}

func TestRatesCarryThroughSumsAndTheFleetMix(t *testing.T) {
	live := Volume{SystemsByType: map[string]int{"a": 10}, Rates: EvaluationRates{PerSystem: 0.2, From: EvaluationsMeasured}}
	if got := AddVolumes(live, SystemDelta("a")).Rates; got != live.Rates {
		t.Errorf("a delta keeps the install's rate: %+v", got)
	}
	if got := AddVolumes(Volume{}, live).Rates; got != live.Rates {
		t.Errorf("an empty first volume takes the second's: %+v", got)
	}
	if got := AtFleetMix(live, Volume{SystemsByType: map[string]int{"a": 500}}).Rates; got != live.Rates {
		t.Errorf("a what-if left empty runs at the fleet's rate: %+v", got)
	}
}
