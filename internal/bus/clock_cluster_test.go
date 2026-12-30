package bus_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/clock"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/settings"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Several servers share one bus and one Postgres (#3268): every job on the
// clock runs on one of them at a time. Each server here has a store that
// counts the calls each job makes, so a job is seen through what it does.

// jobCounts is one server's tally of the calls the clock's jobs make.
type jobCounts struct {
	retention, receipts, checkins, health, reconcile, nudgeListens, extra atomic.Int64
}

// jobCountingStore passes everything to the shared store and counts the calls
// each job on the clock makes.
type jobCountingStore struct {
	bus.Store
	n *jobCounts
}

func (c jobCountingStore) RetentionWindows(ctx context.Context) (settings.RetentionSettings, error) {
	c.n.retention.Add(1)
	return c.Store.RetentionWindows(ctx)
}

func (c jobCountingStore) PruneTelemetryReceipts(ctx context.Context, before time.Time, limit int) (int64, error) {
	c.n.receipts.Add(1)
	return c.Store.PruneTelemetryReceipts(ctx, before, limit)
}

func (c jobCountingStore) OutpostCheckins(ctx context.Context) ([]storage.OutpostCheckin, error) {
	c.n.checkins.Add(1)
	return c.Store.OutpostCheckins(ctx)
}

func (c jobCountingStore) CommandQueueHealth(ctx context.Context, since time.Time) (storage.CommandQueueRead, error) {
	c.n.health.Add(1)
	return c.Store.CommandQueueHealth(ctx, since)
}

func (c jobCountingStore) ReconcileEventRules(ctx context.Context, st *storage.RuleReconcileState) error {
	c.n.reconcile.Add(1)
	return c.Store.ReconcileEventRules(ctx, st)
}

func (c jobCountingStore) WorklistChanges(ctx context.Context) (<-chan string, error) {
	c.n.nudgeListens.Add(1)
	return c.Store.WorklistChanges(ctx)
}

// countedCluster is n servers on one bus, each over its own counting store,
// each also holding a job of its own on the clock (what the packages outside
// the bus hand it: the heartbeat, the SSO re-check) that runs every second.
type countedCluster struct {
	srvs   []*bus.Server
	counts []*jobCounts
	alive  []bool
}

// Every attempt at the start gets a database of its own, returned with the
// cluster: the servers that did start in a failed attempt have already taken
// jobs' leases and recorded their runs, so a second start over the same
// database would find those jobs not due (#4011). beforeNode, when set, runs
// on each node's goroutine just before that node starts.
func startCountedCluster(t *testing.T, n int, beforeNode func(r ledgerRig, attempt, node int, ports []int)) (ledgerRig, *countedCluster) {
	t.Helper()
	var r ledgerRig
	var cc *countedCluster
	attempt := 0
	onFreshPorts(t, n, func(ports []int) error {
		attempt++
		r = newLedgerRig(t)
		var routes []string
		for _, p := range ports {
			routes = append(routes, fmt.Sprintf("127.0.0.1:%d", p))
		}
		cc = &countedCluster{srvs: make([]*bus.Server, n), counts: make([]*jobCounts, n), alive: make([]bool, n)}
		errs, ca := make([]error, n), newBusCA(t)
		var wg sync.WaitGroup
		for i := range n {
			cc.counts[i] = &jobCounts{}
			wg.Add(1)
			go func() {
				defer wg.Done()
				if beforeNode != nil {
					beforeNode(r, attempt, i, ports)
				}
				cc.srvs[i], errs[i] = bus.New(bus.Config{Host: "127.0.0.1", Port: -1, StoreDir: t.TempDir(), CA: ca,
					NodeName: fmt.Sprintf("node-%d", i),
					Cluster:  bus.ClusterConfig{Name: "og-test", Host: "127.0.0.1", Port: ports[i], Routes: routes, Secret: clusterSecret},
					ClockJobs: func(*bus.Server) []clock.Job {
						return []clock.Job{{Name: "extra-job", Every: time.Second, Run: func(context.Context, clock.Fire) time.Duration {
							cc.counts[i].extra.Add(1)
							return 0
						}}}
					}}, jobCountingStore{Store: r.gw, n: cc.counts[i]})
			}()
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				for _, s := range cc.srvs {
					if s != nil {
						s.Shutdown()
					}
				}
				return fmt.Errorf("start node %d: %w", i, err)
			}
		}
		return nil
	})
	for i := range cc.alive {
		cc.alive[i] = true
	}
	t.Cleanup(func() {
		for i, s := range cc.srvs {
			if cc.alive[i] {
				s.Shutdown()
			}
		}
	})
	return r, cc
}

