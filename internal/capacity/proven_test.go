package capacity

import "testing"

// The old single-figure evaluation forecast is never shown (#3613, #3612):
// Proven leaves out every figure that comes from it, with the reason, and
// the measured ones stay. The range the gate may show in its place is
// ShowEvaluationRange's (gate_test.go).

func provenView(t *testing.T) (Forecast, Forecast) {
	t.Helper()
	raw := Model(benchVolume(12000), unitCosts(), planDep(), nil)
	if e := q(raw, QueueEvaluation); !e.Calibrated || e.Forecast <= 0 || e.FullAtSystems == 0 || len(raw.Plan.Gaps) == 0 {
		t.Fatalf("fixture: the raw model should price the evaluation queue and name its gap, got %+v", e)
	}
	return raw, Proven(raw)
}

func TestProvenHidesTheEvaluationForecastAndSaysWhy(t *testing.T) {
	_, f := provenView(t)
	e := q(f, QueueEvaluation)
	if e.Withheld != ForecastNotProven {
		t.Fatalf("reason = %q, want %q", e.Withheld, ForecastNotProven)
	}
	if e.FullAtSystems != 0 || e.LateAtSystems != 0 || e.FullAtLeast || e.LateAtLeast {
		t.Errorf("full at / late at still set: %+v", e)
	}
	if e.Action != ScaleNone || e.Bottleneck {
		t.Errorf("a hidden forecast still drives an action or the bottleneck: %+v", e)
	}
	if f.SystemsPerServer != 0 {
		t.Errorf("systems per server = %d, want none while the evaluation forecast is hidden", f.SystemsPerServer)
	}
}

func TestProvenLeavesOtherQueuesAlone(t *testing.T) {
	raw, f := provenView(t)
	for _, name := range []Queue{QueueIngest, QueueCalcTick, QueueSweep} {
		a, b := q(raw, name), q(f, name)
		b.Bottleneck, a.Bottleneck = false, false
		if a != b {
			t.Errorf("%s changed:\nraw    %+v\nproven %+v", name, a, b)
		}
		if b.Withheld != "" {
			t.Errorf("%s was withheld", name)
		}
	}
}

func TestProvenBottleneckIsAQueueWhoseForecastIsShown(t *testing.T) {
	raw, f := provenView(t)
	if raw.Bottleneck != QueueEvaluation {
		t.Fatalf("fixture: raw bottleneck = %s, want evaluation", raw.Bottleneck)
	}
	if f.Bottleneck == QueueEvaluation {
		t.Fatal("the bottleneck is the queue whose forecast is hidden")
	}
	n := 0
	for _, r := range f.Queues {
		if r.Bottleneck {
			n++
			if r.Queue != f.Bottleneck {
				t.Errorf("row %s marked, bottleneck is %s", r.Queue, f.Bottleneck)
			}
		}
	}
	if f.Bottleneck != "" && n != 1 {
		t.Errorf("%d rows marked the bottleneck, want 1", n)
	}
}

func TestProvenPlanDropsTheEvaluationGapAndTheServerCores(t *testing.T) {
	_, f := provenView(t)
	for _, g := range f.Plan.Gaps {
		if g.Queue == QueueEvaluation {
			t.Errorf("the plan still names an evaluation gap from the hidden forecast: %+v", g)
		}
	}
	if f.Plan.ServerCores != 0 || f.Plan.ServerCoresWithheld != ForecastNotProven {
		t.Errorf("server cores = %d (%q), want withheld with the reason", f.Plan.ServerCores, f.Plan.ServerCoresWithheld)
	}
	if f.Plan.Servers < 1 {
		t.Errorf("servers = %d: the ingest's server count is not from the evaluation forecast and stays", f.Plan.Servers)
	}
	r := roleOf(f, RoleServer)
	if r.CoresState != FigureNotProven || r.Cores != 0 || r.CoresReason != ForecastNotProven {
		t.Errorf("server role cores = %+v, want not proven with the reason", r)
	}
	if d := roleOf(f, RoleDatabase); d.CoresState != FigureNotProven || d.Cores != 0 || d.CoresReason != ForecastNotProven {
		t.Errorf("database role cores = %+v, want not proven with the reason: they come from the database pool's time, which leans on the evaluation costs", d)
	}
	if f.Plan.DatabaseCores != 0 || f.Plan.DatabasePoolPerServer != 0 || f.Plan.DatabaseWithheld != ForecastNotProven {
		t.Errorf("plan database = %d cores, pool %d (%q), want both left out with the reason", f.Plan.DatabaseCores, f.Plan.DatabasePoolPerServer, f.Plan.DatabaseWithheld)
	}
	if o := roleOf(f, RoleOutpost); o.CoresState == FigureNotProven {
		t.Error("outpost cores were withheld; they do not lean on the evaluation costs")
	}
}

