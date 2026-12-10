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
	// The pipeline's one worker: 100 x 0.5 evaluations x 0.5 ms = 0.025 (the
	// calc rules' evaluations are among them, and the calc tick is read
	// through the pipeline). Sized to its fallback 50 percent, 100 x 0.5 /
	// 0.025 = 2000.
	if want := int(100 * FallbackPipelineTarget / 0.025); small.SystemsPerServer != want {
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
	r, ok := MeasuredRates(live, nil, 20, 100, 150)
	if !ok || r.From != EvaluationsMeasured || !near(r.PerSystem, 10*1.5/20) || !near(r.CalcPerSystem, 2*1.5/20) {
		t.Errorf("rates = %+v %v", r, ok)
	}
	// The install's own mix by kind, the platform's own rules left out.
	if !near(r.ByKind.ComponentEvent, 8*1.5/20) || !near(r.ByKind.SystemCalc, 2*1.5/20) || r.ByKind.SystemEvent != 0 {
		t.Errorf("by kind = %+v", r.ByKind)
	}
	own := []QueueReading{{Queue: "evaluation:component_event", ArrivalPerSecond: 2}}
	if r, _ := MeasuredRates(live, own, 20, 100, 100); !near(r.ByKind.ComponentEvent, 6.0/20) || !near(r.ByKind.Total(), r.PerSystem) {
		t.Errorf("by kind less the platform's = %+v, all %v", r.ByKind, r.PerSystem)
	}
	if r, _ := MeasuredRates(append(live, QueueReading{Queue: "evaluation:other", ArrivalPerSecond: 1}), nil, 20, 100, 100); r.ByKind.Total() != 0 {
		t.Errorf("a kind the model does not know leaves the rate unsplit: %+v", r.ByKind)
	}
	if r, _ := MeasuredRates(live, nil, 20, 0, 150); !near(r.PerSystem, 0.5) {
		t.Errorf("with no observed samples there is nothing to scale by: %+v", r)
	}
	if r, _ := MeasuredRates(live, nil, 20, 150, 100); !near(r.PerSystem, 0.5) {
		t.Errorf("a cadence under what lands does not hide measured evaluations: %+v", r)
	}
	if _, ok := MeasuredRates(live[2:], nil, 20, 100, 100); ok {
		t.Error("no evaluation reading is no measured rate")
	}
	if _, ok := MeasuredRates(live, nil, 0, 100, 100); ok {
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

// The platform's own rules (a process's heap or goroutines growing, on the
// server's and the outposts' platform components) do not grow with the
// fleet (#3281). Measured apart, they leave the rate per system the fleet's
// alone, and a what-if at ten times the systems scales only the fleet's part.
func TestThePlatformsOwnEvaluationsStayAFixedLoad(t *testing.T) {
	const systems = 20
	fleet := []QueueReading{
		{Queue: "evaluation:component_event", ArrivalPerSecond: 8},
		{Queue: "evaluation:system_calc", ArrivalPerSecond: 2},
	}
	// The same fleet with the platform's own rules running beside it: 6
	// component event evaluations a second and 1 calc a second of its own.
	withPlatform := []QueueReading{
		{Queue: "evaluation:component_event", ArrivalPerSecond: 8 + 6},
		{Queue: "evaluation:system_calc", ArrivalPerSecond: 2},
		{Queue: "evaluation:component_calc", ArrivalPerSecond: 1},
	}
	platform := []QueueReading{
		{Queue: "evaluation:component_event", ArrivalPerSecond: 6},
		{Queue: "evaluation:component_calc", ArrivalPerSecond: 1},
	}
	only, _ := MeasuredRates(fleet, nil, systems, 0, 0)
	both, ok := MeasuredRates(withPlatform, platform, systems, 0, 0)
	if !ok || !near(both.PerSystem, only.PerSystem) || !near(both.CalcPerSystem, only.CalcPerSystem) {
		t.Fatalf("with the platform's own rules the rate per system is %+v, want the fleet's alone %+v", both, only)
	}
	if !near(both.PerSystem, 0.5) || !near(both.PlatformPerSecond, 7) || !near(both.PlatformCalcPerSecond, 1) {
		t.Fatalf("rates = %+v, want 0.5 per system and 7 a second of the platform's own (1 calc)", both)
	}
	// Counted in the rate per system, as before, the lab would read 0.85.
	if naive, _ := MeasuredRates(withPlatform, nil, systems, 0, 0); !near(naive.PerSystem, 0.85) {
		t.Fatalf("folded in, the rate per system is %v, want 0.85", naive.PerSystem)
	}

	v := vol(systems, 1, 1)
	v.Rates = both
	big := vol(10*systems, 1, 1)
	big.Rates = both
	c := fullCosts()
	d := deployment()
	if got := Model(v, c, d, nil).EvaluationsPerSecond; !near(got, 0.5*systems+7) {
		t.Errorf("at %d systems the forecast counts %v evaluations a second, want %v", systems, got, 0.5*systems+7)
	}
	if got := Model(big, c, d, nil).EvaluationsPerSecond; !near(got, 0.5*10*systems+7) {
		t.Errorf("at %d systems the forecast counts %v evaluations a second, want %v", 10*systems, got, 0.5*10*systems+7)
	}
	// The calc tick runs the platform's own calc rules once, not per system.
	if got, want := q(Model(big, c, d, nil), QueueCalcTick).Forecast, (0.1*10*systems+1)*0.010/8; !near(got, want) {
		t.Errorf("calc tick forecast = %v, want %v", got, want)
	}
	// What one server holds does not move with the fleet it is read at:
	// the fixed load is not spread over the systems as if each brought it.
	a, b := Model(v, c, d, nil).SystemsPerServer, Model(big, c, d, nil).SystemsPerServer
	if a <= 0 || a-b < -1 || a-b > 1 {
		t.Errorf("holds %d read at %d systems and %d read at %d", a, systems, b, 10*systems)
	}
	// A delta and a what-if left to the fleet keep the fixed load as it is.
	if got := AtFleetMix(v, Volume{SystemsByType: map[string]int{"a": 500}}).Rates; got != both {
		t.Errorf("a what-if left empty runs at %+v, want %+v", got, both)
	}
}
