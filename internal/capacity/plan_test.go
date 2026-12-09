package capacity

import (
	"strings"
	"testing"
)

func planQueues(ingest, eval, calc, db float64) []QueueResult {
	return []QueueResult{
		{Queue: QueueIngest, Forecast: ingest, Calibrated: true},
		{Queue: QueueEvaluation, Forecast: eval, Calibrated: true},
		{Queue: QueueCalcTick, Forecast: calc, Calibrated: true},
		{Queue: QueueOutbox},
		{Queue: QueueDatabasePool, Forecast: db, Calibrated: true},
	}
}

func planDep() Deployment {
	d := DefaultDeployment()
	d.EvaluatorConcurrency = 1
	return d
}

// A load every queue holds under the target needs one server, the cores its
// load takes, and fits.
func TestPlanForUnderTheTargetIsOneServer(t *testing.T) {
	p := PlanFor(planQueues(0.2, 0.3, 0.01, 0.1), 0.5, 0.2, 0.4, planDep())
	if p.Servers != 1 || !p.Fits || len(p.Gaps) != 0 {
		t.Fatalf("plan %+v, want one server that fits", p)
	}
	if p.ServerCores != 1 || p.DatabaseCores != 1 || p.DatabasePoolPerServer != 4 {
		t.Fatalf("plan %+v, want 1 server core, 1 database core, the stock pool of 4", p)
	}
}

// The ingest splits between servers: a forecast of 1.5 needs three servers
// at 70% each, and each server's cores are its share of the ingest plus the
// whole pipeline.
func TestPlanForSplitsTheIngestBetweenServers(t *testing.T) {
	p := PlanFor(planQueues(1.5, 0.1, 0.01, 0.1), 6, 0.7, 0.1, planDep())
	if p.Servers != 3 {
		t.Fatalf("servers %d, want 3 (1.5 / 0.7 rounded up)", p.Servers)
	}
	// 6 / 3 + 0.7 = 2.7 cores busy, 2.7 / 0.7 = 3.86: 4 cores each.
	if p.ServerCores != 4 {
		t.Fatalf("server cores %d, want 4", p.ServerCores)
	}
	if !p.Fits {
		t.Fatalf("plan %+v, want it to fit", p)
	}
	for _, q := range []float64{1.5 / 3, 0.1, 0.01} {
		if q > FallbackTarget {
			t.Fatalf("a queue stays over the target at %.2f", q)
		}
	}
}

// An evaluation queue over the target is a gap, named with the workers it
// needs, never a server count: the pipeline runs on one server.
func TestPlanForEvaluationOverTheTargetIsAGap(t *testing.T) {
	p := PlanFor(planQueues(0.15, 0.955, 0.0045, 0.29), 0.2, 0.3, 1.18, planDep())
	if p.Fits || len(p.Gaps) != 1 {
		t.Fatalf("plan %+v, want one gap", p)
	}
	g := p.Gaps[0]
	if g.Queue != QueueEvaluation || g.WorkersNow != 1 || g.WorkersNeeded != 2 {
		t.Fatalf("gap %+v, want evaluation needing 2 workers of 1", g)
	}
	if !strings.Contains(g.Why, "#3218") || !strings.Contains(g.Why, "adding servers does not") || !strings.Contains(g.Why, "50%") {
		t.Fatalf("gap why %q does not say plainly that servers do not help", g.Why)
	}
	if p.Servers != 1 {
		t.Fatalf("servers %d, want 1: adding servers does not help the gap", p.Servers)
	}
}

// A gap always asks for more workers than it has, even when the forecast is
// just over the target.
func TestPlanForGapAsksForMoreWorkers(t *testing.T) {
	d := planDep()
	d.EvaluatorConcurrency = 4
	p := PlanFor(planQueues(0.1, 0.51, 0.01, 0.1), 0, 0, 0.1, d)
	if len(p.Gaps) != 1 || p.Gaps[0].WorkersNeeded != 5 || p.Gaps[0].WorkersNow != 4 {
		t.Fatalf("gaps %+v, want 5 workers of 4 (0.51 x 4 / 0.5 = 4.08)", p.Gaps)
	}
}