// The database pool and the server CPU lean on the evaluation unit costs too
// (Fred's ruling on #3613), so they are hidden the same way.
func TestProvenHidesTheDatabasePoolAndServerCPUForecasts(t *testing.T) {
	raw, f := provenView(t)
	for _, name := range []Queue{QueueDatabasePool, QueueServerCPU} {
		before := q(raw, name)
		if !before.Calibrated || before.Forecast <= 0 {
			t.Fatalf("fixture: raw %s should be priced, got %+v", name, before)
		}
		got := q(f, name)
		if got.Withheld != ForecastNotProven || got.Action != ScaleNone || got.Bottleneck || got.FullAtSystems != 0 || got.LateAtSystems != 0 {
			t.Errorf("%s = %+v, want withheld with no action, bottleneck, full-at or late-at", name, got)
		}
		if !ForecastWithheld(name) {
			t.Errorf("ForecastWithheld(%s) = false", name)
		}
	}
}

// The calibrated reference ceiling is the evaluations a second at which the
// bottleneck fills, from its forecast: left out with the forecasts.
func TestProvenLeavesOutTheCalibratedReferenceCeiling(t *testing.T) {
	raw, f := provenView(t)
	if raw.EvaluationsPerSecondCeiling <= 0 {
		t.Fatal("fixture: the raw model should give a reference ceiling")
	}
	if f.EvaluationsPerSecondCeiling != 0 {
		t.Errorf("reference ceiling = %v, want none", f.EvaluationsPerSecondCeiling)
	}
	v := BuildView(nil, benchVolume(12000), unitCosts(), planDep())
	if v.Ceiling.HasReference {
		t.Errorf("view ceiling still carries a reference: %+v", v.Ceiling)
	}
}

func TestProvenDoesNotChangeTheModelsOwnAnswer(t *testing.T) {
	raw, _ := provenView(t)
	if e := q(raw, QueueEvaluation); e.Withheld != "" || e.Forecast <= 0 {
		t.Errorf("Proven mutated its input: %+v", e)
	}
	if roleOf(raw, RoleServer).CoresState != FigureCalibrated {
		t.Error("Proven mutated the input's roles")
	}
}

func TestProvenIsANoOpWhenTheEvaluationQueueIsNotPriced(t *testing.T) {
	raw := Model(benchVolume(100), SizingCosts{}, planDep(), nil)
	got := Proven(raw)
	for _, r := range got.Queues {
		if r.Withheld != "" {
			t.Errorf("%s withheld with nothing forecast", r.Queue)
		}
	}
}

func TestForecastWithheldNamesTheEvaluationQueueAndItsKinds(t *testing.T) {
	for q, want := range map[Queue]bool{
		QueueEvaluation: true, EvaluationQueue("threshold"): true, QueueDatabasePool: true, QueueServerCPU: true,
		QueueIngest: false, QueueCalcTick: false, QueueSweep: false, QueueOutbox: false,
	} {
		if got := ForecastWithheld(q); got != want {
			t.Errorf("ForecastWithheld(%s) = %v, want %v", q, got, want)
		}
	}
}

// With no range to show (here no phase model), the view withholds the
// evaluation forecast as not priced (#3621); with a model that failed its
// check, as not proven. Either way the old single figure does not show.
func TestBuildViewWithholdsTheEvaluationForecast(t *testing.T) {
	v := BuildView(nil, benchVolume(12000), unitCosts(), planDep())
	e := vq(v, QueueEvaluation)
	if e.Withheld != ForecastNotPriced || e.FullAtSystems != 0 || e.LateAtSystems != 0 {
		t.Fatalf("evaluation row = %+v, want the reason and no full-at or late-at", e)
	}
	if u := vq(BuildView(nil, benchVolume(12000), gateCosts(VerdictUnproven), planDep()), QueueEvaluation); u.Withheld != ForecastNotProven {
		t.Errorf("unproven model: withheld %q, want %q", u.Withheld, ForecastNotProven)
	}
	if v.SystemsPerServer != 0 {
		t.Errorf("systems per server = %d", v.SystemsPerServer)
	}
	if v.Bottleneck == QueueEvaluation {
		t.Error("bottleneck is the evaluation queue")
	}
	if i := vq(v, QueueIngest); i.Withheld != "" || !i.Calibrated {
		t.Errorf("ingest row = %+v, want its forecast kept", i)
	}
}

func TestBuildViewKeepsTheEvaluationQueuesMeasuredFigures(t *testing.T) {
	live := []QueueReading{{Queue: EvaluationQueue("threshold"), ArrivalPerSecond: 40, ServiceSeconds: 0.005, Workers: 1}}
	vol := benchVolume(3000)
	vol.Rates = EvaluationRates{PerSystem: 0.01, From: EvaluationsMeasured}
	live[0].ArrivalPerSecond = 30
	v := BuildViewWith(live, vol, unitCosts(), planDep(), []Backlog{{Queue: QueueEvaluation, Seconds: 60, Then: 1, Now: 100}})
	e := vq(v, QueueEvaluation)
	if !e.HasActual || !near(e.Actual, 0.15) {
		t.Errorf("measured utilization = %v (has %v), want 0.15", e.Actual, e.HasActual)
	}
	if !e.BacklogGrowing || v.Bottleneck != QueueEvaluation {
		t.Errorf("a growing backlog still says so and leads: growing %v, bottleneck %s", e.BacklogGrowing, v.Bottleneck)
	}
	if e.Target != 0.6 || !e.TargetMeasured {
		t.Errorf("target = %v measured %v, want the bench's 0.6 kept", e.Target, e.TargetMeasured)
	}
}
