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

// Before 1.0 the server trusts no data from an outpost on another release
// (#3403): it refuses the batch for good and saves nothing. An outpost too old
// to say its release is refused too. One on the server's release lands.
func TestTelemetryFromAnotherReleaseIsNotSaved(t *testing.T) {
	t.Parallel()
	r := newLedgerRig(t)
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1, Release: "v0.2.0"}, r.gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	nc := r.connect(t, srv)

	if w := sendAs(t, nc, r.ledgered(1, 0), "rel-old", "v0.1.0"); w != collection.AckRefused {
		t.Errorf("another release: the server said %q, want %q", w, collection.AckRefused)
	}
	if w := sendAs(t, nc, r.ledgered(1, 0), "rel-none", ""); w != collection.AckRefused {
		t.Errorf("no release: the server said %q, want %q", w, collection.AckRefused)
	}
	if n := r.receipts(t); n != 0 {
		t.Fatalf("%d batches saved from an outpost on another release", n)
	}
	if w := sendAs(t, nc, r.ledgered(1, 0), "rel-same", "0.2.0"); collection.AckResult([]byte(w)) != nil {
		t.Errorf("the same release: the server said %q, want it landed", w)
	}
	if n := r.receipts(t); n != 1 {
		t.Fatalf("%d batches saved from an outpost on the server's release, want 1", n)
	}
}
