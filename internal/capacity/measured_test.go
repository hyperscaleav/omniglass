package capacity

import (
	"math"
	"strings"
	"testing"
)

// unitCosts is a table priced from measured units: 5 ms of the pipeline's
// worker an evaluation, 0.1 ms of a landing slot a sample, a sweep pass of
// 0.05 ms a system, and the bench's rate of 0.01 evaluations a second a
// system. Its targets were measured: 60 percent for the pipeline, 80 for
// ingest; the database and the CPU have none.
func unitCosts() SizingCosts {
	c := fullCosts()
	c.Operations = []OperationCost{op("ingest", 0.1), op("evaluation:threshold", 5), op("calc_tick", 5), op("poll", 5),
		{Kind: SweepPassKind, WallMs: 0.05, State: Calibrated, Host: host}}
	c.Rates = EvaluationRates{PerSystem: 0.01, CalcPerSystem: 0.001, From: EvaluationsBench}
	c.Queues = map[Queue]QueueCapacity{
		QueueEvaluation: {Target: 0.6, TargetMeasured: true},
		QueueIngest:     {Target: 0.8, TargetMeasured: true},
	}
	return c
}

func benchVolume(systems int) Volume {
	return Volume{SystemsByType: map[string]int{"corporate": systems},
		Polls: []PollVolume{{Driver: "d", Task: "t", SamplesPerPoll: 1, PollsPerSecond: 0.2 * float64(systems), State: PollObserved}}}
}

// The pipeline is one worker: its evaluations take its time, and 100
// percent is that worker busy the whole of every second. The sweep runs on
// a loop of its own beside it (#3454): a serial queue of its own, not the
// worker's time.
func TestThePipelineIsOneWorkersWholeTime(t *testing.T) {
	f := Model(benchVolume(6000), unitCosts(), planDep(), nil)
	e := q(f, QueueEvaluation)
	// 60 evaluations x 5 ms = 0.3 s of the worker's second.
	if e.Basis != BasisSerial || !approx(e.Forecast, 0.3) {
		t.Fatalf("pipeline %+v, want serial at 0.3 of its one worker", e)
	}
	// The evaluations a second at 100 percent: the worker's second over 5 ms.
	if !approx(e.MaxPerSecond, 1/0.005) {
		t.Errorf("max %.2f a second, want %.2f", e.MaxPerSecond, 1/0.005)
	}
	if e.Target != 0.6 || !e.TargetMeasured || e.ScaleAt != 0.6 || !approx(e.Headroom, 0.3) {
		t.Fatalf("pipeline %+v, want its measured 60%% target for headroom and the scale point", e)
	}
	if r := q(f, QueueCalcTick); r.CountedIn != QueueEvaluation || r.Bottleneck || r.Action != ScaleNone || r.Basis != BasisSerial {
		t.Errorf("calc tick %+v, want a serial part of the pipeline, read through it", r)
	}
	// A 0.3 s pass every 5 s: 0.06 of the sweep's own loop.
	if r := q(f, QueueSweep); r.CountedIn != "" || r.Basis != BasisSerial || !approx(r.Forecast, 0.06) {
		t.Errorf("sweep %+v, want a serial queue of its own at 0.06", r)
	}
}

// A slower core takes longer on every serial item, whatever the core count;
// a host with more cores is not faster for the one worker.
func TestASlowerCoreSlowsTheSerialWorker(t *testing.T) {
	d := planDep()
	base := q(Model(benchVolume(6000), unitCosts(), d, nil), QueueEvaluation).Forecast
	d.Speed = HostSpeed{Ratio: 2, From: SpeedFromCalibrationLoop}
	if got := q(Model(benchVolume(6000), unitCosts(), d, nil), QueueEvaluation).Forecast; !approx(got, 2*base) {
		t.Errorf("at half the speed %.3f, want %.3f", got, 2*base)
	}
	d = planDep()
	d.CoresByRole = map[string]int{RoleServer: 64, RoleDatabase: 8}
	if got := q(Model(benchVolume(6000), unitCosts(), d, nil), QueueEvaluation).Forecast; !approx(got, base) {
		t.Errorf("with 64 cores %.3f, want %.3f: more cores do not split one worker", got, base)
	}
}

