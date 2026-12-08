package capacity

import "testing"

func vq(v View, q Queue) ViewQueue {
	for _, r := range v.Queues {
		if r.Queue == q {
			return r
		}
	}
	panic("queue missing " + string(q))
}

func TestBuildViewCombinesTheEvaluationKindsAndKeepsTheirRows(t *testing.T) {
	live := []QueueReading{
		{Queue: EvaluationQueue("component_event"), ArrivalPerSecond: 100, ServiceSeconds: 0.001, Workers: 1},
		{Queue: EvaluationQueue("system_event"), ArrivalPerSecond: 100, ServiceSeconds: 0.003, Workers: 1},
	}
	v := BuildView(live, vol(100, 10, 5), fullCosts(), deployment())
	ev := vq(v, QueueEvaluation)
	if !ev.HasActual || !near(ev.Actual, 0.4) {
		t.Fatalf("evaluation actual = %v (has %v), want 0.4: 100/s x 1 ms + 100/s x 3 ms on one worker", ev.Actual, ev.HasActual)
	}
	if k := vq(v, EvaluationQueue("system_event")); !near(k.Actual, 0.3) || k.Calibrated {
		t.Fatalf("per-kind row = %+v, want actual 0.3 and no forecast", k)
	}
	if !ev.HasFactor {
		t.Fatal("evaluation above the floor with a calibrated cost reads a calibration factor")
	}
}

func TestBuildViewWithoutReadingsHasNoActualsAndListsTheUnmeasured(t *testing.T) {
	v := BuildView(nil, vol(100, 10, 5), fullCosts(), deployment())
	for _, q := range v.Queues {
		if q.HasActual || q.HasFactor {
			t.Fatalf("%s has an actual with nothing reported: %+v", q.Queue, q)
		}
	}
	if len(v.NotMeasured) != 2 || v.NotMeasured[0] != QueueWorklistPool || v.NotMeasured[1] != QueueOutpostPoll {
		t.Fatalf("not measured = %v, want the worklist and outpost poll pools", v.NotMeasured)
	}
	if v.EvaluationsLabel != UpperBoundLabel {
		t.Fatalf("label = %q, want %q", v.EvaluationsLabel, UpperBoundLabel)
	}
	if !v.Ceiling.Withheld {
		t.Fatal("no live reading: the ceiling is withheld")
	}
}

func TestBuildViewNothingCalibratedListsEveryQueue(t *testing.T) {
	v := BuildView(nil, Volume{}, SizingCosts{}, DefaultDeployment())
	if len(v.NotYetCalibrated) == 0 {
		t.Fatal("an empty cost table lists what is not yet calibrated")
	}
	for _, q := range v.Queues {
		if q.Calibrated {
			t.Fatalf("%s calibrated from an empty table", q.Queue)
		}
	}
}

func TestSizingFromFileNamesRowsAsTheModelReadsThem(t *testing.T) {
	cal := func(v float64) Figure { return Figure{Value: v, State: Calibrated, Source: "s", Run: "r"} }
	na := Figure{State: NotApplicable}
	f := UnitCostFile{Classes: []ClassCosts{
		{Host: HostRecord{Name: "a", Cores: 8}, Operations: []OperationRow{
			{Kind: "component_event", Millicores: cal(2), Statements: cal(1), WALBytes: cal(1), IOBytes: cal(1), DBMs: na, WallMs: na},
			{Kind: "action_rule", Millicores: cal(5), Statements: cal(1), WALBytes: cal(1), IOBytes: cal(1), DBMs: na, WallMs: na}}},
		{Host: HostRecord{Name: "b", Cores: 8}, Operations: []OperationRow{
			{Kind: "driver_poll/http/30s", Millicores: cal(3), Statements: na, WALBytes: na, IOBytes: na, DBMs: na, WallMs: na}}},
	}}
	got := SizingFromFile(f)
	// An action row is per action, not per evaluation: it never reads as an
	// evaluation row, whose mean prices the evaluation queue.
	if len(got.Operations) != 3 || got.Operations[0].Kind != "evaluation:component_event" || got.Operations[1].Kind != "action_rule" || got.Operations[2].Kind != "poll" {
		t.Fatalf("operations = %+v, want evaluation:component_event, action_rule and poll", got.Operations)
	}
	if got.Database.State != Missing {
		t.Fatalf("database costs = %+v, want missing", got.Database)
	}
}
