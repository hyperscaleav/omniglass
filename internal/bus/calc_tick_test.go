package bus

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// drainStore counts calc drains, records whether each ran under a deadline,
// and blocks one pass until its context ends.
type drainStore struct {
	fakeStore
	drains      atomic.Int64
	hadDeadline atomic.Bool
	limit       atomic.Int64
	workers     atomic.Int64
	block       chan struct{}
	once        sync.Once
}

func (s *drainStore) DrainCalcPending(ctx context.Context, limit, workers int) (storage.CalcDrain, error) {
	_, ok := ctx.Deadline()
	s.hadDeadline.Store(ok)
	s.limit.Store(int64(limit))
	s.workers.Store(int64(workers))
	switch s.drains.Add(1) {
	case 1:
		panic("a drain fault")
	case 3:
		s.once.Do(func() { close(s.block) })
		<-ctx.Done()
		return storage.CalcDrain{}, ctx.Err()
	}
	return storage.CalcDrain{Served: 1, Depth: 2}, nil
}

// The calc tick (#996) drains pending calc marks on its own goroutine every
// calcTickEvery, each pass under a deadline and a bounded batch; a pass that
// panics is recovered and the tick goes on (the first drain here panics and
// the third is still reached); and a shutdown ends a pass in flight rather
// than waiting on it.
func TestCalcTickDrains(t *testing.T) {
	st := &drainStore{block: make(chan struct{})}
	srv, err := New(Config{Host: "127.0.0.1", Port: -1}, st)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-st.block:
	case <-time.After(5*calcTickEvery + 2*time.Second):
		srv.Shutdown()
		t.Fatalf("%d drains in %s, want a pass every %s", st.drains.Load(), 5*calcTickEvery, calcTickEvery)
	}
	done := make(chan struct{})
	go func() { srv.Shutdown(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown waited on a calc pass in flight")
	}
	if !st.hadDeadline.Load() {
		t.Error("a calc pass ran with no deadline")
	}
	if got := st.limit.Load(); got != calcTickBatch {
		t.Errorf("a pass drained up to %d, want calcTickBatch %d", got, calcTickBatch)
	}
	if got := st.workers.Load(); got != DefaultCalcWorkers {
		t.Errorf("a pass drained on %d workers, want DefaultCalcWorkers %d (no pool cap given)", got, DefaultCalcWorkers)
	}
}