// The server's CPU is a resource: the load's measured CPU over the cores.
func TestTheServersCPUIsItsCoresUsed(t *testing.T) {
	f := Model(benchVolume(6000), unitCosts(), planDep(), nil)
	c := q(f, QueueServerCPU)
	if c.Basis != BasisResource || !approx(c.Forecast, f.ServerCPUCores/8) || c.TargetMeasured || c.Target != FallbackTarget {
		t.Fatalf("server CPU %+v, want its cores used over 8, at the fallback target", c)
	}
	if d := q(f, QueueDatabasePool); d.Basis != BasisResource {
		t.Errorf("database %+v, want a resource", d)
	}
	if f.Host.ServerCores != 8 {
		t.Errorf("host facts %+v, want the server's 8 cores", f.Host)
	}
}

// What leans on an estimate is listed, never hidden: a fallback target, an
// estimated queue, and no speed read for this host.
func TestEstimatedFiguresAreListed(t *testing.T) {
	f := Model(benchVolume(6000), unitCosts(), planDep(), nil)
	got := strings.Join(f.Estimated, ",")
	for _, want := range []string{"ingest", "server_cpu:target", "database_pool:target", "speed_ratio"} {
		if !strings.Contains(got, want) {
			t.Errorf("estimated %v, want %s", f.Estimated, want)
		}
	}
	if strings.Contains(got, "evaluation") {
		t.Errorf("estimated %v names the pipeline, whose target was measured", f.Estimated)
	}
}

// With no measured target, a queue is sized to its named fallback.
func TestAnUnmeasuredTargetIsTheFallback(t *testing.T) {
	f := Model(vol(100, 10, 12), fullCosts(), deployment(), nil)
	e := q(f, QueueEvaluation)
	if e.TargetMeasured || e.Target != FallbackPipelineTarget || e.ScaleAt != FallbackPipelineScaleThreshold {
		t.Fatalf("evaluation %+v, want the fallback 50%% target, scaling at 60%%", e)
	}
	if i := q(f, QueueIngest); i.Target != FallbackTarget || i.ScaleAt != ScaleThreshold {
		t.Fatalf("ingest %+v, want the fallback 70%%, scaling at 80%%", i)
	}
}

// Each queue says where it cannot keep up (100 percent) and where it falls
// late (its target), in systems; one server holds the fewest of the
// latter.
func TestEachQueueSaysWhereItCannotKeepUpAndFallsLate(t *testing.T) {
	f := Model(benchVolume(3000), unitCosts(), planDep(), nil)
	e := q(f, QueueEvaluation)
	// 0.01 x 5 ms = 0.00005 of the worker a system: 1 at 20,000, 0.6 at
	// 12,000.
	if e.FullAtSystems != 20000 && e.FullAtSystems != 19999 {
		t.Errorf("cannot keep up at %d systems, want 20,000", e.FullAtSystems)
	}
	if e.LateAtSystems != 11999 && e.LateAtSystems != 12000 {
		t.Errorf("falls late at %d systems, want 12,000", e.LateAtSystems)
	}
	if f.SystemsPerServer > e.LateAtSystems || f.SystemsPerServer <= 0 {
		t.Errorf("one server holds %d, past where the pipeline falls late (%d)", f.SystemsPerServer, e.LateAtSystems)
	}
}

// A write warns at a queue's own scale point: its measured target.
func TestAdmissionWarnsAtTheMeasuredTarget(t *testing.T) {
	a := Admit(benchVolume(3000), benchVolume(13000), unitCosts(), planDep(), nil, PlanLimit{})
	found := false
	for _, w := range a.Warnings {
		if w.Queue == QueueEvaluation {
			found = w.After >= 0.6
		}
		if w.Queue == QueueCalcTick {
			t.Errorf("a part of the pipeline warned on its own: %+v", w)
		}
	}
	if !found {
		t.Fatalf("warnings %+v, want the pipeline past its measured 60%%", a.Warnings)
	}
}

// The plan's gap for the pipeline names its target, not a fixed 50%.
func TestThePlansGapNamesTheTarget(t *testing.T) {
	f := Model(benchVolume(14000), unitCosts(), planDep(), nil)
	var why string
	for _, g := range f.Plan.Gaps {
		if g.Queue == QueueEvaluation {
			why = g.Why
		}
	}
	if !strings.Contains(why, "60%") {
		t.Fatalf("gap %q, want it to name the 60%% target", why)
	}
}

