package capacity

import (
	"math"
	"reflect"
	"testing"
)

var host = HostClass{Name: "4 cores", Cores: 4, RAMBytes: 8 << 30, Storage: "nvme"}

func op(kind string, millicores, statements float64) OperationCost {
	return OperationCost{Kind: kind, Millicores: millicores, Statements: statements, State: Calibrated, Host: host}
}

func fullCosts() UnitCosts {
	return UnitCosts{
		Operations: []OperationCost{
			op("ingest", 0.2, 1), op("evaluation:threshold", 0.4, 2), op("evaluation:window", 0.6, 3),
			op("calc_tick", 10, 0), op("outbox", 0.1, 1), op("database_pool", 1, 0), op("poll", 5, 0),
		},
		Entities:  []EntityCost{{Entity: "binding", RAMBytes: 2000, State: Calibrated, Host: host}},
		Retention: []RetentionCost{{Kind: "sample", BytesPerDay: 40, State: Calibrated, Host: host}},
	}
}

func vol(systems int, samplesPerPoll, pollsPerSec float64) Volume {
	return Volume{
		SystemsByType: map[string]int{"video_conference": systems},
		Standards:     3,
		Polls:         []PollVolume{{Driver: "d", Task: "t", SamplesPerPoll: samplesPerPoll, PollsPerSecond: pollsPerSec, State: PollObserved}},
	}
}

func q(f Forecast, name Queue) QueueResult {
	for _, r := range f.Queues {
		if r.Queue == name {
			return r
		}
	}
	panic("queue missing " + string(name))
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestModelDeterministic(t *testing.T) {
	v, c := vol(230, 10, 100), fullCosts()
	a, b := Model(v, c, nil), Model(v, c, nil)
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("same inputs gave different results:\n%+v\n%+v", a, b)
	}
	if v.SystemsByType["video_conference"] != 230 {
		t.Fatal("input mutated")
	}
}

func TestModelUtilizationArithmetic(t *testing.T) {
	// 10 samples x 100 polls/s = 1000 samples/s.
	f := Model(vol(230, 10, 100), fullCosts(), nil)
	cases := []struct {
		queue Queue
		want  float64
	}{
		{QueueIngest, 1000 * 0.0002 / 4},
		{QueueEvaluation, 1000 * 0.0005 / 4}, // mean of 0.4 and 0.6 millicores
		{QueueCalcTick, 230.0 / 30 * 0.010 / 4},
		{QueueOutbox, 1000 * 0.0001 / 4},
		{QueueDatabasePool, 1000 * (1 + 2.5) * 0.001 / 4},
	}
	for _, c := range cases {
		if got := q(f, c.queue).Forecast; !near(got, c.want) {
			t.Errorf("%s forecast = %v, want %v", c.queue, got, c.want)
		}
	}
	if f.EvaluationsLabel != UpperBoundLabel {
		t.Errorf("label = %q", f.EvaluationsLabel)
	}
}