// The database answers its red with a host and a pool that reach its time:
// 3.5 database seconds a second needs 5 cores at 70%, and the stock pool of 4
// cannot keep 5 cores busy, so each of one server's pools opens 5.
func TestPlanForDatabaseGrowsThePoolWithTheCores(t *testing.T) {
	p := PlanFor(planQueues(0.1, 0.1, 0.01, 0.875), 0, 0, 3.5, planDep())
	if p.DatabaseCores != 5 || p.DatabasePoolPerServer != 5 {
		t.Fatalf("plan %+v, want 5 database cores and a pool of 5", p)
	}
	if u := 3.5 / float64(min(p.DatabaseCores, p.Servers*p.DatabasePoolPerServer)); u > CPUTargetUtilization {
		t.Fatalf("the database stays over the target at %.2f", u)
	}
	// With the ingest on three servers, each pool opens its share.
	p = PlanFor(planQueues(1.5, 0.1, 0.01, 0.875), 0, 0, 14, planDep())
	if p.DatabaseCores != 20 || p.DatabasePoolPerServer != 7 {
		t.Fatalf("plan %+v, want 20 database cores and pools of 7 on 3 servers", p)
	}
}

// A queue with no calibrated cost is not sized from: the database's cores
// stay 0 and an uncalibrated evaluation queue is no gap.
func TestPlanForSkipsUncalibratedQueues(t *testing.T) {
	qs := []QueueResult{{Queue: QueueEvaluation, Forecast: 5}, {Queue: QueueDatabasePool, Forecast: 5}}
	p := PlanFor(qs, 0, 0, 9, planDep())
	if p.DatabaseCores != 0 || len(p.Gaps) != 0 || !p.Fits {
		t.Fatalf("plan %+v, want nothing sized from uncalibrated queues", p)
	}
}

// The model carries the plan, and the sizing table's server cores are the
// plan's, each server's.
func TestModelCarriesThePlan(t *testing.T) {
	costs := fullCosts()
	v := Volume{SystemsByType: map[string]int{"corporate": 500},
		Polls: []PollVolume{{Driver: "d", Task: "t", SamplesPerPoll: 10, PollsPerSecond: 500.0 / 30, State: PollObserved}},
		Rates: EvaluationRates{PerSystem: 0.25, From: EvaluationsMeasured}}
	dep := planDep()
	f := Model(v, costs, dep, nil)
	if f.Plan.Servers < 1 {
		t.Fatalf("plan %+v, want at least one server", f.Plan)
	}
	for _, r := range f.Roles {
		if r.Role == RoleServer && r.CoresState == FigureCalibrated && r.Cores != f.Plan.ServerCores {
			t.Fatalf("server cores %d, plan says %d", r.Cores, f.Plan.ServerCores)
		}
	}
}

// The database's disk is its lanes' disk once each is full, and grows at
// first by every lane's bytes a day.
func TestModelDiskIsByLane(t *testing.T) {
	costs := fullCosts()
	costs.Retention = []RetentionCost{
		{Kind: LaneMetric, BytesPerDay: 10, State: Calibrated},
		{Kind: LaneProperty, BytesPerDay: 2, State: Calibrated},
		{Kind: LaneTrend, BytesPerDay: 1, State: Calibrated},
	}
	v := Volume{SystemsByType: map[string]int{"corporate": 1},
		Polls: []PollVolume{{Driver: "d", Task: "t", SamplesPerPoll: 1, PollsPerSecond: 1, State: PollObserved}}}
	f := Model(v, costs, planDep(), nil)
	var db RoleSize
	for _, r := range f.Roles {
		if r.Role == RoleDatabase {
			db = r
		}
	}
	if got := db.DiskFullAfterDays(); got != 730 {
		t.Fatalf("full after %d days, want 730 (the trend lane)", got)
	}
	if got, want := db.DiskBytesPerDay(), int64((10+2+1)*86400); got != want {
		t.Fatalf("bytes a day %d, want %d", got, want)
	}
	held := int64(0)
	for _, l := range db.DiskLanes {
		held += l.Bytes
	}
	if want := int64((10*14 + 2*90 + 1*730) * 86400); held != want {
		t.Fatalf("lanes hold %d, want %d", held, want)
	}
	if db.DiskBytes != held+costs.Base[RoleDatabase].DiskBytes {
		t.Fatalf("disk %d is not the lanes %d plus the base", db.DiskBytes, held)
	}
}

