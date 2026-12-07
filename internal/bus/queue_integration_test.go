package bus_test

import (
	"context"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/platformmetric"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// slowLanding is a store whose landing takes a fixed time, so a pusher that
// never waits keeps the landing pool as busy as that time allows.
type slowLanding struct {
	*storage.PG
	took time.Duration
}

func (s slowLanding) LandBatch(ctx context.Context, b storage.IngestBatch) (storage.LandResult, error) {
	time.Sleep(s.took)
	return s.PG.LandBatch(ctx, b)
}

// A saturated ingest pool reads near 100 percent: one landing slot, pushed to
// back to back for two seconds, held by a landing nearly the whole window, so
// the queue reporter's utilization (arrival x service / workers) is near 1
// and agrees with the pool's own busy fraction.
func TestASaturatedIngestPoolReadsNearFullUtilization(t *testing.T) {
	f := newDeliveryFixture(t)
	rec := platformmetric.NewRecorder(time.Now)
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1, DBPoolSize: 2, Metrics: rec}, slowLanding{f.gw, 40 * time.Millisecond})
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	if n := srv.IngestSlots(); n != 1 {
		t.Fatalf("%d landing slots, want the one a pool of 2 leaves", n)
	}
	q := platformmetric.NewQueues()
	srv.RegisterQueues(q)
	sample := q.Sampler()
	busy := srv.Sampler()

	deadline := time.Now().Add(2 * time.Second)
	for i := 0; time.Now().Before(deadline); i++ {
		if err := srv.PublishTelemetry(f.ctx, pushBatch("sat")); err != nil {
			t.Fatalf("push %d: %v", i, err)
		}
	}
	sample(f.ctx, rec)
	busy(f.ctx, rec)
	got := map[string]float64{}
	for _, m := range rec.Flush("c") {
		if m.Instance == string(capacity.QueueIngest) || m.Key == writerclass.IngestLaneBusy {
			got[m.Key] = m.Value
		}
	}
	if u := got[writerclass.QueueUtilization]; u < 0.85 || u > 1.05 {
		t.Errorf("ingest queue utilization = %v, want near 1", u)
	}
	if w := got[writerclass.QueueWorkers]; w != 1 {
		t.Errorf("ingest queue workers = %v, want 1", w)
	}
	if s := got[writerclass.QueueServiceTime]; s < 40 || s > 400 {
		t.Errorf("ingest service time = %v ms, want about the 40 ms a landing takes", s)
	}
	if b := got[writerclass.IngestLaneBusy]; b < 0.85 {
		t.Errorf("ingest-lane-busy = %v, want near 1 as the queue's", b)
	}
}
