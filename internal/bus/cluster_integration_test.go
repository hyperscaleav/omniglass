package bus_test

import (
	"fmt"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"

	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/collection"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
)

const clusterSecret = "cluster-test-secret"

// routePorts reserves n free loopback ports for the nodes' route listeners.
func routePorts(t *testing.T, n int) []int {
	t.Helper()
	ports := make([]int, n)
	for i := range ports {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ports[i] = l.Addr().(*net.TCPAddr).Port
		_ = l.Close()
	}
	return ports
}

// startCluster starts n servers whose bus nodes cluster with each other over
// store, all at once: each node dials the others' route addresses, so the
// ports are fixed before any of them starts.
func startCluster(t *testing.T, store bus.Store, n int) []*bus.Server {
	t.Helper()
	return startClusterAdvertising(t, store, n, "")
}

// startClusterAdvertising is startCluster with each node gossiping advertise
// as its client address.
func startClusterAdvertising(t *testing.T, store bus.Store, n int, advertise string) []*bus.Server {
	t.Helper()
	stores := make([]bus.Store, n)
	for i := range stores {
		stores[i] = store
	}
	return startClusterOf(t, stores, advertise)
}

// startClusterOf is startClusterAdvertising with a store of each node's own.
func startClusterOf(t *testing.T, stores []bus.Store, advertise string) []*bus.Server {
	t.Helper()
	n := len(stores)
	ports := routePorts(t, n)
	var routes []string
	for _, p := range ports {
		routes = append(routes, fmt.Sprintf("127.0.0.1:%d", p))
	}
	srvs := make([]*bus.Server, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			srvs[i], errs[i] = bus.New(bus.Config{Host: "127.0.0.1", Port: -1, StoreDir: t.TempDir(),
				NodeName: fmt.Sprintf("node-%d", i), ClientAdvertise: advertise,
				Cluster: bus.ClusterConfig{Name: "og-test", Host: "127.0.0.1", Port: ports[i], Routes: routes, Secret: clusterSecret}}, stores[i])
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			for _, s := range srvs {
				if s != nil {
					s.Shutdown()
				}
			}
			t.Fatalf("start node %d: %v", i, err)
		}
	}
	settleRoutes(t, srvs)
	return srvs
}

// settleRoutes waits until every node holds routes to its peers and the count
// has stopped growing. A node's boot does not wait for its peers, so bus.New
// returns before the routes are all up; a test that counts routes, or needs an
// outpost to learn its peers from gossip, waits for them here.
func settleRoutes(t *testing.T, srvs []*bus.Server) {
	t.Helper()
	count := func() (total int, all bool) {
		all = true
		for _, s := range srvs {
			n := s.NumRoutes()
			total += n
			if n == 0 {
				all = false
			}
		}
		return total, all
	}
	deadline := time.Now().Add(30 * time.Second)
	last, stableSince := -1, time.Now()
	for time.Now().Before(deadline) {
		total, all := count()
		if total != last {
			last, stableSince = total, time.Now()
		}
		if all && time.Since(stableSince) > time.Second {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("the cluster's routes never settled: %d routes", last)
}

// Two servers share one bus (#3267, #3302): an outpost connected through one
// member keeps landing every batch, once each, when that member dies, by
// reconnecting to the other, which it learned from the cluster, and sending the
// batch it had in flight again (#3300). Core NATS needs no majority, so two
// servers are a cluster that survives losing either.
func TestTwoServersShareOneBusAndSurviveLosingOne(t *testing.T) {
	r := newLedgerRig(t)
	srvs := startCluster(t, r.gw, 2)
	alive := srvs[1:]
	t.Cleanup(func() {
		for _, s := range alive {
			s.Shutdown()
		}
	})

	first := srvs[0].ClientURL()
	nc, err := nats.Connect(first, nats.UserInfo(ledgerOutpost, r.token),
		nats.CustomInboxPrefix(collection.InboxPrefix(ledgerOutpost)),
		nats.MaxReconnects(-1), nats.ReconnectWait(100*time.Millisecond), nats.ReconnectBufSize(-1))
	if err != nil {
		t.Fatalf("outpost connect: %v", err)
	}
	defer nc.Close()

	// The outpost learned the other nodes from the cluster, not from its
	// configuration: it was given one URL.
	// The gossip reaches it a moment after it connects.
	for deadline := time.Now().Add(15 * time.Second); len(nc.DiscoveredServers()) < 1; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("outpost discovered %v, want the other node", nc.DiscoveredServers())
		}
	}

	for seq := uint64(1); seq <= 5; seq++ {
		requestUntilAcked(t, nc, r.ledgered(seq, seq-1), fmt.Sprintf("cluster-%d", seq))
	}
	waitReceipts(t, r, 5)

	// Lose the node the outpost is connected through.
	srvs[0].Shutdown()
	for seq := uint64(6); seq <= 10; seq++ {
		requestUntilAcked(t, nc, r.ledgered(seq, seq-1), fmt.Sprintf("cluster-%d", seq))
	}
	waitReceipts(t, r, 10)
	if nc.ConnectedUrl() == first {
		t.Fatalf("outpost still on %s after it was shut down", first)
	}
}

