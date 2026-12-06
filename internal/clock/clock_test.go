package clock_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/hyperscaleav/omniglass/internal/clock"
)

// natsURL starts a real in-process NATS server with JetStream for one test.
func natsURL(t *testing.T) string {
	t.Helper()
	ns, err := server.NewServer(&server.Options{Port: server.RANDOM_PORT, JetStream: true, StoreDir: t.TempDir(), NoLog: true, NoSigs: true})
	if err != nil {
		t.Fatal(err)
	}
	ns.Start()
	if !ns.ReadyForConnections(10 * time.Second) {
		t.Fatal("nats not ready")
	}
	t.Cleanup(ns.Shutdown)
	return ns.ClientURL()
}

// connect is one server's own connection to the bus, closed with the test.
func connect(t *testing.T, url string) (*nats.Conn, jetstream.JetStream) {
	t.Helper()
	nc, err := nats.Connect(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nc.Close)
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}
	return nc, js
}

// tally records who ran a job and catches two runs at once.
type tally struct {
	mu       sync.Mutex
	by       map[string]int
	tokens   map[string]uint64
	order    []string
	inFlight atomic.Int32
	overlap  atomic.Bool
}

func newTally() *tally { return &tally{by: map[string]int{}, tokens: map[string]uint64{}} }

func (y *tally) job(name, holder string, every, work time.Duration) clock.Job {
	return clock.Job{Name: name, Every: every, Run: func(ctx context.Context, f clock.Fire) time.Duration {
		if y.inFlight.Add(1) > 1 {
			y.overlap.Store(true)
		}
		defer y.inFlight.Add(-1)
		y.mu.Lock()
		y.by[holder]++
		y.tokens[holder] = max(y.tokens[holder], f.Token)
		y.order = append(y.order, holder)
		y.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-time.After(work):
		}
		return 0
	}}
}

func (y *tally) count(holder string) int {
	y.mu.Lock()
	defer y.mu.Unlock()
	return y.by[holder]
}

func (y *tally) total() int {
	y.mu.Lock()
	defer y.mu.Unlock()
	n := 0
	for _, c := range y.by {
		n += c
	}
	return n
}