// The unit-cost file's queue rows become the model's targets and the bench's
// maxima (the check); a queue with no measurement stays at its fallback.
func TestSizingReadsTheQueueRows(t *testing.T) {
	src := func(v float64) Figure {
		return Figure{Value: v, State: Calibrated, Source: "eval-bench.json", Run: "capacity x"}
	}
	f := UnitCostFile{Classes: []ClassCosts{{Host: HostRecord{Name: "h", SpeedLoopNanos: 5e6}, Queues: []QueueRow{
		{Queue: string(QueueEvaluation), Unit: "evaluations", Max: []MaxRow{{Systems: 3000, PerSecond: src(135), Reached: true}, {Systems: 12000, PerSecond: src(90), Reached: true}},
			Target: src(0.55), FallbackTarget: FallbackPipelineTarget},
		{Queue: string(QueueIngest), Unit: "samples", Max: []MaxRow{}, Target: Figure{State: Missing, Note: "n"}, FallbackTarget: FallbackTarget},
	}}}}
	c := SizingFromFile(f)
	e, ok := c.Queues[QueueEvaluation]
	if !ok || !approx(e.Max.At(6000), 120) || e.Target != 0.55 || !e.TargetMeasured {
		t.Fatalf("pipeline %+v, want the line through 135 and 90 and the measured 55%%", e)
	}
	if i := c.Queues[QueueIngest]; i.Max.Known() || i.TargetMeasured {
		t.Fatalf("ingest %+v, want no measurement", i)
	}
	if c.SpeedLoopNanos != 5e6 {
		t.Errorf("bench speed loop %v, want the host's 5 ms", c.SpeedLoopNanos)
	}
}

// Once the bench has driven the pipeline flat out, its 100 percent is the
// most the bench saw it complete at the fleet's size, not its light-load
// unit cost: the measured maximum rises with the fleet as batches fill, is
// held past the largest fleet measured, and is read on a slower host by its
// per-core speed.
func TestThePipelinesMaximumIsWhatTheBenchMeasuredFlatOut(t *testing.T) {
	c := unitCosts()
	curve, _ := FitMax([]MaxPoint{{Systems: 3000, PerSecond: 108}, {Systems: 6000, PerSecond: 228}, {Systems: 12000, PerSecond: 316, Reached: true}})
	c.Queues[QueueEvaluation] = QueueCapacity{Max: curve}
	at := func(n int, d Deployment) QueueResult { return q(Model(benchVolume(n), c, d, nil), QueueEvaluation) }
	if e := at(9000, planDep()); !e.MaxMeasured || !approx(e.MaxPerSecond, 272) || !approx(e.Forecast, 90.0/272) || e.Basis != BasisSerial {
		t.Fatalf("pipeline at 9,000 %+v, want 90 evaluations a second over the measured 272", e)
	}
	if e := at(24000, planDep()); !approx(e.MaxPerSecond, 316) {
		t.Errorf("past the largest fleet measured the maximum is %.1f, want it held at 316", e.MaxPerSecond)
	}
	slow := planDep()
	slow.Speed = HostSpeed{Ratio: 2, From: SpeedFromCalibrationLoop}
	if e := at(9000, slow); !approx(e.MaxPerSecond, 136) {
		t.Errorf("on a core half as fast the maximum is %.1f, want 136", e.MaxPerSecond)
	}
	// 0.01 a system against 316: 100 percent at 31,600 systems.
	if e := at(9000, planDep()); e.FullAtSystems != 31600 {
		t.Errorf("cannot keep up at %d systems, want 31,600", e.FullAtSystems)
	}
}

// Under the smallest fleet the bench drove, a rising maximum falls with the
// fleet, but never below what the light-load unit cost says the worker
// completes: with no systems at all, the platform's own evaluations still
// read a finite utilization.
func TestAMeasuredMaximumNeverFallsUnderTheUnitCost(t *testing.T) {
	c := unitCosts()
	curve, _ := FitMax([]MaxPoint{{Systems: 3000, PerSecond: 108}, {Systems: 12000, PerSecond: 316}})
	c.Queues[QueueEvaluation] = QueueCapacity{Max: curve}
	v := Volume{Rates: EvaluationRates{PerSystem: 0.01, PlatformPerSecond: 2, From: EvaluationsMeasured}}
	e := q(Model(v, c, planDep(), nil), QueueEvaluation)
	if math.IsInf(e.Forecast, 0) || math.IsNaN(e.Forecast) || !approx(e.MaxPerSecond, 1/0.005) {
		t.Fatalf("pipeline with no systems %+v, want the unit cost's 200 a second as its floor", e)
	}
}