// total sums one figure across the servers; of reads it from one server's tally.
func (cc *countedCluster) total(of func(*jobCounts) *atomic.Int64) int64 {
	var sum int64
	for _, c := range cc.counts {
		sum += of(c).Load()
	}
	return sum
}

// kill shuts server i down, as a server that stops: it hands its leases back.
func (cc *countedCluster) kill(i int) {
	cc.alive[i] = false
	cc.srvs[i].Shutdown()
}

func waitFor(t *testing.T, within time.Duration, what string, cond func() bool) time.Duration {
	t.Helper()
	start := time.Now()
	for !cond() {
		if time.Since(start) > within {
			t.Fatalf("after %s: %s", within, what)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return time.Since(start)
}

// Three servers run each periodic job on the clock once, not three times: the
// sample retention pass, the receipt prune, the check-in age, the command
// queue health, the rule reconcile, and a job another package handed in. The
// shared queue ticks stay competing consumers on every server.
func TestEachClockJobRunsOnOneOfThreeServers(t *testing.T) {
	_, cc := startCountedCluster(t, 3, nil)
	assertEachClockJobRunsOnce(t, cc)
}

// A start that fails after the other servers have run their jobs, because a
// port was taken before the last one bound it (#4011), is started again from
// nothing: each job still runs, once, on the second cluster.
func TestEachClockJobRunsOnceAfterAClusterStartsAgain(t *testing.T) {
	attempts := 0
	_, cc := startCountedCluster(t, 3, func(r ledgerRig, attempt, node int, ports []int) {
		// One node only, so these are written and read on one goroutine at a time.
		if node != 2 {
			return
		}
		attempts = attempt
		if attempt != 1 {
			return
		}
		// Hold this node's port only once the other two have recorded a run of
		// each job checked below.
		deadline := time.Now().Add(60 * time.Second)
		for n := 0; n < 5; time.Sleep(50 * time.Millisecond) {
			err := r.conn.QueryRow(r.ctx, `select count(*) from lease where ran_at is not null and name in
				('sample-retention', 'receipt-prune', 'checkin-age', 'command-health', 'rule-reconcile')`).Scan(&n)
			if err != nil || time.Now().After(deadline) {
				t.Errorf("the first attempt recorded %d of 5 jobs: %v", n, err)
				return
			}
		}
		release, err := holdPort(ports[node])
		if err != nil {
			t.Error(err)
			return
		}
		t.Cleanup(release)
	})
	if attempts != 2 {
		t.Fatalf("the cluster started on attempt %d, want 2: the first was not made to fail", attempts)
	}
	assertEachClockJobRunsOnce(t, cc)
}

// holdPort makes sure port is taken until release is called. A port another
// program already holds is taken too, which is all the caller wants (#4492).
func holdPort(port int) (release func(), err error) {
	held, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if errors.Is(err, syscall.EADDRINUSE) {
		return func() {}, nil
	}
	if err != nil {
		return nil, err
	}
	return func() { _ = held.Close() }, nil
}

// The port the test means to take may already be another program's (#4492).
func TestHoldingAPortAnotherProgramHoldsIsNoError(t *testing.T) {
	other, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	release, err := holdPort(other.Addr().(*net.TCPAddr).Port)
	if err != nil {
		t.Fatalf("holding a port another listener holds = %v, want no error", err)
	}
	release()
}

// assertEachClockJobRunsOnce waits for each job on the clock to run on cc and
// fails if any ran on more than one of its three servers.
func assertEachClockJobRunsOnce(t *testing.T, cc *countedCluster) {
	t.Helper()
	jobs := []struct {
		name string
		of   func(*jobCounts) *atomic.Int64
	}{
		{"sample retention", func(c *jobCounts) *atomic.Int64 { return &c.retention }},
		{"receipt prune", func(c *jobCounts) *atomic.Int64 { return &c.receipts }},
		{"check-in age", func(c *jobCounts) *atomic.Int64 { return &c.checkins }},
		{"command queue health", func(c *jobCounts) *atomic.Int64 { return &c.health }},
		{"rule reconcile", func(c *jobCounts) *atomic.Int64 { return &c.reconcile }},
	}
	for _, j := range jobs {
		waitFor(t, 60*time.Second, j.name+" never ran", func() bool { return cc.total(j.of) > 0 })
	}
	// Past the first run of each, three seconds is long enough for a second
	// server to have run one it should not have, and short of the fifteen
	// seconds a second run of the quickest is due after.
	time.Sleep(3 * time.Second)
	for _, j := range jobs {
		var per []int64
		for _, c := range cc.counts {
			per = append(per, j.of(c).Load())
		}
		if got := cc.total(j.of); got != 1 {
			t.Errorf("%s ran %d times across three servers (%v), want once", j.name, got, per)
		}
	}
	// The extra job runs every second, on one server: the holder's tally
	// alone moves.
	before := make([]int64, 3)
	for i, c := range cc.counts {
		before[i] = c.extra.Load()
	}
	time.Sleep(3500 * time.Millisecond)
	moved := 0
	for i, c := range cc.counts {
		if c.extra.Load() > before[i] {
			moved++
		}
	}
	if moved != 1 {
		t.Errorf("a job on the clock ran on %d servers over three seconds, want one", moved)
	}
}

// Shutting down the server that holds the jobs hands them to a survivor within
// the lease plus a step (the lease is shortened to three seconds here), and
// the worklist nudge forwarder moves with them: a change announced after the
// handover reaches the outpost once.
func TestAJobMovesToASurvivorWhenItsHolderStops(t *testing.T) {
	defer bus.SetClockLease(3 * time.Second)()
	r, cc := startCountedCluster(t, 3, nil)

	waitFor(t, 60*time.Second, "the extra job never ran", func() bool { return cc.total(func(c *jobCounts) *atomic.Int64 { return &c.extra }) > 0 })
	holder := -1
	for i, c := range cc.counts {
		if c.extra.Load() > 0 {
			holder = i
		}
	}
	listens := func() int64 { return cc.total(func(c *jobCounts) *atomic.Int64 { return &c.nudgeListens }) }
	waitFor(t, 60*time.Second, "no server listens for worklist changes", func() bool { return listens() > 0 })
	if listens := listens(); listens != 1 {
		t.Fatalf("%d servers listen for worklist changes, want one", listens)
	}

	cc.kill(holder)
	survivors := func() int64 {
		var n int64
		for i, c := range cc.counts {
			if i != holder {
				n += c.extra.Load()
			}
		}
		return n
	}
	took := waitFor(t, 30*time.Second, "the extra job did not move to a survivor", func() bool { return survivors() > 0 })
	t.Logf("the job ran on a survivor %s after its holder stopped (lease 3s)", took.Round(100*time.Millisecond))
	if bound := 3*time.Second + time.Second + 6*time.Second; took > bound {
		t.Errorf("the job took %s to move, past the lease plus a step plus the bus's own settling (%s)", took, bound)
	}

	// The survivors still run each job once.
	var alive []*jobCounts
	for i, c := range cc.counts {
		if i != holder {
			alive = append(alive, c)
		}
	}
	waitFor(t, 60*time.Second, "the check-in age did not move to a survivor", func() bool {
		return alive[0].checkins.Load()+alive[1].checkins.Load() > 0
	})

	// A nudge forwarder listens on a survivor, and a change announced now
	// reaches the outpost once, not once per server.
	waitFor(t, 30*time.Second, "no survivor listens for worklist changes", func() bool {
		return alive[0].nudgeListens.Load()+alive[1].nudgeListens.Load() > 0
	})
	var via *bus.Server
	for i, s := range cc.srvs {
		if i != holder {
			via = s
		}
	}
	nc := r.connect(t, via)
	var nudges atomic.Int64
	if _, err := nc.Subscribe(collection.WorklistChangedSubject(ledgerOutpost), func(*nats.Msg) { nudges.Add(1) }); err != nil {
		t.Fatal(err)
	}
	if err := nc.Flush(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond)
	if _, err := r.conn.Exec(r.ctx, `select pg_notify('og_worklist_changed', $1)`, ledgerOutpost); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 10*time.Second, "the nudge never reached the outpost", func() bool { return nudges.Load() > 0 })
	time.Sleep(2 * time.Second)
	if n := nudges.Load(); n != 1 {
		t.Errorf("the outpost was nudged %d times for one change, want once", n)
	}
}
