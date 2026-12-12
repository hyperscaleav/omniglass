package api

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// TestLiveReadingsPriceAPollAtItsCadence: the forecast is of the tasks at
// their configured cadence. A task polled every 5 minutes runs at once when
// the server starts, so the first 60 s window counts one poll: read as one in
// 60 s that is five times its cadence, the startup swing the page showed. With
// its cadence known the task is priced at 1/300 a second; with none the
// window's count stands.
func TestLiveReadingsPriceAPollAtItsCadence(t *testing.T) {
	t.Parallel()
	in := &storage.CapacityInputs{
		ReportSeconds: 60,
		Figures: []storage.PlatformInstanceFigure{
			{Key: writerclass.TaskPollSamples, Instance: "slow", Value: 10},
			{Key: writerclass.TaskPollCount, Instance: "slow", Value: 1},
			{Key: writerclass.TaskPollSamples, Instance: "unknown", Value: 10},
			{Key: writerclass.TaskPollCount, Instance: "unknown", Value: 3},
		},
		PollTasks:        []string{"slow", "unknown"},
		TaskEverySeconds: map[string]float64{"slow": 300},
	}
	_, polls := liveReadings(in)
	got := map[string]float64{}
	for _, p := range polls {
		got[p.Task] = p.PollsPerSecond
	}
	if math.Abs(got["slow"]-1.0/300) > 1e-12 {
		t.Errorf("slow task polls a second = %v, want 1/300 (its cadence), not the window's 1/60", got["slow"])
	}
	if math.Abs(got["unknown"]-3.0/60) > 1e-12 {
		t.Errorf("task with no cadence polls a second = %v, want the window's 3/60", got["unknown"])
	}
}

// TestLiveVolumeReadsTheMeasuredEvaluationRate: the install's own pipeline
// says how many evaluations it ran (the evaluation:<kind> arrivals, the
// skipped ones not among them), and the forecast prices those, per system,
// scaled from the samples landing now to the samples the tasks' cadence asks
// for. With no evaluation reading the volume brings no rate, and the model
// reads the bench's.
func TestLiveVolumeReadsTheMeasuredEvaluationRate(t *testing.T) {
	t.Parallel()
	in := &storage.CapacityInputs{
		ReportSeconds: 60,
		SystemsByType: map[string]int{"meeting": 10, "huddle": 10},
		Figures: []storage.PlatformInstanceFigure{
			{Key: writerclass.QueueArrivalRate, Instance: "evaluation:component_event", Value: 8},
			{Key: writerclass.QueueArrivalRate, Instance: "evaluation:system_calc", Value: 2},
			{Key: writerclass.IngestSampleCount, Value: 6000}, // 100 a second
			{Key: writerclass.TaskPollSamples, Instance: "t", Value: 150},
			{Key: writerclass.TaskPollCount, Instance: "t", Value: 60},
		},
		PollTasks:        []string{"t"},
		TaskEverySeconds: map[string]float64{"t": 1}, // 150 samples a second asked
	}
	_, v := liveVolume(in)
	if v.Rates.From != capacity.EvaluationsMeasured {
		t.Fatalf("rates = %+v, want measured", v.Rates)
	}
	// 10 evaluations a second over 20 systems, scaled by 150 / 100.
	if math.Abs(v.Rates.PerSystem-10*1.5/20) > 1e-12 || math.Abs(v.Rates.CalcPerSystem-2*1.5/20) > 1e-12 {
		t.Errorf("rates = %+v, want 0.75 and 0.15 per system", v.Rates)
	}

	in.Figures = in.Figures[2:]
	if _, v := liveVolume(in); v.Rates.Known() {
		t.Errorf("no evaluation reading measured %+v", v.Rates)
	}
}