// The model never claims a fleet larger than the bench measured: systems per
// server and where a queue cannot keep up or falls late are capped at the
// largest size measured and marked "at least"; a forecast past it says so.
func TestTheModelNeverClaimsMoreThanTheBenchMeasured(t *testing.T) {
	c := unitCosts()
	c.MeasuredUpTo = 8000
	f := Model(benchVolume(3000), c, planDep(), nil)
	if f.SystemsPerServer != 8000 || !f.SystemsPerServerAtLeast || f.MeasuredUpTo != 8000 {
		t.Fatalf("systems per server %d (at least %v, measured up to %d), want at least 8,000", f.SystemsPerServer, f.SystemsPerServerAtLeast, f.MeasuredUpTo)
	}
	e := q(f, QueueEvaluation)
	if e.FullAtSystems != 8000 || !e.FullAtLeast {
		t.Errorf("cannot keep up at %d (at least %v), want at least 8,000", e.FullAtSystems, e.FullAtLeast)
	}
	if f.BeyondMeasured {
		t.Error("3,000 systems is within what the bench measured")
	}
	if big := Model(benchVolume(20000), c, planDep(), nil); !big.BeyondMeasured || q(big, QueueEvaluation).Forecast <= 0 {
		t.Errorf("a 20,000-system forecast: beyond %v, forecast %v; want its utilization, flagged past the measured", big.BeyondMeasured, q(big, QueueEvaluation).Forecast)
	}
	// Within the measured sizes the figure stands as it is.
	c.MeasuredUpTo = 40000
	if f := Model(benchVolume(3000), c, planDep(), nil); f.SystemsPerServerAtLeast || f.SystemsPerServer >= 40000 {
		t.Errorf("systems per server %d at least %v, want the model's own figure", f.SystemsPerServer, f.SystemsPerServerAtLeast)
	}
}

func TestSizingReadsHowFarTheBenchMeasured(t *testing.T) {
	src := Figure{Value: 1, State: Calibrated, Source: "s", Run: "r"}
	f := UnitCostFile{Classes: []ClassCosts{{Host: HostRecord{Name: "h"}, Queues: []QueueRow{
		{Queue: "evaluation", Max: []MaxRow{{Systems: 24000, PerSecond: src}}, Steps: []StepRow{{Systems: 36000}, {Systems: 12000}}, Target: Figure{State: Missing}},
	}}}}
	if got := SizingFromFile(f).MeasuredUpTo; got != 36000 {
		t.Errorf("measured up to %d, want the largest step, 36,000", got)
	}
}

// The database's time and the server's CPU per item fall as the fleet grows
// (bigger batches): the bench's capacity steps say by how much against the
// unit costs, by fleet size, and the model reads that factor at the
// forecast's fleet, held past the largest step and under the smallest.
func TestCostFactorsByFleetSizeScaleTheResources(t *testing.T) {
	c := unitCosts()
	base := Model(benchVolume(12000), c, planDep(), nil)
	c.Queues[QueueDatabasePool] = QueueCapacity{Factors: []FleetPoint{{Systems: 3000, Value: 1}, {Systems: 12000, Value: 0.5}}}
	c.Queues[QueueServerCPU] = QueueCapacity{Factors: []FleetPoint{{Systems: 3000, Value: 1}, {Systems: 12000, Value: 0.6}}}
	f := Model(benchVolume(12000), c, planDep(), nil)
	if !approx(f.DatabaseSecondsPerSecond, base.DatabaseSecondsPerSecond*0.5) {
		t.Errorf("database time %.4f, want half of %.4f", f.DatabaseSecondsPerSecond, base.DatabaseSecondsPerSecond)
	}
	if !approx(f.ServerCPUCores, base.ServerCPUCores*0.6) {
		t.Errorf("server CPU %.4f, want 0.6 of %.4f", f.ServerCPUCores, base.ServerCPUCores)
	}
	if got := FleetFactorAt([]FleetPoint{{Systems: 3000, Value: 1}, {Systems: 12000, Value: 0.5}}, 7500); !approx(got, 0.75) {
		t.Errorf("between the steps %.3f, want 0.75", got)
	}
	if got := FleetFactorAt([]FleetPoint{{Systems: 3000, Value: 1}, {Systems: 12000, Value: 0.5}}, 36000); got != 0.5 {
		t.Errorf("past the largest step %.3f, want it held at 0.5", got)
	}
	if got := FleetFactorAt(nil, 100); got != 1 {
		t.Errorf("no steps %.3f, want 1", got)
	}
}

