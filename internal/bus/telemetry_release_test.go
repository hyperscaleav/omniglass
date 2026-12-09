package bus_test

import (
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/protobuf/proto"

	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/collection"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
)

// sendAs sends ev as an outpost on release does, and reads the server's word.
func sendAs(t *testing.T, nc *nats.Conn, ev *ogv1.TelemetryBatch, id, release string) string {
	t.Helper()
	b, err := proto.Marshal(ev)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	m := nats.NewMsg(collection.TelemetrySubject(ledgerOutpost))
	m.Data = b
	m.Header.Set(jetstream.MsgIDHeader, id)
	if release != "" {
		m.Header.Set(collection.ReleaseHeader, release)
	}
	reply, err := nc.RequestMsg(m, 10*time.Second)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	return string(reply.Data)
}

// The server takes no data from an outpost on a version it does not work with
// (#3403): it answers paused, so the outpost holds the batch, and saves
// nothing. An outpost too old to say its version is paused too. One a patch
// apart lands.
func TestTelemetryFromAnIncompatibleOutpostIsHeldNotSaved(t *testing.T) {
	t.Parallel()
	r := newLedgerRig(t)
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1, Release: "v0.2.0"}, r.gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	nc := r.connect(t, srv)

	if w := sendAs(t, nc, r.ledgered(1, 0), "rel-old", "v0.1.0"); w != collection.AckPaused {
		t.Errorf("another release: the server said %q, want %q", w, collection.AckPaused)
	}
	if w := sendAs(t, nc, r.ledgered(1, 0), "rel-none", ""); w != collection.AckPaused {
		t.Errorf("no release: the server said %q, want %q", w, collection.AckPaused)
	}
	if n := r.receipts(t); n != 0 {
		t.Fatalf("%d batches saved from an outpost on another release", n)
	}
	if w := sendAs(t, nc, r.ledgered(1, 0), "rel-patch", "0.2.4"); collection.AckResult([]byte(w)) != nil {
		t.Errorf("a patch apart: the server said %q, want it landed", w)
	}
	if n := r.receipts(t); n != 1 {
		t.Fatalf("%d batches saved from an outpost on the server's release, want 1", n)
	}
}

// Every worklist reply names the server's version, served or refused, so the
// outpost can tell for itself whether the two work together (#3403).
func TestAWorklistReplyNamesTheServerVersion(t *testing.T) {
	t.Parallel()
	r := newLedgerRig(t)
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1, Release: "v0.2.0"}, r.gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	nc := r.connect(t, srv)
	for _, own := range []string{"v0.2.1", "v0.1.0"} {
		m := nats.NewMsg(collection.WorklistSubject(ledgerOutpost))
		m.Header.Set(collection.ReleaseHeader, own)
		reply, err := nc.RequestMsg(m, 10*time.Second)
		if err != nil {
			t.Fatalf("pull as %s: %v", own, err)
		}
		if got := reply.Header.Get(collection.ServerReleaseHeader); got != "v0.2.0" {
			t.Errorf("pull as %s: the reply names %q, want v0.2.0", own, got)
		}
	}
}
