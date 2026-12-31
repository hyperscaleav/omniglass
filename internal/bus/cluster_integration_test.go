package bus_test

import (
	"fmt"
	"github.com/hyperscaleav/omniglass/internal/outpost/identity/identitytest"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"

	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/busca"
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
	var srvs []*bus.Server
	onFreshPorts(t, n, func(ports []int) (err error) {
		srvs, err = startClusterOnce(t, stores, advertise, ports)
		return err
	})
	settleRoutes(t, srvs)
	return srvs
}

// onFreshPorts runs start on n freshly picked ports. The ports are picked free
// and then handed to the nodes, so another process (a test container
// publishing a port, on a busy runner) can take one in between (#3372); a node
// then fails at once saying the address is in use, and start runs again on
// fresh ports. Any other failure is the test's.
//
// The servers that did start in a failed attempt may have written to their
// database. A test that waits for something they would have recorded, such as a
// job's run, gives each attempt a database of its own (startCountedCluster).
func onFreshPorts(t *testing.T, n int, start func(ports []int) error) {
	t.Helper()
	const attempts = 3
	for attempt := 1; ; attempt++ {
		err := start(routePorts(t, n))
		if err == nil {
			return
		}
		if attempt == attempts || !strings.Contains(err.Error(), "address already in use") {
			t.Fatal(err)
		}
		t.Logf("attempt %d: %v; starting again on fresh ports", attempt, err)
	}
}

// startClusterOnce starts a node on each of ports, each over its own store,
// all at once, and shuts every started node down if any fails.
func startClusterOnce(t *testing.T, stores []bus.Store, advertise string, ports []int) ([]*bus.Server, error) {
	t.Helper()
	n := len(ports)
	var routes []string
	for _, p := range ports {
		routes = append(routes, fmt.Sprintf("127.0.0.1:%d", p))
	}
	srvs, ca := make([]*bus.Server, n), newBusCA(t)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			srvs[i], errs[i] = bus.New(bus.Config{Host: "127.0.0.1", Port: -1, StoreDir: t.TempDir(), CA: ca,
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
			return nil, fmt.Errorf("start node %d: %w", i, err)
		}
	}
	return srvs, nil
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
	nc, err := nats.Connect(first, busca.Trust(srvs[0].CACert()), identitytest.Login(t, first, srvs[0].CACert(), ledgerOutpost, r.token),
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

	// Its own cluster port is the server's pick (-1), so none can be lost
	// between picking and binding (#3372).
	rogue, err := server.NewServer(&server.Options{ServerName: "rogue", Host: "127.0.0.1", Port: -1, NoLog: true, NoSigs: true,
		Cluster: server.ClusterOpts{Name: "og-test", Host: "127.0.0.1", Port: -1},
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
	nc, err := nats.Connect(srvs[0].ClientURL(), busca.Trust(srvs[0].CACert()), identitytest.Login(t, srvs[0].ClientURL(), srvs[0].CACert(), ledgerOutpost, r.token),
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

// A node whose cluster port is already taken fails at once, naming the port,
// rather than waiting out the readiness window and saying only that the server
// was not ready (#3372): a port lost between picking and binding is what made
// the cluster tests flake on a busy runner, and a port another process holds is
// the same failure in production.
func TestANodeWhoseClusterPortIsTakenFailsNamingThePort(t *testing.T) {
	r := newLedgerRig(t)
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	port := held.Addr().(*net.TCPAddr).Port
	start := time.Now()
	s, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1, StoreDir: t.TempDir(), NodeName: "node-0",
		Cluster: bus.ClusterConfig{Name: "og-test", Host: "127.0.0.1", Port: port,
			Routes: []string{fmt.Sprintf("127.0.0.1:%d", port)}, Secret: clusterSecret}}, r.gw)
	if err == nil {
		s.Shutdown()
		t.Fatal("a node started on a cluster port another listener holds")
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("the failure took %s; a taken port is known at once", took)
	}
	if want := fmt.Sprintf("127.0.0.1:%d", port); !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "in use") {
		t.Errorf("error %q does not say the cluster port %s is in use", err, want)
	}
}
