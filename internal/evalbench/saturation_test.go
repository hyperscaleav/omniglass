package evalbench

import (
	"math"
	"testing"
)

func TestSlopeIsTheLeastSquaresLine(t *testing.T) {
	if s := slope([]float64{0, 1, 2, 3}, []float64{10, 12, 14, 16}); math.Abs(s-2) > 1e-9 {
		t.Errorf("slope %v, want 2", s)
	}
	if s := slope([]float64{5}, []float64{1}); s != 0 {
		t.Errorf("one point: %v", s)
	}
}

// probes at one second: a queue that completes 100 a second while its
// backlog holds near 40, and one whose backlog climbs 30 a second.
func probes(n int, landed, backlog func(i int) float64) []probePoint {
	var out []probePoint
	for i := range n {
		out = append(out, probePoint{at: float64(i), counts: map[string]float64{QueueIngest: landed(i)}, backlogs: map[string]float64{QueueIngest: backlog(i)}})
	}
	return out
}

func TestLevelReadsWhatAQueueCompletedAndWhetherItsBacklogHeld(t *testing.T) {
	held := probes(60, func(i int) float64 { return 100 * float64(i) }, func(i int) float64 { return 40 + float64(i%3) })
	lq := levelQueue(QueueIngest, held, 10)
	if math.Abs(lq.CompletedPerS-100) > 1e-6 || !lq.Bounded {
		t.Fatalf("level %+v, want 100 a second, bounded", lq)
	}
	grew := probes(60, func(i int) float64 { return 100 * float64(i) }, func(i int) float64 { return 30 * float64(i) })
	if lq := levelQueue(QueueIngest, grew, 10); lq.Bounded || math.Abs(lq.BacklogPerS-30) > 1e-6 {
		t.Fatalf("level %+v, want a backlog growing 30 a second, not bounded", lq)
	}
	// A backlog that grows by a few items only is not a queue falling
	// behind: under the floor, and a small share of what it completed.
	creep := probes(60, func(i int) float64 { return 100 * float64(i) }, func(i int) float64 { return 40 + float64(i)/10 })
	if lq := levelQueue(QueueIngest, creep, 10); !lq.Bounded {
		t.Fatalf("level %+v, a backlog creeping 5 items over the span is bounded", lq)
	}
}

// The maximum is what the queue completed up to and at the first level
// whose backlog grew: there it was busy all the time. With no such level the
// figure is the most it was asked, and not reached.
func TestMaximumIsAtTheFirstLevelThatCouldNotKeepUp(t *testing.T) {
	lv := func(pace, done float64, bounded bool) SaturationLevel {
		return SaturationLevel{Pace: pace, Queues: []LevelQueue{{Queue: QueueIngest, CompletedPerS: done, Bounded: bounded}}}
	}
	levels := []SaturationLevel{lv(1, 50, true), lv(2, 100, true), lv(4, 140, false), lv(8, 120, false)}
	if m, reached := maximumOf(QueueIngest, levels); m != 140 || !reached {
		t.Errorf("max %v reached %v, want 140 at the first level that grew", m, reached)
	}
	if m, reached := maximumOf(QueueIngest, levels[:2]); m != 100 || reached {
		t.Errorf("max %v reached %v, want at least 100, not reached", m, reached)
	}
	if _, reached := maximumOf(QueueEvaluation, levels); reached {
		t.Error("a queue the levels did not read reached a maximum")
	}
}

func TestSaturationStopsOnceEveryQueueGaveOut(t *testing.T) {
	gave := SaturationLevel{Queues: []LevelQueue{{Queue: QueueIngest, Bounded: false}, {Queue: QueueEvaluation, Bounded: false}}}
	if !everyQueueGaveOut([]SaturationLevel{gave}) {
		t.Error("both queues grew, yet the drive goes on")
	}
	half := SaturationLevel{Queues: []LevelQueue{{Queue: QueueIngest, Bounded: false}, {Queue: QueueEvaluation, Bounded: true}}}
	if everyQueueGaveOut([]SaturationLevel{half}) {
		t.Error("the pipeline still kept up, yet the drive stops")
	}
}

func TestPacedStreamStepsThePaceASecond(t *testing.T) {
	if got := streamSecondsAt(1.5, 0); got != [2]int{0, 1} {
		t.Errorf("second 0 at 1.5: %v", got)
	}
	if got := streamSecondsAt(1.5, 1); got != [2]int{1, 3} {
		t.Errorf("second 1 at 1.5: %v", got)
	}
	if got := streamSecondsAt(1, 7); got != [2]int{7, 8} {
		t.Errorf("second 7 at 1: %v, want one stream second a wall second", got)
	}
}

// A step's queues carry each one's delay against its deadline, reported,
// and whether it kept up under the step's verdict.
func TestStepQueuesReadEachQueuesDelayAgainstItsDeadline(t *testing.T) {
	c := Candidate{EvalsPerS: 93, SamplesPerS: 2191, CalcTickLag: Latency{P99Ms: 820}, SweepLag: Latency{P99Ms: 5222}, IngestStartLag: Latency{P99Ms: 12}}
	// The pipeline's backlog grew: it did not keep up, whatever its delay.
	f := stepFacts{backlogs: []StepBacklog{{Queue: QueueEvaluation, Grew: true}, {Queue: QueueIngest}}}
	qs := stepQueues(c, Config{CalcEvery: 1, SweepEvery: 5}, f)
	var pipe, ing StepQueue
	for _, q := range qs {
		switch q.Queue {
		case QueueEvaluation:
			pipe = q
		case QueueIngest:
			ing = q
		}
	}
	if pipe.ArrivalPerS != 93 || pipe.Met || math.Abs(pipe.DelayRatio-5222.0/5000) > 1e-9 || pipe.Phase != "sweep" {
		t.Errorf("pipeline %+v, want 93 a second, late on its sweep", pipe)
	}
	if ing.ArrivalPerS != 2191 || !ing.Met {
		t.Errorf("ingest %+v, want met", ing)
	}
}

func TestMergeCarriesTheTimingLoopAndTheSaturationRuns(t *testing.T) {
	r := Report{Measurement: true, Host: Host{SpeedLoopNanos: 4.5e6}, Saturation: []SaturationResult{{Candidate: "production", Replicas: 1,
		Fleets: []SaturationFleet{{Systems: 3000, Max: []QueueMax{{Queue: QueueEvaluation, PerS: 120, Reached: true}}}}}}}
	m, err := Merge([]SectionInput{{ID: SectionCapacity, Reports: []Report{r}}}, "VM", "")
	if err != nil {
		t.Fatal(err)
	}
	if m.HostClass.SpeedLoopNanos != 4.5e6 {
		t.Errorf("host class %+v, want the run's timing loop", m.HostClass)
	}
	if got := m.Sections[0].Runs[0].Saturation; len(got) != 1 || got[0].Fleets[0].Max[0].PerS != 120 {
		t.Errorf("saturation %+v, want the run's maxima", got)
	}
}