func TestModelBottleneckAndAction(t *testing.T) {
	f := Model(vol(230, 10, 100), fullCosts(), nil)
	if f.Bottleneck != QueueDatabasePool || !q(f, QueueDatabasePool).Bottleneck {
		t.Fatalf("bottleneck = %q", f.Bottleneck)
	}
	if !near(f.EvaluationsPerSecondUpperBound, 1000/q(f, QueueDatabasePool).Forecast) {
		t.Errorf("upper bound = %v", f.EvaluationsPerSecondUpperBound)
	}
	if a := q(f, QueueDatabasePool).Action; a != ScaleUp {
		t.Errorf("0.875 pool action = %q, want scale_up", a)
	}
	if a := q(Model(vol(230, 10, 50), fullCosts(), nil), QueueDatabasePool).Action; a != ScaleNone {
		t.Errorf("headroom queue action = %q", a)
	}
	hot := Model(vol(230, 10, 5000), fullCosts(), nil) // 50k samples/s saturates the pool
	if a := q(hot, QueueDatabasePool).Action; a != ScaleUp {
		t.Errorf("database pool action = %q, want scale_up", a)
	}
	if a := q(hot, QueueEvaluation).Action; a != ScaleNone && a != ScaleOut {
		t.Errorf("evaluation action = %q", a)
	}
	n := 0
	for _, r := range hot.Queues {
		if r.Bottleneck {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d bottlenecks", n)
	}
}

func TestModelCalibrationScalesToLive(t *testing.T) {
	base := Model(vol(230, 10, 100), fullCosts(), nil)
	scaled := Model(vol(230, 10, 100), fullCosts(), map[Queue]float64{QueueIngest: 3})
	if !near(q(scaled, QueueIngest).Forecast, 3*q(base, QueueIngest).Forecast) {
		t.Errorf("ingest not scaled: %v vs %v", q(scaled, QueueIngest).Forecast, q(base, QueueIngest).Forecast)
	}
	if !near(q(scaled, QueueOutbox).Forecast, q(base, QueueOutbox).Forecast) {
		t.Error("an unrelated queue changed")
	}
	bad := Model(vol(230, 10, 100), fullCosts(), map[Queue]float64{QueueIngest: -2, QueueOutbox: math.NaN()})
	if !reflect.DeepEqual(bad.Queues, base.Queues) {
		t.Error("invalid factors must be ignored")
	}
}

func TestCalibration(t *testing.T) {
	cases := []struct {
		name   string
		live   QueueReading
		cal    float64
		want   float64
		wantOK bool
	}{
		{"above floor", QueueReading{Queue: QueueIngest, ArrivalPerSecond: 100, ServiceSeconds: 0.004, Workers: 2}, 0.002, 2, true},
		{"at floor", QueueReading{Queue: QueueIngest, ArrivalPerSecond: 50, ServiceSeconds: 0.004, Workers: 2}, 0.002, 2, true},
		{"below floor", QueueReading{Queue: QueueIngest, ArrivalPerSecond: 10, ServiceSeconds: 0.004, Workers: 2}, 0.002, 0, false},
		{"no calibrated cost", QueueReading{Queue: QueueIngest, ArrivalPerSecond: 100, ServiceSeconds: 0.004, Workers: 2}, 0, 0, false},
		{"idle", QueueReading{Queue: QueueIngest}, 0.002, 0, false},
	}
	for _, c := range cases {
		got, ok := Calibration(c.live, c.cal)
		if ok != c.wantOK || !near(got, c.want) {
			t.Errorf("%s: got %v,%v want %v,%v", c.name, got, ok, c.want, c.wantOK)
		}
	}
}

func TestCeiling(t *testing.T) {
	c := Ceiling(200, QueueEvaluation, 0.4, 999, true)
	if c.Withheld || !near(c.RatePerSecond, 500) || c.Bottleneck != QueueEvaluation || c.HasReference {
		t.Errorf("live ceiling wrong: %+v", c)
	}
	w := Ceiling(20, QueueEvaluation, 0.05, 999, true)
	if !w.Withheld || w.Message != "not enough load to estimate" || !w.HasReference || w.Reference != 999 || w.ReferenceLabel != CalibratedReferenceLabel || w.RatePerSecond != 0 {
		t.Errorf("withheld ceiling wrong: %+v", w)
	}
	if n := Ceiling(0, QueueIngest, 0.5, 0, false); !n.Withheld || n.HasReference {
		t.Errorf("zero rate: %+v", n)
	}
	if e := Ceiling(100, QueueIngest, 0.10, 0, false); e.Withheld {
		t.Error("exactly at the floor is enough")
	}
	if s := w.String(); s == "" || Ceiling(200, QueueIngest, 0.4, 0, false).String() == "" {
		t.Error("empty string")
	}
}

func TestModelNeverPolled(t *testing.T) {
	v := vol(10, 10, 100)
	v.Polls = append(v.Polls, PollVolume{Driver: "z", Task: "late", PollsPerSecond: 50, State: PollNeverPolled})
	f := Model(v, fullCosts(), nil)
	base := Model(vol(10, 10, 100), fullCosts(), nil)
	if !reflect.DeepEqual(f.Queues, base.Queues) {
		t.Error("never-polled task must contribute zero")
	}
	if !reflect.DeepEqual(f.NotForecastYet, []string{"z/late"}) {
		t.Errorf("not forecast yet = %v", f.NotForecastYet)
	}
}

func TestModelMissingCosts(t *testing.T) {
	c := fullCosts()
	c.Operations[0].State = Missing // ingest
	c.Operations[0].Millicores = 0
	c.Entities[0].State = Missing
	f := Model(vol(230, 10, 100), c, nil)
	r := q(f, QueueIngest)
	if r.Calibrated || r.Forecast != 0 {
		t.Errorf("ingest = %+v", r)
	}
	want := map[string]bool{"ingest": true, "server:ram": true}
	for _, n := range f.NotYetCalibrated {
		delete(want, n)
	}
	if len(want) != 0 {
		t.Errorf("not yet calibrated = %v", f.NotYetCalibrated)
	}
	if f.Bottleneck == QueueIngest {
		t.Error("an uncalibrated queue cannot be the bottleneck")
	}
	empty := Model(vol(230, 10, 100), UnitCosts{}, nil)
	if empty.Bottleneck != "" || empty.EvaluationsPerSecondUpperBound != 0 || len(empty.NotYetCalibrated) < 5 {
		t.Errorf("empty costs: %+v", empty)
	}
}

func TestWhatIfEqualsModelOnSum(t *testing.T) {
	a, d, c := vol(100, 10, 50), vol(130, 4, 25), fullCosts()
	cal := map[Queue]float64{QueueEvaluation: 1.5}
	got := WhatIf(a, d, c, cal)
	want := Model(AddVolumes(a, d), c, cal)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("WhatIf != Model(sum)")
	}
	if len(a.Polls) != 1 || a.SystemsByType["video_conference"] != 100 || a.Standards != 3 {
		t.Error("inputs mutated")
	}
	if sum := AddVolumes(a, d); sum.SystemsByType["video_conference"] != 230 || sum.Standards != 6 || len(sum.Polls) != 2 {
		t.Errorf("sum = %+v", sum)
	}
}

