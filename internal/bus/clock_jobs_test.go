package bus

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/hyperscaleav/omniglass/internal/clock"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// Jobs that moved onto the clock (ADR-0419, #3268): each is a key in the clock's
// bucket, held by the server that runs it, and does its work when held.

// clockHolderOf is who holds job's lease in srv's bus, empty when the key does
// not exist or was released.
func clockHolderOf(ctx context.Context, srv *Server, job string) string {
	js, err := jetstream.New(srv.nc)
	if err != nil {
		return ""
	}
	kv, err := js.KeyValue(ctx, clock.Bucket)
	if err != nil {
		return ""
	}
	e, err := kv.Get(ctx, job)
	if err != nil {
		return ""
	}
	var rec struct {
		Holder string `json:"holder"`
	}
	if json.Unmarshal(e.Value(), &rec) != nil {
		return ""
	}
	return rec.Holder
}

// runsOnTheClock starts a server over st and waits for job's lease to be held
// by it and for done to report the job's work; the key's absence before this
// change is the failure.
func runsOnTheClock(t *testing.T, st Store, job string, done func() bool) {
	t.Helper()
	srv, err := New(Config{Host: "127.0.0.1", Port: -1}, st)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if clockHolderOf(context.Background(), srv, job) != "" && done() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("job %q: lease held = %v, work done = %v after 20s", job,
		clockHolderOf(context.Background(), srv, job) != "", done())
}

type receiptStore struct {
	fakeStore
	pruned atomic.Int64
}

func (r *receiptStore) PruneTelemetryReceipts(context.Context, time.Time, int) (int64, error) {
	r.pruned.Add(1)
	return 0, nil
}

func TestReceiptPruneRunsOnTheClock(t *testing.T) {
	st := &receiptStore{}
	runsOnTheClock(t, st, "receipt-prune", func() bool { return st.pruned.Load() > 0 })
}

type checkinStore struct {
	fakeStore
	wrote atomic.Int64
}

func (c *checkinStore) OutpostCheckins(context.Context) ([]storage.OutpostCheckin, error) {
	return []storage.OutpostCheckin{{Outpost: "a", ComponentID: "ca", Since: time.Now().Add(-time.Minute)}}, nil
}

func (c *checkinStore) RecordPlatformMetrics(_ context.Context, rows []storage.PlatformMetric) error {
	for _, r := range rows {
		if r.Key == writerclass.CheckinAge {
			c.wrote.Add(1)
		}
	}
	return nil
}

func TestCheckinAgeRunsOnTheClock(t *testing.T) {
	st := &checkinStore{}
	runsOnTheClock(t, st, "checkin-age", func() bool { return st.wrote.Load() > 0 })
}

type healthReadStore struct {
	fakeStore
	reads atomic.Int64
}

func (h *healthReadStore) CommandQueueHealth(context.Context, time.Time) (storage.CommandQueueRead, error) {
	h.reads.Add(1)
	return storage.CommandQueueRead{}, nil
}

func TestCommandHealthRunsOnTheClock(t *testing.T) {
	st := &healthReadStore{}
	runsOnTheClock(t, st, "command-health", func() bool { return st.reads.Load() > 0 })
}

type reconcileCountStore struct {
	fakeStore
	passes  atomic.Int64
	durable atomic.Bool
}

func (r *reconcileCountStore) ReconcileEventRules(_ context.Context, st *storage.RuleReconcileState) error {
	r.passes.Add(1)
	r.durable.Store(st.Durable)
	return nil
}

func TestRuleReconcileRunsOnTheClockWithDurableMarks(t *testing.T) {
	st := &reconcileCountStore{}
	runsOnTheClock(t, st, "rule-reconcile", func() bool { return st.passes.Load() > 0 })
	if !st.durable.Load() {
		t.Error("the reconcile's state keeps no marks in Postgres: a server taking over would start from a lookback")
	}
}

