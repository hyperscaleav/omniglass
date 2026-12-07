package platformmetric_test

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/platformmetric"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// flushed reads a recorder's window as key -> instance -> value.
func flushed(rec *platformmetric.Recorder) map[string]map[string]float64 {
	out := map[string]map[string]float64{}
	for _, m := range rec.Flush("c") {
		if out[m.Key] == nil {
			out[m.Key] = map[string]float64{}
		}
		out[m.Key][m.Instance] = m.Value
	}
	return out
}

// Utilization is arrival x service / workers: 100 arrivals over 10 s that
// held a worker 40 s between them, on 4 workers, is 10 a second at 0.4 s
// each, 10 x 0.4 / 4 = 1.
func TestAQueueReadsUtilizationAsArrivalTimesServiceOverWorkers(t *testing.T) {
	t.Parallel()
	prev := platformmetric.QueueTally{Arrivals: 1000, Service: 100 * time.Second, Workers: 4}
	cur := platformmetric.QueueTally{Arrivals: 1100, Service: 140 * time.Second, Workers: 4}
	rd, ok := platformmetric.QueueReadingOf(capacity.QueueIngest, prev, cur, 10*time.Second)
	if !ok {
		t.Fatal("no reading for a queue that served 100 arrivals")
	}
	if rd.ArrivalPerSecond != 10 || math.Abs(rd.ServiceSeconds-0.4) > 1e-9 || rd.Workers != 4 {
		t.Fatalf("reading = %+v, want 10/s at 0.4 s on 4 workers", rd)
	}
	if u := rd.Utilization(); math.Abs(u-1) > 1e-9 {
		t.Fatalf("utilization = %v, want 1", u)
	}
}

// A window with no arrivals reads idle: its rate, workers and utilization are
// written, its service time (nothing observed) is not.
func TestAnIdleQueueWritesNoServiceTime(t *testing.T) {
	t.Parallel()
	rec := platformmetric.NewRecorder(time.Now)
	q := platformmetric.NewQueues()
	tally := platformmetric.QueueTally{Arrivals: 5, Service: time.Second, Workers: 2}
	q.Register(capacity.QueueOutbox, func() platformmetric.QueueTally { return tally })
	s := q.Sampler()
	s(context.Background(), rec)
	got := flushed(rec)
	if got[writerclass.QueueUtilization]["outbox"] != 0 || got[writerclass.QueueWorkers]["outbox"] != 2 {
		t.Fatalf("idle window = %v, want utilization 0 on 2 workers", got)
	}
	if _, ok := got[writerclass.QueueServiceTime]["outbox"]; ok {
		t.Fatalf("an idle window wrote a service time: %v", got)
	}
}

// A total that went backwards (a counter rebuilt under the sampler) reads
// nothing negative.
func TestAQueueTallyThatWentBackwardsReadsZero(t *testing.T) {
	t.Parallel()
	prev := platformmetric.QueueTally{Arrivals: 90, Service: time.Minute, Workers: 1}
	rd, ok := platformmetric.QueueReadingOf(capacity.QueueOutbox, prev, platformmetric.QueueTally{Workers: 1}, time.Second)
	if ok || rd.ArrivalPerSecond != 0 || rd.Utilization() != 0 {
		t.Fatalf("a rebuilt tally read %+v (%v), want idle", rd, ok)
	}
}

// The sampler writes a registered queue's four figures per window under its
// name, deltas against the last window.
func TestTheQueueSamplerWritesFourFiguresPerQueueEachWindow(t *testing.T) {
	t.Parallel()
	now := time.Unix(1000, 0)
	clock := func() time.Time { return now }
	rec := platformmetric.NewRecorder(time.Now)
	q := platformmetric.NewQueues()
	tally := platformmetric.QueueTally{Workers: 2}
	q.Register(capacity.EvaluationQueue("threshold"), func() platformmetric.QueueTally { return tally })
	s := q.SamplerAt(clock)
	now = now.Add(10 * time.Second)
	tally = platformmetric.QueueTally{Arrivals: 50, Service: 10 * time.Second, Workers: 2}
	s(context.Background(), rec)
	got := flushed(rec)
	const inst = "evaluation:threshold"
	want := map[string]float64{
		writerclass.QueueArrivalRate: 5,
		writerclass.QueueServiceTime: 200, // ms
		writerclass.QueueWorkers:     2,
		writerclass.QueueUtilization: 0.5, // 5/s x 0.2 s / 2
	}
	for key, v := range want {
		if g, ok := got[key][inst]; !ok || math.Abs(g-v) > 1e-9 {
			t.Errorf("%s[%s] = %v (%v), want %v", key, inst, g, ok, v)
		}
	}
}

// The database pool's tally is its releases, the time its connections were
// held and its size.
func TestThePoolTallyReadsReleasesHeldTimeAndSize(t *testing.T) {
	t.Parallel()
	got := platformmetric.PoolTally(storage.PoolStat{Max: 10, Releases: 7, Held: 3 * time.Second})
	if got.Arrivals != 7 || got.Service != 3*time.Second || got.Workers != 10 {
		t.Fatalf("pool tally = %+v", got)
	}
}
