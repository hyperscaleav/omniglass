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

// The database time a landed sample and an evaluation hold comes from the
// rows' db_ms: the landing row's, and the mean over the evaluation rows (one
// per kind, never a window class's row); a landed sample reads as the ingest
// queue's row, and a role's base as its row once both figures are settled.
func TestSizingFromFileReadsDatabaseTimeAndBases(t *testing.T) {
	cal := func(v float64) Figure { return Figure{Value: v, State: Calibrated, Source: "s", Run: "r"} }
	na := Figure{State: NotApplicable}
	miss := Figure{State: Missing}
	row := func(kind, class string, db Figure) OperationRow {
		return OperationRow{Kind: kind, WindowClass: class, Millicores: cal(1), Statements: cal(1), WALBytes: cal(1), IOBytes: cal(1), DBMs: db, WallMs: na}
	}
	f := UnitCostFile{Classes: []ClassCosts{{Host: HostRecord{Name: "a", Cores: 8},
		Operations: []OperationRow{
			row("component_event", "", cal(4)), row("component_event", "long", cal(100)), row("system_calc", "", cal(2)),
			row(SampleLandingKind, "", cal(0.1)), row(CalcTickKind, "", cal(3)),
		},
		Bases: []BaseRow{
			{Role: RoleServer, RAMBytes: cal(50 << 20), DiskBytes: na},
			{Role: RoleDatabase, RAMBytes: cal(4 << 30), DiskBytes: cal(2 << 30)},
			{Role: RoleOutpost, RAMBytes: miss, DiskBytes: miss},
		}}}}
	got := SizingFromFile(f)
	if got.Database.State != Calibrated || got.Database.LandingDBMs != 0.1 || got.Database.EvaluationDBMs != 3 {
		t.Errorf("database costs = %+v, want landing 0.1 ms and evaluation the mean of 4 and 2", got.Database)
	}
	kinds := map[string]bool{}
	for _, o := range got.Operations {
		kinds[o.Kind] = true
	}
	if !kinds[string(QueueIngest)] || !kinds[CalcTickKind] || kinds[SampleLandingKind] {
		t.Errorf("operations %v, want the landing read as ingest and the calc tick as itself", kinds)
	}
	if b, ok := got.Base[RoleServer]; !ok || b.RAMBytes != 50<<20 || b.DiskBytes != 0 {
		t.Errorf("server base = %+v, %v", b, ok)
	}
	if b := got.Base[RoleDatabase]; b.RAMBytes != 4<<30 || b.DiskBytes != 2<<30 {
		t.Errorf("database base = %+v", b)
	}
	if _, ok := got.Base[RoleOutpost]; ok {
		t.Error("an outpost base with missing figures was read")
	}

	f.Classes[0].Operations[3].DBMs = miss
	if got := SizingFromFile(f); got.Database.State != Missing {
		t.Errorf("database costs with no landing time = %+v, want missing", got.Database)
	}
}

// The reference stands in for the live ceiling, so it is in the unit of the
// queue the ceiling is read at: samples a second when ingest fills first.
func TestCeilingReferenceIsInTheBottleneckQueuesOwnUnit(t *testing.T) {
	d := deployment()
	d.IngestSlots = 1
	// With no evaluation cost the evaluation queue is not forecast, so the
	// reference is shown (it is left out while that forecast is hidden).
	costs := fullCosts()
	costs.UnitCosts.Operations = []OperationCost{op("ingest", 0.2), op("calc_tick", 10), op("poll", 5)}
	costs.Database.State = "" // the database pool is also hidden while calibrated
	// A measured rate: far fewer evaluations than samples, as on a fleet.
	volume := vol(230, 10, 12)
	volume.Rates = EvaluationRates{PerSystem: 0.4, From: EvaluationsMeasured}
	v := BuildView(nil, volume, costs, d)
	if v.Bottleneck != QueueIngest {
		t.Fatalf("bottleneck = %q, want ingest", v.Bottleneck)
	}
	f := Model(volume, costs, d, nil)
	const samples = 920.0 // 230 systems x 10 components x 12 samples every 30 s
	if want := samples / q(f, QueueIngest).Forecast; !near(v.Ceiling.Reference, want) {
		t.Errorf("reference = %v, want %v samples a second (not evaluations)", v.Ceiling.Reference, want)
	}
	if v.Ceiling.ReferenceUnit != "samples" {
		t.Errorf("reference unit = %q, want samples", v.Ceiling.ReferenceUnit)
	}
}

func TestQueueUnitNamesEachQueuesArrival(t *testing.T) {
	for q, want := range map[Queue]string{
		QueueIngest: "samples", QueueEvaluation: "evaluations",
		QueueCalcTick: "calc evaluations", QueueDatabasePool: "database seconds",
	} {
		if got := QueueUnit(q); got != want {
			t.Errorf("QueueUnit(%s) = %q, want %q", q, got, want)
		}
	}
}

// Every queue the model forecasts can be the bottleneck, so each names what its
// arrival counts; a reference with no unit would be read as evaluations again.
func TestEveryForecastQueueNamesItsUnit(t *testing.T) {
	volume := vol(230, 10, 12)
	volume.Rates = EvaluationRates{PerSystem: 0.4, From: EvaluationsMeasured}
	f := Model(volume, fullCosts(), deployment(), nil)
	for _, qq := range f.Queues {
		if QueueUnit(qq.Queue) == "" {
			t.Errorf("QueueUnit(%s) is empty, want what its arrival counts", qq.Queue)
		}
	}
}

// The priced range lands on the evaluation queue alone, and changes nothing
// else: the gate (Proven) still decides whether a reader sees it.
func TestTheRangeLandsOnTheEvaluationQueue(t *testing.T) {
	v := BuildView(nil, vol(100, 10, 5), fullCosts(), deployment())
	before := vq(v, QueueEvaluation)
	got := WithEvaluationRange(v, EvaluationRange{LowBusy: 0.2, HighBusy: 0.5})
	ev := vq(got, QueueEvaluation)
	if !ev.HasRange || ev.ForecastLow != 0.2 || ev.ForecastHigh != 0.5 {
		t.Errorf("evaluation = %+v, want the range 0.2..0.5", ev)
	}
	if ev.Forecast != before.Forecast || ev.Withheld != before.Withheld {
		t.Errorf("the range moved the forecast or the gate: %+v, was %+v", ev, before)
	}
	for _, q := range got.Queues {
		if q.Queue != QueueEvaluation && q.HasRange {
			t.Errorf("%s carries the range", q.Queue)
		}
	}
	if vq(v, QueueEvaluation).HasRange {
		t.Error("the range changed the view it was given")
	}
}
