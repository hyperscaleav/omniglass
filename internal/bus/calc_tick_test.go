package bus

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// calcStore counts calc passes, records whether each ran under a deadline,
// and blocks one pass until its context ends.
type calcStore struct {
	fakeStore
	passes      atomic.Int64
	hadDeadline atomic.Bool
	unscheduled atomic.Int64 // passes not told when their tick was due
	block       chan struct{}
	once        sync.Once
}

func (s *calcStore) CalcTick(ctx context.Context) (storage.CalcDrain, error) {
	_, ok := ctx.Deadline()
	s.hadDeadline.Store(ok)
	if _, ok := storage.TickLateness(ctx, time.Now()); !ok {
		s.unscheduled.Add(1)
	}
	switch s.passes.Add(1) {
	case 1:
		panic("a drain fault")
	case 3:
		s.once.Do(func() { close(s.block) })
		<-ctx.Done()
		return storage.CalcDrain{}, ctx.Err()
	}
	return storage.CalcDrain{Served: 1, Depth: 2}, nil
}

// The calc tick (#996, #3249) runs the pipeline's calc pass on its own
// goroutine every calcTickEvery, each pass under a deadline; a pass that
// panics is recovered and the tick goes on (the first pass here panics and
// the third is still reached); and a shutdown ends a pass in flight rather
// than waiting on it.
func TestCalcTickDrains(t *testing.T) {
	st := &calcStore{block: make(chan struct{})}
	srv, err := New(Config{Host: "127.0.0.1", Port: -1}, st)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-st.block:
	case <-time.After(5*calcTickEvery + 2*time.Second):
		srv.Shutdown()
		t.Fatalf("%d passes in %s, want a pass every %s", st.passes.Load(), 5*calcTickEvery, calcTickEvery)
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
	// A rule's wait is timed from when the tick was due (#3534).
	if n := st.unscheduled.Load(); n != 0 {
		t.Errorf("%d calc passes were not told when their tick was due", n)
	}
}