// A queue whose target was measured from a step that fell late names what
// made it late, so the page can say it in plain words.
func TestTheLateCauseIsTheStepThatFellLate(t *testing.T) {
	src := Figure{Value: 0.31, State: Calibrated, Source: "s", Run: "r"}
	f := UnitCostFile{Classes: []ClassCosts{{Host: HostRecord{Name: "h"}, Queues: []QueueRow{
		{Queue: "evaluation", Target: src, Steps: []StepRow{{Systems: 12000, Met: true}, {Systems: 18000, Phase: "calc_tick", DelayRatio: 1.67}, {Systems: 24000, Phase: "sweep", DelayRatio: 2}}},
	}}}}
	c := SizingFromFile(f)
	if got := c.Queues[QueueEvaluation].LateCause; got != "calc_tick" {
		t.Fatalf("late cause %q, want the first step that fell late's calc_tick", got)
	}
	c.Rates = EvaluationRates{PerSystem: 0.01, From: EvaluationsBench}
	c.UnitCosts = unitCosts().UnitCosts
	if r := q(Model(benchVolume(3000), c, planDep(), nil), QueueEvaluation); r.LateCause != "calc_tick" {
		t.Errorf("pipeline %+v, want its late cause", r)
	}
}

// The model never reads a cost factor below the factor at a larger measured
// fleet: a single run's dip at one size does not make it optimistic there.
func TestAFactorIsNeverUnderOneMeasuredAtALargerFleet(t *testing.T) {
	pts := []FleetPoint{{Systems: 3000, Value: 1.07}, {Systems: 6000, Value: 0.96}, {Systems: 12000, Value: 0.49}, {Systems: 18000, Value: 0.96}}
	if got := FleetFactorAt(pts, 12000); got != 0.96 {
		t.Errorf("at 12,000 %.2f, want 0.96, the factor at 18,000", got)
	}
	if got := FleetFactorAt(pts, 9000); got != 0.96 {
		t.Errorf("at 9,000 %.2f, want 0.96", got)
	}
	if got := FleetFactorAt(pts, 3000); got != 1.07 {
		t.Errorf("at 3,000 %.2f, want the measured 1.07", got)
	}
	if got := FleetFactorAt(pts, 4500); !approx(got, 1.015) {
		t.Errorf("at 4,500 %.3f, want 1.015 between 1.07 and 0.96", got)
	}
}

// A maximum that fell between the last two fleets the bench drove keeps
// falling past them, but never under what the light-load unit cost says the
// queue completes: extended far enough, the line reaches zero, and a forecast
// over a zero maximum is +Inf, which no JSON answer can carry (#3281).
func TestAFallingMaximumNeverFallsUnderTheUnitCost(t *testing.T) {
	c := unitCosts()
	curve, _ := FitMax([]MaxPoint{{Systems: 12000, PerSecond: 12914}, {Systems: 24000, PerSecond: 11990}})
	c.Queues[QueueIngest] = QueueCapacity{Max: curve, Target: 0.8, TargetMeasured: true}
	f := Model(benchVolume(200000), c, planDep(), nil)
	in := q(f, QueueIngest)
	if math.IsInf(in.Forecast, 0) || math.IsNaN(in.Forecast) || !positive(in.MaxPerSecond) {
		t.Fatalf("ingest at 200,000 systems %+v, want a finite forecast over a positive maximum", in)
	}
	if !approx(in.MaxPerSecond, 4/0.0001) {
		t.Errorf("ingest maximum %.1f, want the unit cost's 40,000 a second (four landing slots at 0.1 ms) as its floor", in.MaxPerSecond)
	}
	if f.Plan.Servers < 2 {
		t.Errorf("plan %+v, want more than one server for 40,000 samples a second", f.Plan)
	}
}
