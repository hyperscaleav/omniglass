package capacity

import (
	"math"
	"reflect"
	"strings"
	"testing"
)

var host = HostClass{Name: "8 cores", Cores: 8, RAMBytes: 16 << 30, Storage: "nvme"}

func op(kind string, millicores float64) OperationCost {
	return OperationCost{Kind: kind, Millicores: millicores, WallMs: millicores, State: Calibrated, Host: host}
}

func fullCosts() SizingCosts {
	return SizingCosts{
		UnitCosts: UnitCosts{
			Operations: []OperationCost{
				op("ingest", 0.2), op("evaluation:threshold", 0.4), op("evaluation:window", 0.6),
				op("calc_tick", 10), op("poll", 5),
			},
			Entities: []EntityCost{
				{Entity: "binding", RAMBytes: 2000, State: Calibrated, Host: host},
				{Entity: "fingerprint", RAMBytes: 100, State: Calibrated, Host: host},
				{Entity: "driver_task/http/30s", RAMBytes: 6000, State: Calibrated, Host: host},
				{Entity: "driver_task/snmp/30s", RAMBytes: 4000, State: Calibrated, Host: host},
			},
			Retention: []RetentionCost{
				{Kind: LaneMetric, BytesPerDay: 40, State: Calibrated, Host: host},
				{Kind: LaneProperty, BytesPerDay: 2, State: Calibrated, Host: host},
				{Kind: LaneTrend, BytesPerDay: 1, State: Calibrated, Host: host},
				{Kind: "database_growth_per_system/corporate-300", BytesPerDay: 9e6, State: Calibrated, Host: host},
			},
		},
		Database: DatabaseCosts{EvaluationDBMs: 0.5, LandingDBMs: 0.05, State: Calibrated},
		Base:     map[string]RoleBase{RoleServer: {RAMBytes: 256 << 20}, RoleDatabase: {RAMBytes: 1 << 30, DiskBytes: 1 << 30}, RoleOutpost: {RAMBytes: 64 << 20}},
	}
}

func deployment() Deployment {
	d := DefaultDeployment()
	d.EvaluatorConcurrency = 8
	d.CalcRulesPerSystem = 5
	return d
}

// vol is `components` poll instances per system at the 30 s cadence.
func vol(systems, components int, samplesPerPoll float64) Volume {
	return Volume{
		SystemsByType: map[string]int{"video_conference": systems},
		Standards:     3,
		Polls: []PollVolume{{Driver: "d", Task: "t", SamplesPerPoll: samplesPerPoll,
			PollsPerSecond: PollsAtCadence(systems*components, ProductionPollSeconds), State: PollObserved}},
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
	v, c, d := vol(230, 10, 12), fullCosts(), deployment()
	a, b := Model(v, c, d, nil), Model(v, c, d, nil)
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("same inputs gave different results")
	}
	if v.SystemsByType["video_conference"] != 230 {
		t.Fatal("input mutated")
	}
}

func TestDefaultDeployment(t *testing.T) {
	d := DefaultDeployment()
	if d.IngestSlots != 4 || d.DatabasePoolMax != 4 || d.RetentionDaysByLane[LaneMetric] != 14 ||
		d.RetentionDaysByLane[LaneProperty] != 90 || d.RetentionDaysByLane[LaneTrend] != 730 || d.CoresByRole[RoleDatabase] != 8 {
		t.Errorf("defaults = %+v", d)
	}
	if d.EvaluatorConcurrency != 0 || d.OutboxWorkers != 0 {
		t.Error("unknown settings must stay unset")
	}
}