func TestSizingExample230Systems(t *testing.T) {
	f := Model(vol(230, 10, 100), fullCosts(), nil)
	byRole := map[string]RoleSize{}
	for _, r := range f.Roles {
		byRole[r.Role] = r
	}
	// bindings = 230 x 3 = 690; RAM = 512 MiB + 690 x 2000 B.
	if got, want := byRole[RoleServer].RAMBytes, int64(512<<20)+690*2000; got != want {
		t.Errorf("server RAM = %d, want %d", got, want)
	}
	// server busy cores = 0.2 + 0.5 + 0.0767 + 0.1 = 0.877 -> /0.7 -> 2.
	if byRole[RoleServer].Cores != 2 {
		t.Errorf("server cores = %d", byRole[RoleServer].Cores)
	}
	// db busy = 3.5 cores -> 5.
	if byRole[RoleDatabase].Cores != 5 {
		t.Errorf("database cores = %d", byRole[RoleDatabase].Cores)
	}
	// disk = 10 GiB + 40 B x 1000/s x 86400 x 30.
	wantDisk := int64(10<<30) + 40*1000*86400*30
	if byRole[RoleDatabase].DiskBytes != wantDisk {
		t.Errorf("database disk = %d, want %d", byRole[RoleDatabase].DiskBytes, wantDisk)
	}
	if byRole[RoleOutpost].Cores != 1 || len(f.Roles) != 3 {
		t.Errorf("roles = %+v", f.Roles)
	}
	again := Model(vol(230, 10, 100), fullCosts(), nil)
	if !reflect.DeepEqual(f.Roles, again.Roles) {
		t.Error("sizing not stable")
	}
}
