package bus_test

import (
	"context"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/protobuf/proto"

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
// store, all at once: a clustered node's boot waits for a JetStream quorum, so
// they cannot start one after another.
func startCluster(t *testing.T, store bus.Store, n int) []*bus.Server {
	t.Helper()
	return startClusterAdvertising(t, store, n, "")
}

// startClusterAdvertising is startCluster with each node gossiping advertise
// as its client address.
func startClusterAdvertising(t *testing.T, store bus.Store, n int, advertise string) []*bus.Server {
	t.Helper()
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
				NodeName: fmt.Sprintf("node-%d", i), Replicas: 3, JetStreamWait: time.Minute, ClientAdvertise: advertise,
				Cluster: bus.ClusterConfig{Name: "og-test", Host: "127.0.0.1", Port: ports[i], Routes: routes, Secret: clusterSecret}}, store)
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
	return srvs
}

// Three servers share one bus (#3267): the telemetry stream is kept on all
// three; an outpost connected through one node keeps landing every batch,
// once each, when that node dies, by reconnecting to a node it learned from
// the cluster.
func TestThreeServersShareOneBusAndSurviveLosingANode(t *testing.T) {
	r := newLedgerRig(t)
	srvs := startCluster(t, r.gw, 3)
	alive := srvs[1:]
	t.Cleanup(func() {
		for _, s := range alive {
			s.Shutdown()
		}
	})

	first := srvs[0].ClientURL()
	nc, err := nats.Connect(first, nats.UserInfo(ledgerOutpost, r.token),
		nats.CustomInboxPrefix(collection.InboxPrefix(ledgerOutpost)),
		nats.MaxReconnects(-1), nats.ReconnectWait(100*time.Millisecond))
	if err != nil {
		t.Fatalf("outpost connect: %v", err)
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}

	// The stream is replicated on every node.
	info := streamInfo(t, srvs[1])
	if info.Config.Replicas != 3 || len(info.Cluster.Replicas) != 2 {
		t.Fatalf("OG_TELEMETRY replicas %d with %d followers, want 3 with 2", info.Config.Replicas, len(info.Cluster.Replicas))
	}

	// So is the clock's lease bucket (ADR-0419), once a node's clock has made it.
	waitBucketReplicas(t, srvs[1], "OG_CLOCK", 3)

	// The outpost learned the other nodes from the cluster, not from its
	// configuration: it was given one URL.
	if len(nc.DiscoveredServers()) < 2 {
		t.Fatalf("outpost discovered %v, want the two other nodes", nc.DiscoveredServers())
	}

	for seq := uint64(1); seq <= 5; seq++ {
		publishUntilAcked(t, js, r.ledgered(seq, seq-1), fmt.Sprintf("cluster-%d", seq))
	}
	waitReceipts(t, r, 5)

	// Lose the node the outpost is connected through.
	srvs[0].Shutdown()
	for seq := uint64(6); seq <= 10; seq++ {
		publishUntilAcked(t, js, r.ledgered(seq, seq-1), fmt.Sprintf("cluster-%d", seq))
	}
	waitReceipts(t, r, 10)
	if nc.ConnectedUrl() == first {
		t.Fatalf("outpost still on %s after it was shut down", first)
	}
}

// A node that presents the wrong cluster secret cannot join the bus.
func TestANodeWithoutTheSecretCannotJoin(t *testing.T) {
	r := newLedgerRig(t)
	srvs := startCluster(t, r.gw, 3)
	t.Cleanup(func() {
		for _, s := range srvs {
			s.Shutdown()
		}
	})
	before := srvs[0].NumRoutes()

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

func streamInfo(t *testing.T, srv *bus.Server) *jetstream.StreamInfo {
	t.Helper()
	nc, err := nats.Connect(srv.ClientURL(), nats.Token(srv.InternalToken()))
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	js, _ := jetstream.New(nc)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := js.Stream(ctx, "OG_TELEMETRY")
	if err != nil {
		t.Fatal(err)
	}
	info, err := s.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

// publishUntilAcked publishes a batch under its id until the stream acks it,
// as an outpost's spool retries a batch whose ack it never saw.
func publishUntilAcked(t *testing.T, js jetstream.JetStream, ev *ogv1.TelemetryBatch, id string) {
	t.Helper()
	b, err := proto.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		_, err := collection.PublishBatch(context.Background(), js, collection.TelemetrySubject(ledgerOutpost), b, id, 2*time.Second)
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("batch %s never acked: %v", id, err)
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

// waitBucketReplicas waits for the key-value bucket to exist and checks its
// replica count.
func waitBucketReplicas(t *testing.T, srv *bus.Server, bucket string, want int) {
	t.Helper()
	nc, err := nats.Connect(srv.ClientURL(), nats.Token(srv.InternalToken()))
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	js, _ := jetstream.New(nc)
	deadline := time.Now().Add(30 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		kv, err := js.KeyValue(ctx, bucket)
		if err == nil {
			st, serr := kv.Status(ctx)
			cancel()
			if serr != nil {
				t.Fatal(serr)
			}
			if got := st.(*jetstream.KeyValueBucketStatus).StreamInfo().Config.Replicas; got != want {
				t.Fatalf("%s replicas %d, want %d", bucket, got, want)
			}
			return
		}
		cancel()
		if time.Now().After(deadline) {
			t.Fatalf("bucket %s never made: %v", bucket, err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// With client advertising off, an outpost learns no node addresses from the
// cluster: it reconnects only through the address it was given, as one behind
// a load balancer must.
func TestANodeAdvertisingNoneGossipsNoAddresses(t *testing.T) {
	r := newLedgerRig(t)
	srvs := startClusterAdvertising(t, r.gw, 3, bus.NoClientAdvertise)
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