// TestLiveVolumeHoldsThePlatformsOwnEvaluationsApart: the platform's own
// rules (on the server's and the outposts' platform components) run whatever
// the fleet's size, so the pipeline counts them apart and the live volume
// takes them out of the rate per system and keeps them as a fixed load.
func TestLiveVolumeHoldsThePlatformsOwnEvaluationsApart(t *testing.T) {
	t.Parallel()
	in := &storage.CapacityInputs{
		ReportSeconds: 60,
		SystemsByType: map[string]int{"meeting": 20},
		Figures: []storage.PlatformInstanceFigure{
			{Key: writerclass.QueueArrivalRate, Instance: "evaluation:component_event", Value: 14},
			{Key: writerclass.QueueArrivalRate, Instance: "evaluation:system_calc", Value: 2},
			// 360 of the window's component event evaluations, 6 a second,
			// were the platform's own.
			{Key: writerclass.EvalPlatformEvaluatedCount, Instance: "evaluation:component_event", Value: 360},
		},
	}
	_, v := liveVolume(in)
	if v.Rates.From != capacity.EvaluationsMeasured {
		t.Fatalf("rates = %+v, want measured", v.Rates)
	}
	if math.Abs(v.Rates.PerSystem-10.0/20) > 1e-12 || math.Abs(v.Rates.PlatformPerSecond-6) > 1e-12 {
		t.Errorf("rates = %+v, want 0.5 per system and 6 a second of the platform's own", v.Rates)
	}
}

// TestACapacityAnswerCarriesNoNonFiniteFigure: a queue whose maximum reads
// zero forecasts +Inf, and encoding/json refuses +Inf, so the 200 would carry
// "error marshaling response". The answer leaves such a figure out instead.
func TestACapacityAnswerCarriesNoNonFiniteFigure(t *testing.T) {
	t.Parallel()
	v := capacity.View{Queues: []capacity.ViewQueue{{Queue: capacity.QueueIngest, Calibrated: true,
		Forecast: math.Inf(1), Headroom: math.Inf(-1), MaxPerSecond: 0, Target: 0.8, ScaleAt: 0.8}}}
	b := toCapacityBody(v, nil, capacity.BasisBench, time.Unix(0, 0))
	if _, err := json.Marshal(b); err != nil {
		t.Fatalf("the answer does not encode: %v", err)
	}
	if q := b.Queues[0]; q.ForecastUtilization != nil || q.Headroom != nil {
		t.Errorf("forecast %v, headroom %v: want both left out", q.ForecastUtilization, q.Headroom)
	}
	w := warningsOf(capacity.Admission{Warnings: []capacity.QueueImpact{{Queue: capacity.QueueIngest, Before: 0.9, After: math.Inf(1)}}})
	if _, err := json.Marshal(w); err != nil {
		t.Fatalf("the warnings do not encode: %v", err)
	}
}

// TestCapacityAnswerShowsThePipelinesFormula: the answer carries the
// formula's parts once complete, and while it is not, only the workers, the
// target and what is missing, never a partial cost that reads as measured.
func TestCapacityAnswerShowsThePipelinesFormula(t *testing.T) {
	t.Parallel()
	p := capacity.PipelineFormula{Workers: 2, Target: 0.5, TargetMeasured: true, CostPerSystemMs: 0.133, FixedNotSplitMs: 75, FixedSplitMs: 39,
		FixedMs: 189, NotSplit: []string{capacity.PhaseEventPass}, Systems: 6097, Utilization: 0.3, Complete: true,
		TransitionsFrom: capacity.TransitionsBenchShare,
		Phases:          []capacity.PipelinePhaseTerm{{Phase: capacity.PhaseCalcDrain, FixedMs: 39, PerSystemMs: 0.1, FixedSplits: true}}}
	b := toCapacityBody(capacity.View{Pipeline: p}, nil, capacity.BasisBench, time.Unix(0, 0)).Pipeline
	if b.Formula != "systems = (W x 1000 ms x u - F) / c" || b.Workers != 2 || b.Target != 0.5 || !b.Complete {
		t.Errorf("pipeline %+v", b)
	}
	if b.CostPerSystemMs == nil || *b.CostPerSystemMs != 0.133 || b.FixedMs == nil || *b.FixedMs != 189 || b.Systems == nil || *b.Systems != 6097 {
		t.Errorf("parts c %v, F %v, systems %v", b.CostPerSystemMs, b.FixedMs, b.Systems)
	}
	if len(b.Phases) != 1 || !b.Phases[0].FixedSplits || len(b.NotSplit) != 1 {
		t.Errorf("phases %+v, not split %v", b.Phases, b.NotSplit)
	}
	p.Complete, p.Missing = false, []string{"pipeline:event_pass:fixed_ms_per_pass"}
	b = toCapacityBody(capacity.View{Pipeline: p}, nil, capacity.BasisBench, time.Unix(0, 0)).Pipeline
	if b.CostPerSystemMs != nil || b.FixedMs != nil || b.Systems != nil || len(b.Phases) != 0 || len(b.Missing) != 1 || b.Workers != 2 {
		t.Errorf("an incomplete formula shows %+v", b)
	}
	if _, err := json.Marshal(b); err != nil {
		t.Fatal(err)
	}
}