// A job another package hands the server (Config.ClockJobs) runs on the clock:
// its lease is a key, and it runs.
func TestConfigClockJobsRunOnTheClock(t *testing.T) {
	var ran atomic.Int64
	srv, err := New(Config{Host: "127.0.0.1", Port: -1, ClockJobs: func(*Server) []clock.Job {
		return []clock.Job{{Name: "extra-job", Every: time.Hour, Run: func(context.Context, clock.Fire) time.Duration {
			ran.Add(1)
			return 0
		}}}
	}}, fakeStore{})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) && (ran.Load() == 0 || clockHolderOf(context.Background(), srv, "extra-job") == "") {
		time.Sleep(100 * time.Millisecond)
	}
	if ran.Load() != 1 || clockHolderOf(context.Background(), srv, "extra-job") == "" {
		t.Fatalf("extra job ran %d times, lease held = %v", ran.Load(), clockHolderOf(context.Background(), srv, "extra-job") != "")
	}
}

// The heartbeat's liveness gate reads two figures off the bus (#3268): that a
// round trip through the bus answers, and when the calc tick last finished a
// pass.
func TestBusRoundTripAnswersOnAWorkingBusAndFailsWithoutOne(t *testing.T) {
	srv, err := New(Config{Host: "127.0.0.1", Port: -1}, fakeStore{})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.BusRoundTrip(ctx); err != nil {
		t.Fatalf("round trip on a working bus: %v", err)
	}
	srv.nc.Close()
	if err := srv.BusRoundTrip(ctx); err == nil {
		t.Fatal("round trip on a closed bus connection answered")
	}
}

func TestCalcPassRecordsItsLastPass(t *testing.T) {
	s := &Server{store: fakeStore{}}
	if !s.CalcLastPass().IsZero() {
		t.Fatalf("a tick that has not passed reports %v", s.CalcLastPass())
	}
	before := time.Now()
	s.calcPass(context.Background())
	if got := s.CalcLastPass(); got.Before(before) {
		t.Errorf("last calc pass = %v, want at or after %v", got, before)
	}
}

// changeStore announces worklist changes from a channel the test feeds, and
// notes the context its listener was given so a test sees it end.
type changeStore struct {
	fakeStore
	changes chan string
	ctxDone chan struct{}
}

func (c *changeStore) WorklistChanges(ctx context.Context) (<-chan string, error) {
	go func() { <-ctx.Done(); close(c.ctxDone) }()
	return c.changes, nil
}

// The nudge forwarder is a long-running job on the clock (#3268): the server
// holding its lease listens and forwards each change as a nudge to the outpost
// it names, and the listener ends when the clock stops the job.
func TestWorklistNudgeRunsOnTheClockAndEndsWithIt(t *testing.T) {
	st := &changeStore{changes: make(chan string), ctxDone: make(chan struct{})}
	srv, err := New(Config{Host: "127.0.0.1", Port: -1}, st)
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan struct{}, 4)
	sub, err := srv.nc.Subscribe(collection.WorklistChangedSubject("edge-a"), func(*nats.Msg) { got <- struct{}{} })
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Unsubscribe()
	deadline := time.Now().Add(20 * time.Second)
	for clockHolderOf(context.Background(), srv, "worklist-nudge") == "" && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if clockHolderOf(context.Background(), srv, "worklist-nudge") == "" {
		t.Fatal("the nudge forwarder holds no lease on the clock")
	}
	st.changes <- "edge-a"
	select {
	case <-got:
	case <-time.After(10 * time.Second):
		t.Fatal("a worklist change was not forwarded to the outpost")
	}
	srv.Shutdown()
	select {
	case <-st.ctxDone:
	case <-time.After(10 * time.Second):
		t.Fatal("the listener outlived the server")
	}
}

type discoveryCountStore struct {
	fakeStore
	passes atomic.Int64
}

func (d *discoveryCountStore) DiscoverSwitchPorts(context.Context, time.Time) (storage.DependencyDiscovery, error) {
	d.passes.Add(1)
	return storage.DependencyDiscovery{}, nil
}

// Switch port discovery opens and withdraws proposals in Postgres, so it is a
// singleton: it runs on the clock, held by one server (#3268).
func TestSwitchPortDiscoveryRunsOnTheClock(t *testing.T) {
	st := &discoveryCountStore{}
	runsOnTheClock(t, st, "switch-port-discovery", func() bool { return st.passes.Load() > 0 })
}
