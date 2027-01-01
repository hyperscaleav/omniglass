package bus_test

import (
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/protobuf/proto"

	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/nettest"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A database that is away is never the batch's fault: the server answers busy,
// which the outpost does not count, however many times it is asked; the batch
// is never abandoned (past the bound a failed landing would be), and it lands
// once the database returns (#3300).
func TestADatabaseThatIsAwayLosesNothingPastTheAbandonBound(t *testing.T) {
	r := newLedgerRig(t)
	u, err := url.Parse(r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	relay := nettest.NewRelay(t, u.Host)
	u.Host = relay.Addr()
	via, err := storage.NewPG(r.ctx, u.String())
	if err != nil {
		t.Fatalf("open the gateway through the relay: %v", err)
	}
	t.Cleanup(via.Close)
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, via)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	nc := r.connect(t, srv)

	relay.Down(true)
	b, _ := proto.Marshal(r.ledgered(1, 0))
	send := func(attempt string) string {
		m := nats.NewMsg(collection.TelemetrySubject(ledgerOutpost))
		m.Data = b
		m.Header.Set(jetstream.MsgIDHeader, "db-away-1")
		m.Header.Set(collection.AttemptHeader, attempt)
		reply, err := nc.RequestMsg(m, 60*time.Second)
		if err != nil {
			t.Fatalf("attempt %s: %v", attempt, err)
		}
		return string(reply.Data)
	}
	// An outpost already told 100 landings failed (the abandon bound) asks
	// again with the database away: not abandoned, not acked.
	for _, attempt := range []string{"1", "100", "250"} {
		if w := send(attempt); w != collection.AckBusy {
			t.Fatalf("attempt %s with the database away: answer %q, want %q", attempt, w, collection.AckBusy)
		}
	}
	if n := r.receipts(t); n != 0 {
		t.Fatalf("%d receipts while the database was away", n)
	}
	relay.Down(false)
	deadline := time.Now().Add(30 * time.Second)
	for {
		w := send("250")
		if w == collection.AckOK {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the batch never landed once the database returned: %q", w)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if n := r.receipts(t); n != 1 {
		t.Fatalf("%d receipts, want the batch landed once", n)
	}
	if n := r.logLines(t, "ledger-1"); n != 1 {
		t.Fatalf("the batch's self-log landed %d times, want once", n)
	}
}

// relayRig is a bus server whose database is reached through a relay a test
// can cut or black-hole.
func relayRig(t *testing.T) (r ledgerRig, relay *nettest.Relay, srv *bus.Server, nc *nats.Conn) {
	t.Helper()
	r = newLedgerRig(t)
	u, err := url.Parse(r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	relay = nettest.NewRelay(t, u.Host)
	u.Host = relay.Addr()
	via, err := storage.NewPG(r.ctx, u.String())
	if err != nil {
		t.Fatalf("open the gateway through the relay: %v", err)
	}
	t.Cleanup(via.Close)
	srv, err = bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, via)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	t.Cleanup(srv.Shutdown)
	return r, relay, srv, r.connect(t, srv)
}

func ledgerRequest(t *testing.T, r ledgerRig, nc *nats.Conn, id, attempt string, wait time.Duration) (string, time.Duration) {
	t.Helper()
	b, _ := proto.Marshal(r.ledgered(1, 0))
	m := nats.NewMsg(collection.TelemetrySubject(ledgerOutpost))
	m.Data = b
	m.Header.Set(jetstream.MsgIDHeader, id)
	m.Header.Set(collection.AttemptHeader, attempt)
	start := time.Now()
	reply, err := nc.RequestMsg(m, wait)
	if err != nil {
		t.Fatalf("request %s: %v after %s", id, err, time.Since(start))
	}
	return string(reply.Data), time.Since(start)
}

// A database black-holed at the network never errors: the landing is bounded
// by its own deadline, answers, and frees its slot, so the outpost is not held
// to the OS TCP timeout and the next batch can land (#3300).
func TestALandingAgainstABlackHoledDatabaseIsBoundedAndFreesItsSlot(t *testing.T) {
	r, relay, srv, nc := relayRig(t)
	restore := bus.SetLandDeadline(500 * time.Millisecond)
	defer restore()
	relay.Blackhole(true)
	slots := srv.IngestSlots()
	for i := 0; i <= slots; i++ { // more requests than slots: each must release its slot
		w, took := ledgerRequest(t, r, nc, fmt.Sprintf("hole-%d", i), "1", 20*time.Second)
		if took > 10*time.Second {
			t.Fatalf("request %d answered after %s, want within the landing deadline", i, took)
		}
		// Retry is a landing that took a slot and ran out of time; busy would
		// be a request that found every slot still held.
		if w != collection.AckRetry {
			t.Fatalf("request %d answered %q, want %q", i, w, collection.AckRetry)
		}
	}
	// The short deadline is only for the black hole (#4531).
	restore()
	// Lifting the black hole is not enough for a connection that was in use
	// during it. The relay threw its query away, so it waits on an answer that
	// cannot come, for as long as the query's own deadline: minutes, for the
	// server's housekeeping. Enough of those hold the whole pool, and the landing
	// gets no connection. Real TCP would send the lost bytes again, and a proxy or
	// firewall that lost its state would drop the connection, which is what Down
	// does here.
	relay.Blackhole(false)
	relay.Down(true)
	relay.Down(false)
	deadline := time.Now().Add(time.Minute)
	for {
		w, _ := ledgerRequest(t, r, nc, "hole-0", "1", time.Minute)
		if w == collection.AckOK {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the batch never landed once the network returned: %q", w)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if n := r.receipts(t); n != 1 {
		t.Fatalf("%d receipts, want one", n)
	}
}