// A host that times slow when the server starts (it is busy: migrations, the
// boot seed, outposts reconnecting) must not keep that slow reading for the
// life of the server: a later, quiet timing wins.
func TestThisHostSpeedRecoversFromASlowTimingAtStart(t *testing.T) {
	t.Parallel()
	const bench = 1000.0
	now := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	timings := []float64{12000, 2200} // busy at start, then quiet
	next := func() float64 { v := timings[0]; timings = timings[1:]; return v }
	costs := capacity.SizingCosts{SpeedLoopNanos: bench}
	d, hs := withThisHost(capacity.Deployment{}, costs, next, func() time.Time { return now })
	if d.Speed.Ratio != 12 {
		t.Fatalf("ratio at start %v, want 12 from the busy timing", d.Speed.Ratio)
	}
	adm := &admission{dep: d, speed: hs}
	if r := adm.deployment().Speed.Ratio; r != 12 {
		t.Fatalf("ratio right after start %v, want 12", r)
	}
	now = now.Add(capacity.SpeedResampleAfter(1))
	adm.deployment() // due: starts one timing in the background
	deadline := time.Now().Add(5 * time.Second)
	for adm.deployment().Speed.Ratio != 2.2 {
		if time.Now().After(deadline) {
			t.Fatalf("ratio stayed %v, want 2.2 once the quiet timing was read", adm.deployment().Speed.Ratio)
		}
		time.Sleep(time.Millisecond)
	}
	// A slow timing later does not push it back up.
	timings = []float64{9000}
	now = now.Add(capacity.SpeedResampleMax)
	adm.deployment()
	time.Sleep(50 * time.Millisecond)
	if r := adm.deployment().Speed.Ratio; r != 2.2 {
		t.Errorf("ratio %v after a slow timing, want 2.2 kept", r)
	}
}

// An operator-set speed is never replaced by a timing.
func TestOperatorSetSpeedIsNotTimed(t *testing.T) {
	t.Parallel()
	costs := capacity.SizingCosts{SpeedLoopNanos: 1000}
	set := capacity.Deployment{Speed: capacity.HostSpeed{Ratio: 3, From: "set"}}
	d, hs := withThisHost(set, costs, func() float64 { t.Fatal("timed"); return 0 }, time.Now)
	if hs != nil || d.Speed.Ratio != 3 {
		t.Errorf("speed %+v, tracker %v: want the set 3 and no timing", d.Speed, hs)
	}
}

// TestLiveReadingsCarryEachTasksTransportCadenceAndCollector: the forecast
// prices a task by its transport's measured cost, holds it by its own cadence,
// and charges the machine that collects it.
func TestLiveReadingsCarryEachTasksTransportCadenceAndCollector(t *testing.T) {
	t.Parallel()
	in := &storage.CapacityInputs{
		ReportSeconds: 60,
		Figures: []storage.PlatformInstanceFigure{
			{Key: writerclass.TaskPollSamples, Instance: "slow", Value: 10},
			{Key: writerclass.TaskPollCount, Instance: "slow", Value: 1},
			{Key: writerclass.TaskPollSamples, Instance: "bare", Value: 10},
			{Key: writerclass.TaskPollCount, Instance: "bare", Value: 3},
		},
		PollTasks:        []string{"slow", "bare"},
		TaskEverySeconds: map[string]float64{"slow": 300},
		TaskCollection:   map[string]storage.TaskCollection{"slow": {Transport: "snmp", Collector: capacity.CollectorServer}},
	}
	_, polls := liveReadings(in)
	got := map[string]capacity.PollVolume{}
	for _, p := range polls {
		got[p.Task] = p
	}
	if p := got["slow"]; p.Transport != "snmp" || p.Collector != capacity.CollectorServer || p.EverySeconds != 300 {
		t.Errorf("slow task = %+v, want snmp on the server every 300 s", p)
	}
	if p := got["bare"]; p.Transport != "" || p.Collector != "" || math.Abs(p.PollsPerSecond*p.EverySeconds-1) > 1e-9 {
		t.Errorf("task with no cadence or transport = %+v, want one task held", p)
	}
}
