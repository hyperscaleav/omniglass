package bus_test

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/bus"
)

// JetStream is on for one job in this release, the boot drain of an upgraded
// install's stream (#3302), and off everywhere else: a fresh member holds no
// stream to drain, so it runs none.
func TestAFreshMemberRunsNoJetStream(t *testing.T) {
	r := newLedgerRig(t)
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1, StoreDir: t.TempDir()}, r.gw)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown()
	if srv.JetStreamEnabled() {
		t.Fatal("a member over an empty store runs JetStream")
	}
}

// A member over a store holding the earlier release's stream runs JetStream to
// drain it, and once the stream is drained and deleted the next boot over the
// same store runs none.
func TestAMemberRunsJetStreamOnlyWhileItsStoreHoldsTheOldStream(t *testing.T) {
	r := newLedgerRig(t)
	dir := t.TempDir()
	legacyInstall(t, r, dir, 1, 2)

	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1, StoreDir: dir}, r.gw)
	if err != nil {
		t.Fatalf("boot over the legacy stream: %v", err)
	}
	if !srv.JetStreamEnabled() {
		srv.Shutdown()
		t.Fatal("a member over a store holding the old stream runs no JetStream, so cannot drain it")
	}
	if n := r.receipts(t); n != 2 {
		srv.Shutdown()
		t.Fatalf("%d receipts after the drain, want the 2 stored batches", n)
	}
	srv.Shutdown()

	again, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1, StoreDir: dir}, r.gw)
	if err != nil {
		t.Fatalf("boot over the drained store: %v", err)
	}
	defer again.Shutdown()
	if again.JetStreamEnabled() {
		t.Fatal("a member over a drained store still runs JetStream")
	}
}

// A clustered member refuses to boot over a store that holds batches in an
// earlier release's stream: it runs no JetStream to drain them, and the old
// stream lives only in the store of the single member that held it (carrying it
// into a cluster is #3273's), so booting on would strand the batches with a
// warning each boot. The error says to drain on a single member first.
func TestAClusteredMemberRefusesToBootOverAnOldStreamHoldingBatches(t *testing.T) {
	r := newLedgerRig(t)
	dir := t.TempDir()
	legacyInstall(t, r, dir, 1)

	ports := routePorts(t, 2)
	routes := []string{fmt.Sprintf("127.0.0.1:%d", ports[0]), fmt.Sprintf("127.0.0.1:%d", ports[1])}
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1, StoreDir: dir, NodeName: "node-0",
		Cluster: bus.ClusterConfig{Name: "og-test", Host: "127.0.0.1", Port: ports[0], Routes: routes, Secret: clusterSecret}}, r.gw)
	if err == nil {
		srv.Shutdown()
		t.Fatal("a clustered member booted over a store holding batches in an earlier release's stream")
	}
	for _, want := range []string{"OG_TELEMETRY", "single member", "#3273"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}

	// Booted once as a single member, the stream is drained and deleted, and the
	// same store then boots clustered.
	single, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1, StoreDir: dir}, r.gw)
	if err != nil {
		t.Fatalf("drain on a single member: %v", err)
	}
	single.Shutdown()
	// This boot binds, so it takes fresh ports, picked again if one is lost
	// before it binds (#3372); the refused boot above never bound its ports.
	var srvs []*bus.Server
	onFreshPorts(t, 2, func(ports []int) error {
		routes := []string{fmt.Sprintf("127.0.0.1:%d", ports[0]), fmt.Sprintf("127.0.0.1:%d", ports[1])}
		srvs = make([]*bus.Server, 2)
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i := range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				store := t.TempDir()
				if i == 0 {
					store = dir
				}
				srvs[i], errs[i] = bus.New(bus.Config{Host: "127.0.0.1", Port: -1, StoreDir: store, NodeName: fmt.Sprintf("node-%d", i),
					Cluster: bus.ClusterConfig{Name: "og-test", Host: "127.0.0.1", Port: ports[i], Routes: routes, Secret: clusterSecret}}, r.gw)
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
				return fmt.Errorf("start member %d over the drained store: %w", i, err)
			}
		}
		return nil
	})
	for i := range srvs {
		defer srvs[i].Shutdown()
	}
}

// A clustered member runs no JetStream either, and over a stream with nothing
// stored in it boots anyway: there is nothing to strand. It says the stream is
// still on disk, and leaves it, so nothing captures the telemetry subject and
// nothing is deleted.
func TestAClusteredMemberRunsNoJetStreamAndWarnsOverAnEmptyOldStream(t *testing.T) {
	r := newLedgerRig(t)
	dir := t.TempDir()
	legacyInstall(t, r, dir)

	sink := &syncBuffer{}
	prior := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(sink, nil)))
	defer slog.SetDefault(prior)

	var srvs []*bus.Server
	onFreshPorts(t, 2, func(ports []int) error {
		routes := []string{fmt.Sprintf("127.0.0.1:%d", ports[0]), fmt.Sprintf("127.0.0.1:%d", ports[1])}
		srvs = make([]*bus.Server, 2)
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i := range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				store := t.TempDir()
				if i == 0 {
					store = dir
				}
				srvs[i], errs[i] = bus.New(bus.Config{Host: "127.0.0.1", Port: -1, StoreDir: store, NodeName: fmt.Sprintf("node-%d", i),
					Cluster: bus.ClusterConfig{Name: "og-test", Host: "127.0.0.1", Port: ports[i], Routes: routes, Secret: clusterSecret}}, r.gw)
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
				return fmt.Errorf("start member %d: %w", i, err)
			}
		}
		return nil
	})
	defer func() {
		for _, s := range srvs {
			s.Shutdown()
		}
	}()
	for i, s := range srvs {
		if s.JetStreamEnabled() {
			t.Errorf("clustered member %d runs JetStream", i)
		}
	}
	sink.mu.Lock()
	logs := sink.buf.String()
	sink.mu.Unlock()
	for _, want := range []string{"level=WARN", "OG_TELEMETRY", "clustered"} {
		if !strings.Contains(logs, want) {
			t.Errorf("no warning naming %q:\n%s", want, bytes.TrimSpace([]byte(logs)))
		}
	}
}
