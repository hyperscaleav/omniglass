package bus_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/tail"
)

// #4433: a batch lands on one server, and the page showing its values may be
// connected to another. The check time reaches that server's tail over the bus.
func TestAReadAgainReachesAPageOnAnotherServer(t *testing.T) {
	r, other, comp := newObservedRig(t)
	srvs := startClusterOf(t, []bus.Store{r.gw, other}, "")
	t.Cleanup(func() {
		for _, s := range srvs {
			s.Shutdown()
		}
	})
	// The notice is a plain publish: the first server sends it on only once it
	// knows the second one listens, and settled routes do not say it does
	// (#4517: one route of the pool can be up while the one that carries this
	// subject is not).
	waitForInterest(t, srvs, bus.ObservedSubject, 2)

	hub := other.ViewTail()
	t.Cleanup(hub.WatchObserved([]string{comp}))
	from := hub.Cursor()

	at := time.Now().UTC().Add(-time.Minute)
	landReachable(t, r, at)
	landReachable(t, r, at.Add(30*time.Second))

	waitObserved(t, hub, from, comp)
}

// #4517: the notice is not kept or sent again. A server the sender does not
// know yet never gets it, and the next check is what brings the page up to date,
// the cost of a lost message observed.go accepts.
func TestAReadAgainMissedByAServerStillJoiningIsSentByTheNextCheck(t *testing.T) {
	r, other, comp := newObservedRig(t)
	ca := newBusCA(t)
	// Every route port is the server's pick, so none can be lost between
	// picking and binding (#3372). The first node's one route leads nowhere;
	// the second dials the first.
	start := func(name, route string, store bus.Store) *bus.Server {
		t.Helper()
		s, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1, StoreDir: t.TempDir(), CA: ca, NodeName: name,
			Cluster: bus.ClusterConfig{Name: "og-test", Host: "127.0.0.1", Port: -1, Routes: []string{route}, Secret: clusterSecret}}, store)
		if err != nil {
			t.Fatalf("start %s: %v", name, err)
		}
		t.Cleanup(s.Shutdown)
		return s
	}
	first := start("node-0", "127.0.0.1:1", r.gw)

	here, there := r.gw.ViewTail(), other.ViewTail()
	t.Cleanup(here.WatchObserved([]string{comp}))
	t.Cleanup(there.WatchObserved([]string{comp}))
	hereFrom, thereFrom := here.Cursor(), there.Cursor()

	at := time.Now().UTC().Add(-time.Minute)
	landReachable(t, r, at)
	// The notice was sent: the server that landed the reading has it.
	waitObserved(t, here, hereFrom, comp)

	second := start("node-1", first.RouteAddr(), other)
	waitForInterest(t, []*bus.Server{first, second}, bus.ObservedSubject, 2)
	missed, _, err := there.Read(thereFrom, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(missed) != 0 {
		t.Fatalf("a server that joined after the notice heard it: %+v", missed)
	}

	landReachable(t, r, at.Add(30*time.Second))
	waitObserved(t, there, thereFrom, comp)
}

// newObservedRig is a ledger rig, a second gateway on its database for a second
// server, and the id of the component whose value the tests read again.
func newObservedRig(t *testing.T) (ledgerRig, *storage.PG, string) {
	t.Helper()
	r := newLedgerRig(t)
	other, err := storage.NewPG(r.ctx, r.dsn)
	if err != nil {
		t.Fatalf("open the second gateway: %v", err)
	}
	t.Cleanup(other.Close)
	var comp string
	if err := r.conn.QueryRow(r.ctx, `select id::text from component where name = 'bar-1'`).Scan(&comp); err != nil {
		t.Fatal(err)
	}
	return r, other, comp
}

// landReachable lands, on the rig's gateway, one reading of bar-1's
// reachability taken at ts.
func landReachable(t *testing.T, r ledgerRig, ts time.Time) {
	t.Helper()
	if _, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: "observed-" + ts.Format(time.RFC3339Nano),
		Writer: storage.OutpostWriter("bar-1", "bar-1-tcp"),
		Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: "bar-1", Key: "endpoint-reachable",
			Instance: "bar-1-tcp", Source: "bar-1-tcp", Value: "up", TS: ts}}}); err != nil {
		t.Fatalf("land: %v", err)
	}
}

// waitObserved waits until hub holds, past from, a notice that a value of the
// component was read again.
func waitObserved(t *testing.T, hub *tail.Hub, from, comp string) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		wake := hub.Wait()
		commits, _, err := hub.Read(from, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range commits {
			for _, row := range c.Rows {
				if row.Key == tail.ChangeObserved && row.OwnerID == comp {
					return
				}
			}
		}
		select {
		case <-wake:
		case <-deadline:
			t.Fatalf("the server never heard the read: %+v", commits)
		}
	}
}