func TestModelUtilizationArithmetic(t *testing.T) {
	// 2300 instances x 12 samples / 30 s = 920 samples/s.
	f := Model(vol(230, 10, 12), fullCosts(), deployment(), nil)
	const samples = 920.0
	cases := []struct {
		queue Queue
		want  float64
	}{
		{QueueIngest, samples * 0.0002 / 4},     // 4 ingest slots
		// 8 evaluators, mean 0.5 ms, and the calc tick on the same workers
		// (counted every sample, it is its own load)
		{QueueEvaluation, samples*0.0005/8 + 230*5/30.0*0.010/8},
		{QueueCalcTick, 230 * 5 / 30.0 * 0.010 / 8},
		{QueueDatabasePool, samples * (0.05 + 0.5) / 1000 / 4}, // db cores 8, pool 4: pool binds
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

func TestOutboxNotForecast(t *testing.T) {
	f := Model(vol(230, 10, 12), fullCosts(), deployment(), nil)
	if r := q(f, QueueOutbox); r.Calibrated || r.Forecast != 0 {
		t.Errorf("outbox = %+v", r)
	}
	if !contains(f.NotYetCalibrated, "outbox") {
		t.Errorf("not yet calibrated = %v", f.NotYetCalibrated)
	}
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

func TestDatabaseWorkersAreMinOfCoresAndPool(t *testing.T) {
	d := deployment()
	d.DatabasePoolMax, d.CoresByRole[RoleDatabase] = 20, 2
	f := Model(vol(230, 10, 12), fullCosts(), d, nil)
	if want := 920 * 0.55 / 1000 / 2; !near(q(f, QueueDatabasePool).Forecast, want) {
		t.Errorf("cores bind: %v want %v", q(f, QueueDatabasePool).Forecast, want)
	}
}

func TestModelBottleneckAndAction(t *testing.T) {
	d := deployment()
	d.DatabasePoolMax, d.CoresByRole[RoleDatabase] = 1, 1
	hot := Model(vol(230, 10, 12), fullCosts(), d, nil) // 0.506 db seconds/s on one worker
	if hot.Bottleneck != QueueDatabasePool || !q(hot, QueueDatabasePool).Bottleneck {
		t.Fatalf("bottleneck = %q", hot.Bottleneck)
	}
	if !near(hot.EvaluationsPerSecondCeiling, 920/q(hot, QueueDatabasePool).Forecast) {
		t.Errorf("upper bound = %v", hot.EvaluationsPerSecondCeiling)
	}
	sat := Model(vol(230, 10, 40), fullCosts(), d, nil)
	if a := q(sat, QueueDatabasePool).Action; a != ScaleUp {
		t.Errorf("action = %q, want scale_up", a)
	}
	if a := q(hot, QueueDatabasePool).Action; a != ScaleNone {
		t.Errorf("0.5 forecast action = %q", a)
	}
	n := 0
	for _, r := range sat.Queues {
		if r.Bottleneck {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d bottlenecks", n)
	}
}

func TestModelCalibrationScalesToLive(t *testing.T) {
	base := Model(vol(230, 10, 12), fullCosts(), deployment(), nil)
	scaled := Model(vol(230, 10, 12), fullCosts(), deployment(), map[Queue]float64{QueueIngest: 3, QueueDatabasePool: 2})
	if !near(q(scaled, QueueIngest).Forecast, 3*q(base, QueueIngest).Forecast) ||
		!near(q(scaled, QueueDatabasePool).Forecast, 2*q(base, QueueDatabasePool).Forecast) {
		t.Error("not scaled")
	}
	if !near(q(scaled, QueueEvaluation).Forecast, q(base, QueueEvaluation).Forecast) {
		t.Error("an unrelated queue changed")
	}
	bad := Model(vol(230, 10, 12), fullCosts(), deployment(), map[Queue]float64{QueueIngest: -2, QueueEvaluation: math.NaN()})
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
	if w.String() == "" || Ceiling(200, QueueIngest, 0.4, 0, false).String() == "" {
		t.Error("empty string")
	}
}

func TestModelNeverPolled(t *testing.T) {
	v := vol(10, 10, 12)
	v.Polls = append(v.Polls, PollVolume{Driver: "z", Task: "late", PollsPerSecond: 50, State: PollNeverPolled})
	f := Model(v, fullCosts(), deployment(), nil)
	base := Model(vol(10, 10, 12), fullCosts(), deployment(), nil)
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
	c.Database.State = Missing
	delete(c.Base, RoleServer)
	f := Model(vol(230, 10, 12), c, deployment(), nil)
	for _, n := range []Queue{QueueIngest, QueueDatabasePool} {
		if r := q(f, n); r.Calibrated || r.Forecast != 0 {
			t.Errorf("%s = %+v", n, r)
		}
	}
	for _, n := range []string{"ingest", "database_pool", "server:ram:binding", "server:base"} {
		if !contains(f.NotYetCalibrated, n) {
			t.Errorf("%q not listed: %v", n, f.NotYetCalibrated)
		}
	}
	if f.Bottleneck == QueueIngest || f.Bottleneck == QueueDatabasePool {
		t.Errorf("uncalibrated bottleneck %q", f.Bottleneck)
	}
	empty := Model(vol(230, 10, 12), SizingCosts{}, Deployment{}, nil)
	if empty.Bottleneck != "" || empty.EvaluationsPerSecondCeiling != 0 || len(empty.NotYetCalibrated) < 8 {
		t.Errorf("empty: %+v", empty)
	}
}

func TestUnsetDeploymentSettingsAreNotGuessed(t *testing.T) {
	f := Model(vol(230, 10, 12), fullCosts(), DefaultDeployment(), nil)
	for _, n := range []Queue{QueueEvaluation, QueueCalcTick} {
		if r := q(f, n); r.Calibrated {
			t.Errorf("%s forecast without evaluator concurrency / calc rules: %+v", n, r)
		}
	}
}

func TestWhatIfEqualsModelOnSum(t *testing.T) {
	a, d, c, dep := vol(100, 10, 12), vol(130, 10, 4), fullCosts(), deployment()
	cal := map[Queue]float64{QueueEvaluation: 1.5}
	if got, want := WhatIf(a, d, c, dep, cal), Model(AddVolumes(a, d), c, dep, cal); !reflect.DeepEqual(got, want) {
		t.Fatalf("WhatIf != Model(sum)")
	}
	if len(a.Polls) != 1 || a.SystemsByType["video_conference"] != 100 || a.Standards != 3 {
		t.Error("inputs mutated")
	}
	if sum := AddVolumes(a, d); sum.SystemsByType["video_conference"] != 230 || sum.Standards != 6 || len(sum.Polls) != 2 {
		t.Errorf("sum = %+v", sum)
	}
}

// Assumption stated in the name: a corporate shape of about 10 components per
// system, 12 samples per poll, polled every 30 s, 3 standards, 5 calc rules
// per system, on the default deployment with 8 evaluators.
func TestSizing230SystemsTenComponentsTwelveSamples30s(t *testing.T) {
	f := Model(vol(230, 10, 12), fullCosts(), deployment(), nil)
	byRole := map[string]RoleSize{}
	for _, r := range f.Roles {
		byRole[r.Role] = r
	}
	// bindings = 690; RAM = base 256 MiB + 690 x (2000 + 100) B.
	if got, want := byRole[RoleServer].RAMBytes, int64(256<<20)+690*2100; got != want {
		t.Errorf("server RAM = %d, want %d", got, want)
	}
	// server busy = 920 x (0.0002 + 0.0005) + 38.3 x 0.010 = 1.027 cores -> /0.7 -> 2.
	if byRole[RoleServer].Cores != 2 {
		t.Errorf("server cores = %d", byRole[RoleServer].Cores)
	}
	// db busy = 920 x 0.55 ms = 0.506 cores -> 1.
	if byRole[RoleDatabase].Cores != 1 {
		t.Errorf("database cores = %d", byRole[RoleDatabase].Cores)
	}
	// disk = base 1 GiB + 920/s x 86400 x (40 B x 14 days + 2 B x 90 days
	// + 1 B x 730 days); the whole-fleet growth row is no lane's and not read.
	if want := int64(1<<30) + 920*86400*(40*14+2*90+1*730); byRole[RoleDatabase].DiskBytes != want {
		t.Errorf("database disk = %d, want %d", byRole[RoleDatabase].DiskBytes, want)
	}
	// outpost RAM = base 64 MiB + 2300 tasks (76.7 polls/s x 30 s) x the mean
	// driver task, 5000 B.
	if want := int64(64<<20) + 2300*5000; byRole[RoleOutpost].RAMBytes != want {
		t.Errorf("outpost RAM = %d, want %d", byRole[RoleOutpost].RAMBytes, want)
	}
	if byRole[RoleOutpost].Cores != 1 || len(f.Roles) != 3 {
		t.Errorf("roles = %+v", f.Roles)
	}
	if again := Model(vol(230, 10, 12), fullCosts(), deployment(), nil); !reflect.DeepEqual(f, again) {
		t.Error("sizing not stable")
	}
	t.Logf("queues=%+v roles=%+v bottleneck=%s upper=%.0f/s", f.Queues, f.Roles, f.Bottleneck, f.EvaluationsPerSecondCeiling)
}

// A row priced for one window class refines its kind's whole-evaluation row;
// it is not a second price for the kind, so the model's mean ignores it.
func TestWindowClassRowIsNotASecondPrice(t *testing.T) {
	t.Parallel()
	base := fullCosts()
	withClass := fullCosts()
	long := op("evaluation:threshold", 400)
	long.WindowClass = "long"
	withClass.Operations = append(withClass.Operations, long)
	a := Model(vol(230, 10, 12), base, deployment(), nil)
	b := Model(vol(230, 10, 12), withClass, deployment(), nil)
	if !reflect.DeepEqual(a, b) {
		t.Errorf("a window class row moved the forecast:\n%+v\n%+v", a, b)
	}
}

func roleOf(f Forecast, role string) RoleSize {
	for _, r := range f.Roles {
		if r.Role == role {
			return r
		}
	}
	return RoleSize{}
}

// Each figure says whether it is a measurement: the per-entity figures
// (server memory, database disk) and cores calibrated with their costs, a
// figure the role never needs not used, and a missing cost not yet calibrated.
func TestRoleFigureStates(t *testing.T) {
	f := Model(vol(230, 10, 12), fullCosts(), deployment(), nil)
	want := map[string][3]FigureState{
		RoleServer:   {FigureCalibrated, FigureCalibrated, FigureNotUsed},
		RoleDatabase: {FigureCalibrated, FigureCalibrated, FigureCalibrated},
		RoleOutpost:  {FigureCalibrated, FigureCalibrated, FigureNotUsed},
	}
	for role, w := range want {
		r := roleOf(f, role)
		if got := [3]FigureState{r.CoresState, r.RAMState, r.DiskState}; got != w {
			t.Errorf("%s states = %v, want %v", role, got, w)
		}
	}

	c := fullCosts()
	c.Operations[0].State = Missing // ingest: server cores lean on it
	c.Operations[0].Millicores = 0
	c.Entities[0].State = Missing // server memory
	c.Database.State = Missing    // database cores
	delete(c.Base, RoleOutpost)   // outpost base: every outpost figure
	g := Model(vol(230, 10, 12), c, deployment(), nil)
	if r := roleOf(g, RoleServer); r.CoresState != FigureNotYetCalibrated || r.RAMState != FigureNotYetCalibrated || r.DiskState != FigureNotUsed {
		t.Errorf("server = %+v", r)
	}
	if r := roleOf(g, RoleDatabase); r.CoresState != FigureNotYetCalibrated || r.DiskState != FigureCalibrated {
		t.Errorf("database = %+v", r)
	}
	if r := roleOf(g, RoleOutpost); r.RAMState != FigureNotYetCalibrated || r.DiskState != FigureNotYetCalibrated {
		t.Errorf("outpost = %+v", r)
	}
}

// Every lane the deployment keeps rows in is priced: one without a measured
// row leaves the database's disk not yet calibrated and is named, and a lane
// kept for no days needs none.
func TestDiskNeedsEveryLaneKept(t *testing.T) {
	c := fullCosts()
	c.Retention = c.Retention[:1] // the metric lane alone
	f := Model(vol(230, 10, 12), c, deployment(), nil)
	if r := roleOf(f, RoleDatabase); r.DiskState != FigureNotYetCalibrated {
		t.Errorf("database disk %s with the property and trend lanes unpriced", r.DiskState)
	}
	for _, n := range []string{"database:disk:property", "database:disk:trend"} {
		if !contains(f.NotYetCalibrated, n) {
			t.Errorf("%q not listed: %v", n, f.NotYetCalibrated)
		}
	}
	d := deployment()
	d.RetentionDaysByLane = map[string]int{LaneMetric: 14, LaneProperty: 0, LaneTrend: 0}
	g := Model(vol(230, 10, 12), c, d, nil)
	if r := roleOf(g, RoleDatabase); r.DiskState != FigureCalibrated || r.DiskBytes != int64(1<<30)+40*920*86400*14 {
		t.Errorf("database disk with the metric lane alone kept = %+v", r)
	}
}

// A driver task's memory is the outpost's, not the server's: it never leaves
// the server's memory uncalibrated, and the outpost's memory needs a measured
// task.
func TestDriverTaskMemoryIsTheOutposts(t *testing.T) {
	f := Model(vol(230, 10, 12), fullCosts(), deployment(), nil)
	for _, n := range f.NotYetCalibrated {
		if strings.Contains(n, "driver_task") {
			t.Errorf("listed %q with every driver task measured", n)
		}
	}
	c := fullCosts()
	c.Entities = c.Entities[:2]
	g := Model(vol(230, 10, 12), c, deployment(), nil)
	if r := roleOf(g, RoleServer); r.RAMState != FigureCalibrated {
		t.Errorf("server memory %s without driver task rows", r.RAMState)
	}
	if r := roleOf(g, RoleOutpost); r.RAMState != FigureNotYetCalibrated || !contains(g.NotYetCalibrated, "outpost:ram:driver_task") {
		t.Errorf("outpost = %+v, not yet calibrated %v; want its memory named missing", r, g.NotYetCalibrated)
	}
}