func start(t *testing.T, js jetstream.JetStream, holder string, lease time.Duration, jobs ...clock.Job) *clock.Clock {
	t.Helper()
	c := clock.New(clock.Config{JS: js, Holder: holder, Lease: lease})
	for _, j := range jobs {
		if err := c.Register(j); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	return c
}

func waitFor(t *testing.T, d time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Two servers on one bus: exactly one runs the job, every interval, never
// both at once.
func TestTwoClocksRunAJobOnOneServer(t *testing.T) {
	url := natsURL(t)
	_, jsA := connect(t, url)
	_, jsB := connect(t, url)
	y := newTally()
	a := start(t, jsA, "a", 600*time.Millisecond, y.job("sweep", "a", 100*time.Millisecond, 10*time.Millisecond))
	b := start(t, jsB, "b", 600*time.Millisecond, y.job("sweep", "b", 100*time.Millisecond, 10*time.Millisecond))
	defer a.Stop()
	defer b.Stop()

	time.Sleep(1500 * time.Millisecond)
	ca, cb := y.count("a"), y.count("b")
	if ca > 0 && cb > 0 {
		t.Fatalf("both servers ran the job: a %d, b %d", ca, cb)
	}
	if n := ca + cb; n < 8 || n > 16 {
		t.Fatalf("job ran %d times in 1.5 s at a 100 ms interval; want about 14", n)
	}
	if y.overlap.Load() {
		t.Fatal("two runs overlapped")
	}
}

// A holder that stops renewing (its bus connection dies) lets go, and a
// survivor takes over after the lease, under a greater fencing token, with no
// run of the two overlapping.
func TestASurvivorTakesOverAnUnrenewedLease(t *testing.T) {
	url := natsURL(t)
	ncA, jsA := connect(t, url)
	_, jsB := connect(t, url)
	y := newTally()
	lease := 600 * time.Millisecond
	a := start(t, jsA, "a", lease, y.job("sweep", "a", 50*time.Millisecond, 30*time.Millisecond))
	defer a.Stop()
	waitFor(t, 2*time.Second, "a to run", func() bool { return y.count("a") > 0 })
	b := start(t, jsB, "b", lease, y.job("sweep", "b", 50*time.Millisecond, 30*time.Millisecond))
	defer b.Stop()
	time.Sleep(300 * time.Millisecond)
	if y.count("b") != 0 {
		t.Fatal("b ran while a held the lease")
	}

	killed := time.Now()
	ncA.Close()
	waitFor(t, 3*time.Second, "b to take over", func() bool { return y.count("b") > 0 })
	if took := time.Since(killed); took < lease-100*time.Millisecond || took > lease+lease/3+300*time.Millisecond {
		t.Fatalf("b took over %v after a died; want about the lease (%v) plus one step", took, lease)
	}
	y.mu.Lock()
	ta, tb := y.tokens["a"], y.tokens["b"]
	y.mu.Unlock()
	if tb <= ta {
		t.Fatalf("fencing token did not grow: a %d, b %d", ta, tb)
	}
	if y.overlap.Load() {
		t.Fatal("a's and b's runs overlapped")
	}
}

// A clock that stops releases its leases, so a survivor takes them within a
// step rather than after the lease.
func TestAStoppedClockReleasesItsLease(t *testing.T) {
	url := natsURL(t)
	_, jsA := connect(t, url)
	_, jsB := connect(t, url)
	y := newTally()
	lease := 3 * time.Second
	a := start(t, jsA, "a", lease, y.job("sweep", "a", 50*time.Millisecond, 0))
	waitFor(t, 2*time.Second, "a to run", func() bool { return y.count("a") > 0 })
	b := start(t, jsB, "b", lease, y.job("sweep", "b", 50*time.Millisecond, 0))
	defer b.Stop()
	stopped := time.Now()
	a.Stop()
	waitFor(t, lease, "b to take the released lease", func() bool { return y.count("b") > 0 })
	if took := time.Since(stopped); took > lease/3+300*time.Millisecond {
		t.Fatalf("b took the released lease after %v; want within one step (%v)", took, lease/3)
	}
}

// A job missed across a restart runs once, not once per missed interval.
func TestAJobMissedAcrossARestartRunsOnce(t *testing.T) {
	url := natsURL(t)
	_, js := connect(t, url)
	y := newTally()
	every := 400 * time.Millisecond
	first := start(t, js, "first", time.Second, y.job("sweep", "first", every, 0))
	waitFor(t, 2*time.Second, "the first run", func() bool { return y.count("first") == 1 })
	time.Sleep(50 * time.Millisecond)
	first.Stop()

	time.Sleep(5 * every) // about five intervals missed
	again := start(t, js, "again", time.Second, y.job("sweep", "again", every, 0))
	defer again.Stop()
	waitFor(t, 2*time.Second, "the catch-up run", func() bool { return y.count("again") > 0 })
	time.Sleep(every / 2)
	if n := y.count("again"); n != 1 {
		t.Fatalf("restarted clock ran the missed job %d times within half an interval; want 1 (coalesced)", n)
	}
}

// A run's returned wait sets the next fire, and the next fire is told when the
// previous one finished.
func TestARunSetsItsNextWaitAndSeesThePrevious(t *testing.T) {
	url := natsURL(t)
	_, js := connect(t, url)
	var mu sync.Mutex
	var fires []clock.Fire
	var at []time.Time
	c := start(t, js, "a", time.Second, clock.Job{Name: "sweep", Every: time.Hour, Run: func(ctx context.Context, f clock.Fire) time.Duration {
		mu.Lock()
		defer mu.Unlock()
		fires = append(fires, f)
		at = append(at, time.Now())
		return 100 * time.Millisecond // a catch-up wait, far shorter than Every
	}})
	defer c.Stop()
	waitFor(t, 2*time.Second, "three runs", func() bool { mu.Lock(); defer mu.Unlock(); return len(fires) >= 3 })
	mu.Lock()
	defer mu.Unlock()
	if !fires[0].Previous.IsZero() {
		t.Fatalf("first fire told of a previous run at %v", fires[0].Previous)
	}
	if fires[1].Previous.IsZero() || fires[1].Previous.After(at[1]) || fires[1].Previous.Before(at[0]) {
		t.Fatalf("second fire's previous %v is not between the runs %v and %v", fires[1].Previous, at[0], at[1])
	}
	if gap := at[2].Sub(at[1]); gap > 500*time.Millisecond {
		t.Fatalf("runs %v apart; the run asked for 100 ms", gap)
	}
}

// Deleting the bucket under a running clock costs a run, never the job: the
// clock recreates the bucket and the job keeps running (ADR-3216 point 3).
func TestADeletedBucketCostsOnlyARerun(t *testing.T) {
	url := natsURL(t)
	_, js := connect(t, url)
	y := newTally()
	c := start(t, js, "a", 600*time.Millisecond, y.job("sweep", "a", 100*time.Millisecond, 0))
	defer c.Stop()
	waitFor(t, 2*time.Second, "the first run", func() bool { return y.total() > 0 })

	if err := js.DeleteKeyValue(context.Background(), clock.Bucket); err != nil {
		t.Fatal(err)
	}
	before := y.total()
	waitFor(t, 5*time.Second, "runs after the bucket was deleted", func() bool { return y.total() >= before+3 })
	if _, err := js.KeyValue(context.Background(), clock.Bucket); err != nil {
		t.Fatalf("bucket not recreated: %v", err)
	}
	if y.overlap.Load() {
		t.Fatal("runs overlapped across the bucket's loss")
	}
}

func TestRegisterRefusesABadJob(t *testing.T) {
	c := clock.New(clock.Config{Holder: "a"})
	run := func(context.Context, clock.Fire) time.Duration { return 0 }
	for _, tc := range []struct {
		name string
		job  clock.Job
	}{
		{"uppercase name", clock.Job{Name: "Sweep", Every: time.Second, Run: run}},
		{"dotted name", clock.Job{Name: "a.b", Every: time.Second, Run: run}},
		{"empty name", clock.Job{Name: "", Every: time.Second, Run: run}},
		{"no interval", clock.Job{Name: "sweep", Run: run}},
		{"no run", clock.Job{Name: "sweep", Every: time.Second}},
	} {
		if err := c.Register(tc.job); err == nil {
			t.Errorf("%s: registered", tc.name)
		}
	}
	if err := c.Register(clock.Job{Name: "sweep", Every: time.Second, Run: run}); err != nil {
		t.Fatal(err)
	}
	if err := c.Register(clock.Job{Name: "sweep", Every: time.Second, Run: run}); err == nil {
		t.Error("a second job of one name registered")
	}
}

// A run whose lease was lost mid-run is not recorded as finished, even when
// its server takes the lease back before the run returns: the job runs again
// when due rather than an interval later.
func TestARunCutShortByALostLeaseRunsAgain(t *testing.T) {
	url := natsURL(t)
	_, js := connect(t, url)
	var runs atomic.Int32
	started := make(chan struct{}, 4)
	c := start(t, js, "a", 300*time.Millisecond, clock.Job{Name: "sweep", Every: time.Hour, Run: func(ctx context.Context, f clock.Fire) time.Duration {
		n := runs.Add(1)
		started <- struct{}{}
		if n == 1 {
			// The first run outlives its lease, ignoring the cancel, until
			// after its server has taken the lease back.
			time.Sleep(900 * time.Millisecond)
		}
		return 0
	}})
	defer c.Stop()
	<-started

	// Another holder writes over the lease and then goes silent: the running
	// server loses it on its next renewal and takes it back a lease later.
	kv, err := js.KeyValue(context.Background(), clock.Bucket)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := kv.Put(context.Background(), "sweep", []byte(`{"holder":"rogue","lease_ms":300}`)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, "the cut-short job to run again", func() bool { return runs.Load() >= 2 })
}

// A due time written by a host whose clock ran a day ahead holds the job off
// for at most one interval, not for the skew.
func TestADueTimeFromASkewedHostIsHeldToOneInterval(t *testing.T) {
	url := natsURL(t)
	_, js := connect(t, url)
	kv, err := js.CreateKeyValue(context.Background(), jetstream.KeyValueConfig{Bucket: clock.Bucket, History: 1})
	if err != nil {
		t.Fatal(err)
	}
	ahead := time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339Nano)
	if _, err := kv.Put(context.Background(), "sweep", []byte(`{"holder":"","lease_ms":300,"ran_at":"`+ahead+`","next_at":"`+ahead+`"}`)); err != nil {
		t.Fatal(err)
	}
	var runs atomic.Int32
	var previous atomic.Value
	c := start(t, js, "a", 300*time.Millisecond, clock.Job{Name: "sweep", Every: 300 * time.Millisecond, Run: func(ctx context.Context, f clock.Fire) time.Duration {
		if runs.Add(1) == 1 {
			previous.Store(f.Previous)
		}
		return 0
	}})
	defer c.Stop()
	waitFor(t, 2*time.Second, "a run despite the skewed due time", func() bool { return runs.Load() > 0 })
	if p := previous.Load().(time.Time); p.After(time.Now()) {
		t.Fatalf("the first fire was told its previous run finished in the future: %v", p)
	}
}
