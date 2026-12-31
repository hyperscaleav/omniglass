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
	r := newLedgerRig(t)
	other, err := storage.NewPG(r.ctx, r.dsn)
	if err != nil {
		t.Fatalf("open the second gateway: %v", err)
	}
	t.Cleanup(other.Close)
	srvs := startClusterOf(t, []bus.Store{r.gw, other}, "")
	t.Cleanup(func() {
		for _, s := range srvs {
			s.Shutdown()
		}
	})

	var comp string
	if err := r.conn.QueryRow(r.ctx, `select id::text from component where name = 'bar-1'`).Scan(&comp); err != nil {
		t.Fatal(err)
	}
	hub := other.ViewTail()
	t.Cleanup(hub.WatchObserved([]string{comp}))
	from := hub.Cursor()

	at := time.Now().UTC().Add(-time.Minute)
	for _, ts := range []time.Time{at, at.Add(30 * time.Second)} {
		if _, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: "observed-" + ts.Format(time.RFC3339Nano),
			Writer: storage.OutpostWriter("bar-1", "bar-1-tcp"),
			Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: "bar-1", Key: "endpoint-reachable",
				Instance: "bar-1-tcp", Source: "bar-1-tcp", Value: "up", TS: ts}}}); err != nil {
			t.Fatalf("land: %v", err)
		}
	}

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
			t.Fatalf("the other server never heard the read: %+v", commits)
		}
	}
}
