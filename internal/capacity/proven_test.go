package capacity

import "testing"

// The evaluation forecast is hidden until it passes its accuracy check
// (#3613, #3612): every figure that comes from it is left out, with the
// reason, and the measured ones stay.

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
	for _, name := range []Queue{QueueIngest, QueueCalcTick, QueueSweep, QueueDatabasePool, QueueServerCPU} {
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
	if d := roleOf(f, RoleDatabase); d.CoresState != FigureCalibrated {
		t.Errorf("database cores state = %s, want unchanged", d.CoresState)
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
		QueueEvaluation: true, EvaluationQueue("threshold"): true,
		QueueIngest: false, QueueCalcTick: false, QueueSweep: false, QueueOutbox: false, QueueDatabasePool: false,
	} {
		if got := ForecastWithheld(q); got != want {
			t.Errorf("ForecastWithheld(%s) = %v, want %v", q, got, want)
		}
	}
}

func TestBuildViewWithholdsTheEvaluationForecast(t *testing.T) {
	v := BuildView(nil, benchVolume(12000), unitCosts(), planDep())
	e := vq(v, QueueEvaluation)
	if e.Withheld != ForecastNotProven || e.FullAtSystems != 0 || e.LateAtSystems != 0 {
		t.Fatalf("evaluation row = %+v, want the reason and no full-at or late-at", e)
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