// The sweep is one pass every 5 s whose length grows with the systems: at
// 6,000 systems and 0.16 ms a system a pass, a pass takes 0.97 s of its 5 s,
// and at 30,000 it is over the target, a gap more servers do not close.
func TestModelSweepIsAPassAgainstItsTick(t *testing.T) {
	costs := fullCosts()
	costs.Operations = append(costs.Operations, OperationCost{Kind: SweepPassKind, WallMs: 0.162, State: Calibrated, Host: host})
	at := func(n int) Forecast {
		v := Volume{SystemsByType: map[string]int{"corporate": n}, Rates: EvaluationRates{PerSystem: 0.001, From: EvaluationsBench}}
		return Model(v, costs, planDep(), nil)
	}
	if got, want := q(at(6000), QueueSweep).Forecast, 6000*0.162/1000/SweepTickSeconds; !near(got, want) {
		t.Fatalf("sweep forecast %.4f, want %.4f", got, want)
	}
	f := at(30000)
	if !q(f, QueueSweep).Calibrated || q(f, QueueSweep).Forecast <= FallbackPipelineTarget || q(f, QueueSweep).CountedIn != QueueEvaluation {
		t.Fatalf("sweep at 30,000 = %+v, want over the target, read through the pipeline", q(f, QueueSweep))
	}
	// The sweep's passes take the pipeline's one worker: the pipeline is
	// the gap, not the sweep on its own.
	found := false
	for _, g := range f.Plan.Gaps {
		if g.Queue == QueueSweep {
			t.Fatalf("the sweep is a gap of its own: %+v", g)
		}
		if g.Queue == QueueEvaluation {
			found = g.Why == PipelineOneServerWhy(FallbackPipelineTarget) && g.WorkersNeeded >= 2
		}
	}
	if !found {
		t.Fatalf("gaps %+v, want the pipeline", f.Plan.Gaps)
	}
	// One server holds the systems at which a pass takes 70% of its tick.
	if n := at(6000).SystemsPerServer; float64(n) > FallbackPipelineTarget*SweepTickSeconds*1000/0.162 {
		t.Fatalf("systems per server %d past the sweep's limit", n)
	}
}

// The pipeline's queues are sized to 50 percent and scale at 60; every
// other queue to 70 and scales at 80.
func TestTargetsByQueue(t *testing.T) {
	for _, q := range []Queue{QueueEvaluation, EvaluationQueue("system_calc"), QueueCalcTick, QueueSweep} {
		if FallbackTargetFor(q) != 0.5 || FallbackScaleThresholdFor(q) != 0.6 {
			t.Errorf("%s: target %.2f, scale at %.2f; want 0.5 and 0.6", q, FallbackTargetFor(q), FallbackScaleThresholdFor(q))
		}
	}
	for _, q := range []Queue{QueueIngest, QueueDatabasePool, QueueOutbox} {
		if FallbackTargetFor(q) != 0.7 || FallbackScaleThresholdFor(q) != 0.8 {
			t.Errorf("%s: target %.2f, scale at %.2f; want 0.7 and 0.8", q, FallbackTargetFor(q), FallbackScaleThresholdFor(q))
		}
	}
	if !near(HeadroomTo(0.3, 0.5), 0.2) || HeadroomTo(0.9, 0.5) != 0 {
		t.Error("headroom is the room before the target, never below 0")
	}
}

// A pipeline queue at 62 percent is past its 60 percent scale threshold,
// so it scales and has no headroom to its 50 percent target; ingest keeps
// its headroom to 70.
func TestModelReadsEachQueueAgainstItsTarget(t *testing.T) {
	v := Volume{SystemsByType: map[string]int{"x": 100},
		Polls: []PollVolume{{Driver: "d", Task: "t", SamplesPerPoll: 1, PollsPerSecond: 1, State: PollObserved}},
		Rates: EvaluationRates{PerSystem: 6.2, From: EvaluationsMeasured}}
	c := fullCosts()
	c.Operations = []OperationCost{op("ingest", 0.1), op("evaluation:threshold", 1), op("calc_tick", 1)}
	g := Model(v, c, planDep(), nil)
	e := q(g, QueueEvaluation)
	if !near(e.Forecast, 0.62) || e.Action != ScaleOut || !e.Bottleneck || !near(e.Headroom, 0) {
		t.Fatalf("evaluation %+v, want 0.62, scale out, the bottleneck, no headroom to 50%%", e)
	}
	if i := q(g, QueueIngest); i.Action != ScaleNone || !near(i.Headroom, 0.7-i.Forecast) {
		t.Fatalf("ingest %+v, want no action and headroom to 70%%", i)
	}
}
