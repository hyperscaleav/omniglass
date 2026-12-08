package bus_test

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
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

func startCountedCluster(t *testing.T, store bus.Store, n int) *countedCluster {
	t.Helper()
	var cc *countedCluster
	onFreshPorts(t, n, func(ports []int) error {
		var routes []string
		for _, p := range ports {
			routes = append(routes, fmt.Sprintf("127.0.0.1:%d", p))
		}
		cc = &countedCluster{srvs: make([]*bus.Server, n), counts: make([]*jobCounts, n), alive: make([]bool, n)}
		errs := make([]error, n)
		var wg sync.WaitGroup
		for i := range n {
			cc.counts[i] = &jobCounts{}
			wg.Add(1)
			go func() {
				defer wg.Done()
				cc.srvs[i], errs[i] = bus.New(bus.Config{Host: "127.0.0.1", Port: -1, StoreDir: t.TempDir(),
					NodeName: fmt.Sprintf("node-%d", i),
					Cluster:  bus.ClusterConfig{Name: "og-test", Host: "127.0.0.1", Port: ports[i], Routes: routes, Secret: clusterSecret},
					ClockJobs: func(*bus.Server) []clock.Job {
						return []clock.Job{{Name: "extra-job", Every: time.Second, Run: func(context.Context, clock.Fire) time.Duration {
							cc.counts[i].extra.Add(1)
							return 0
						}}}
					}}, jobCountingStore{Store: store, n: cc.counts[i]})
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
	return cc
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
	r := newLedgerRig(t)
	cc := startCountedCluster(t, r.gw, 3)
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
	r := newLedgerRig(t)
	cc := startCountedCluster(t, r.gw, 3)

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
