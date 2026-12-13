package capacity

import "testing"

// load adds `rate` samples a second to the volume as one task.
func load(rate float64) Volume {
	return Volume{Polls: []PollVolume{{Driver: "d", Task: "extra", SamplesPerPoll: rate, PollsPerSecond: 1, State: PollObserved}}}
}

func warned(a Admission, q Queue) bool {
	for _, w := range a.Warnings {
		if w.Queue == q {
			return true
		}
	}
	return false
}

func TestAdmitTable(t *testing.T) {
	base := vol(230, 10, 12) // 920 samples/s: database pool at about 0.1265
	cases := []struct {
		name        string
		delta       Volume
		costs       SizingCosts
		limit       PlanLimit
		calibration map[Queue]float64
		wantWarn    []Queue
		wantRefuse  *Refusal
	}{
		{name: "small write warns nothing", delta: load(10)},
		{name: "a write past 80 percent warns the queue it loads", delta: load(6000), wantWarn: []Queue{QueueDatabasePool}},
		{name: "an empty limit never refuses a saturating write", delta: load(60000),
			wantWarn: []Queue{QueueIngest, QueueDatabasePool, QueueServerCPU}},
		{name: "a limit above the projection does not refuse", delta: load(6000),
			limit: PlanLimit{MaxUtilization: map[Queue]float64{QueueDatabasePool: 0.99}}, wantWarn: []Queue{QueueDatabasePool}},
		{name: "a limit below the projection refuses naming the queue", delta: load(6000),
			limit:      PlanLimit{MaxUtilization: map[Queue]float64{QueueDatabasePool: 0.9}},
			wantWarn:   []Queue{QueueDatabasePool},
			wantRefuse: &Refusal{Reason: RefusedUtilization, Queue: QueueDatabasePool, Limit: 0.9}},
		{name: "a limit on a queue the write does not load does not refuse", delta: load(6000),
			limit: PlanLimit{MaxUtilization: map[Queue]float64{QueueCalcTick: 0.0001}}, wantWarn: []Queue{QueueDatabasePool}},
		{name: "a system past max_systems refuses", delta: Volume{SystemsByType: map[string]int{"video_conference": 1}},
			limit:      PlanLimit{MaxSystems: 230},
			wantRefuse: &Refusal{Reason: RefusedSystems, Limit: 230}},
		{name: "a system within max_systems passes", delta: Volume{SystemsByType: map[string]int{"video_conference": 1}},
			limit: PlanLimit{MaxSystems: 231}},
		{name: "a write that adds no system never trips max_systems", delta: load(1), limit: PlanLimit{MaxSystems: 1}},
		{name: "an uncalibrated deployment warns and refuses nothing on utilization", delta: load(60000), costs: SizingCosts{},
			limit: PlanLimit{MaxUtilization: map[Queue]float64{QueueDatabasePool: 0.01, QueueIngest: 0.01}}},
		{name: "a calibration factor scales the projection", delta: load(2000), calibration: map[Queue]float64{QueueDatabasePool: 4},
			wantWarn: []Queue{QueueDatabasePool}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			costs := c.costs
			if costs.Operations == nil && c.name != "an uncalibrated deployment warns and refuses nothing on utilization" {
				costs = fullCosts()
			}
			a := Admit(base, c.delta, costs, deployment(), c.calibration, c.limit)
			if len(a.Warnings) != len(c.wantWarn) {
				t.Fatalf("warnings = %+v, want queues %v", a.Warnings, c.wantWarn)
			}
			for _, q := range c.wantWarn {
				if !warned(a, q) {
					t.Errorf("no warning for %s in %+v", q, a.Warnings)
				}
			}
			for _, w := range a.Warnings {
				if w.After < FallbackScaleThresholdFor(w.Queue) || w.After <= w.Before {
					t.Errorf("warning %+v is not a rise past %v", w, FallbackScaleThresholdFor(w.Queue))
				}
			}
			switch {
			case c.wantRefuse == nil && a.Refusal != nil:
				t.Fatalf("refused %+v, want admitted", *a.Refusal)
			case c.wantRefuse != nil && a.Refusal == nil:
				t.Fatalf("admitted, want refusal %+v", *c.wantRefuse)
			case c.wantRefuse != nil:
				r := *a.Refusal
				if r.Reason != c.wantRefuse.Reason || r.Queue != c.wantRefuse.Queue || r.Limit != c.wantRefuse.Limit {
					t.Errorf("refusal = %+v, want %+v", r, *c.wantRefuse)
				}
			}
		})
	}
}

func TestAdmitReportsBeforeAndAfterPerQueue(t *testing.T) {
	base := vol(230, 10, 12)
	a := Admit(base, load(6000), fullCosts(), deployment(), nil, PlanLimit{})
	want := Model(AddVolumes(base, load(6000)), fullCosts(), deployment(), nil)
	before := Model(base, fullCosts(), deployment(), nil)
	var got QueueImpact
	for _, i := range a.Impacts {
		if i.Queue == QueueDatabasePool {
			got = i
		}
	}
	if !near(got.Before, q(before, QueueDatabasePool).Forecast) || !near(got.After, q(want, QueueDatabasePool).Forecast) {
		t.Errorf("database impact = %+v, want %v to %v", got, q(before, QueueDatabasePool).Forecast, q(want, QueueDatabasePool).Forecast)
	}
	for _, i := range a.Impacts {
		if i.Queue == QueueOutbox {
			t.Errorf("an uncalibrated queue %s is in the impacts", i.Queue)
		}
	}
}

func TestAdmitDoesNotMutateItsInputs(t *testing.T) {
	base, delta := vol(230, 10, 12), load(6000)
	Admit(base, delta, fullCosts(), deployment(), nil, PlanLimit{MaxSystems: 1})
	if base.SystemsByType["video_conference"] != 230 || len(base.Polls) != 1 || len(delta.Polls) != 1 {
		t.Error("inputs mutated")
	}
}