// A node that presents the wrong cluster secret cannot join the bus.
func TestANodeWithoutTheSecretCannotJoin(t *testing.T) {
	r := newLedgerRig(t)
	srvs := startCluster(t, r.gw, 2)
	t.Cleanup(func() {
		for _, s := range srvs {
			s.Shutdown()
		}
	})
	// A peer's routes are a pool that fills a moment after the first one is up,
	// so the count to hold the rogue against is read once it has stood still.
	before := srvs[0].NumRoutes()
	for stable := time.Now(); time.Since(stable) < 4*time.Second; time.Sleep(100 * time.Millisecond) {
		if n := srvs[0].NumRoutes(); n != before {
			before, stable = n, time.Now()
		}
	}

	port := routePorts(t, 1)[0]
	rogue, err := server.NewServer(&server.Options{ServerName: "rogue", Host: "127.0.0.1", Port: -1, NoLog: true, NoSigs: true,
		Cluster: server.ClusterOpts{Name: "og-test", Host: "127.0.0.1", Port: port},
		Routes:  server.RoutesFromStr(fmt.Sprintf("nats-route://omniglass-route:wrong@%s", srvs[0].RouteAddr()))})
	if err != nil {
		t.Fatal(err)
	}
	rogue.Start()
	defer rogue.Shutdown()
	time.Sleep(2 * time.Second)
	if rogue.NumRoutes() != 0 || srvs[0].NumRoutes() != before {
		t.Fatalf("a node with the wrong secret joined: rogue holds %d routes, node 0 %d (was %d)", rogue.NumRoutes(), srvs[0].NumRoutes(), before)
	}
}

// requestUntilAcked sends a batch under its id until a server answers ok, as
// an outpost's spool sends a batch whose answer it never saw.
func requestUntilAcked(t *testing.T, nc *nats.Conn, ev *ogv1.TelemetryBatch, id string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		word, err := requestBatch(nc, ev, id, 2*time.Second)
		if err == nil && word == collection.AckOK {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("batch %s never acked: %q, %v", id, word, err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// waitReceipts waits until exactly want cluster batches have landed, each
// once (the receipt is keyed by the batch id).
func waitReceipts(t *testing.T, r ledgerRig, want int) {
	t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for {
		var n int
		if err := r.conn.QueryRow(r.ctx, `select count(*) from telemetry_receipt where batch_id like '%cluster-%'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == want {
			return
		}
		if n > want || time.Now().After(deadline) {
			t.Fatalf("%d cluster batches landed, want %d", n, want)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// With client advertising off, an outpost learns no node addresses from the
// cluster: it reconnects only through the address it was given, as one behind
// a load balancer must.
func TestANodeAdvertisingNoneGossipsNoAddresses(t *testing.T) {
	r := newLedgerRig(t)
	srvs := startClusterAdvertising(t, r.gw, 2, bus.NoClientAdvertise)
	t.Cleanup(func() {
		for _, s := range srvs {
			s.Shutdown()
		}
	})
	nc, err := nats.Connect(srvs[0].ClientURL(), nats.UserInfo(ledgerOutpost, r.token),
		nats.CustomInboxPrefix(collection.InboxPrefix(ledgerOutpost)))
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	time.Sleep(time.Second)
	if got := nc.DiscoveredServers(); len(got) != 0 {
		t.Fatalf("outpost discovered %v with advertising off, want none", got)
	}
}