func TestPlanLimitEmpty(t *testing.T) {
	if !(PlanLimit{}).Empty() || !(PlanLimit{MaxUtilization: map[Queue]float64{}}).Empty() {
		t.Error("zero limit not empty")
	}
	if (PlanLimit{MaxSystems: 1}).Empty() || (PlanLimit{MaxUtilization: map[Queue]float64{QueueIngest: 0.5}}).Empty() {
		t.Error("set limit reads empty")
	}
}

func TestDeltas(t *testing.T) {
	if d := SystemDelta("class"); d.SystemsByType["class"] != 1 || len(d.Polls) != 0 {
		t.Errorf("system delta = %+v", d)
	}
	d := DriverDelta("snmp-switch", []TaskCadence{{Task: "status", Samples: 12, EverySeconds: 30}, {Task: "off", Samples: 0, EverySeconds: 30}, {Task: "never", Samples: 3}})
	if len(d.Polls) != 1 || d.Polls[0].SamplesPerPoll != 12 || !near(d.Polls[0].PollsPerSecond, 1.0/30) {
		t.Errorf("driver delta = %+v, want the one task with a cadence at 12 samples a poll", d)
	}
	if s, ok := d.Polls[0].SamplesPerSecond(); !ok || !near(s, 0.4) {
		t.Errorf("samples a second = %v, %v", s, ok)
	}
}

func TestBindDeltaLoadsTheCalcTick(t *testing.T) {
	base := vol(230, 10, 12)
	a := Admit(base, BindDelta(200), fullCosts(), deployment(), nil, PlanLimit{})
	// 200 rules at 10 ms every 30 s load the pipeline's workers and their
	// CPU. The pipeline's own forecast is hidden until proven (#3613), so the
	// write reports the CPU alone.
	if len(a.Impacts) != 1 || a.Impacts[0].Queue != QueueServerCPU || a.Impacts[0].After <= a.Impacts[0].Before {
		t.Errorf("impacts = %+v, want the CPU alone, up", a.Impacts)
	}
	if got := Admit(base, BindDelta(-3), fullCosts(), deployment(), nil, PlanLimit{}); len(got.Impacts) != 0 {
		t.Errorf("a negative bind moved %+v", got.Impacts)
	}
}

func TestSystemsDeltaCountsEachType(t *testing.T) {
	d := SystemsDelta("class", "class", "board", "")
	if d.SystemsByType["class"] != 2 || d.SystemsByType["board"] != 1 || d.SystemsByType[""] != 1 {
		t.Errorf("delta = %+v", d.SystemsByType)
	}
}

func TestDriverDeltaCarriesALowerBound(t *testing.T) {
	d := DriverDelta("sw", []TaskCadence{{Task: "ports", Samples: 1, EverySeconds: 30, LowerBound: true}, {Task: "up", Samples: 2, EverySeconds: 30}})
	if !d.LowerBound {
		t.Error("a table poll counted at its declared emits is not marked a lower bound")
	}
	if DriverDelta("sw", []TaskCadence{{Task: "up", Samples: 2, EverySeconds: 30}}).LowerBound {
		t.Error("a scalar poll is marked a lower bound")
	}
	a := Admit(vol(230, 10, 12), AddVolumes(d, load(6000)), fullCosts(), deployment(), nil, PlanLimit{})
	if !a.LowerBound {
		t.Error("the verdict does not carry the delta's lower bound")
	}
	if Admit(vol(230, 10, 12), load(6000), fullCosts(), deployment(), nil, PlanLimit{}).LowerBound {
		t.Error("an exact delta is read as a lower bound")
	}
}

func TestScaleDeltaMultipliesPolls(t *testing.T) {
	d := ScaleDelta(DriverDelta("sw", []TaskCadence{{Task: "up", Samples: 2, EverySeconds: 30}}), 5)
	if got, _ := d.Polls[0].SamplesPerSecond(); !near(got, 5*2/30.0) {
		t.Errorf("scaled samples a second = %v", got)
	}
	if len(ScaleDelta(DriverDelta("sw", []TaskCadence{{Task: "up", Samples: 2, EverySeconds: 30}}), 0).Polls) != 0 {
		t.Error("zero components still add polls")
	}
}

// The evaluation queue's forecast is hidden (#3613), so a write neither warns
// on it nor is refused by a utilization limit on it; the system count limit
// and every other queue's forecast stand.
func TestAdmitIgnoresTheHiddenEvaluationForecast(t *testing.T) {
	limit := PlanLimit{MaxUtilization: map[Queue]float64{QueueEvaluation: 0.01}, MaxSystems: 3100}
	a := Admit(benchVolume(3000), benchVolume(8000), unitCosts(), planDep(), nil, limit)
	for _, w := range a.Warnings {
		if w.Queue == QueueEvaluation {
			t.Errorf("warned on the hidden evaluation forecast: %+v", w)
		}
	}
	for _, i := range a.Impacts {
		if i.Queue == QueueEvaluation {
			t.Errorf("reported the hidden evaluation forecast as an impact: %+v", i)
		}
	}
	if a.Refusal == nil || a.Refusal.Reason != RefusedSystems {
		t.Fatalf("refusal = %+v, want the system count limit, not the evaluation queue's", a.Refusal)
	}
	b := Admit(benchVolume(3000), benchVolume(8000), unitCosts(), planDep(), nil, PlanLimit{MaxUtilization: map[Queue]float64{QueueEvaluation: 0.01}})
	if b.Refusal != nil {
		t.Errorf("refused on the hidden evaluation forecast: %+v", *b.Refusal)
	}
}
