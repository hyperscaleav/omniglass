package bus_test

import (
	"io"
	"net"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/protobuf/proto"

	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// pgRelay is a TCP relay in front of Postgres that a test can take down (every
// connection cut, every new one refused) and bring back: a database that is away.
type pgRelay struct {
	ln       net.Listener
	upstream string
	mu       sync.Mutex
	down     bool
	conns    []net.Conn
}

func newPGRelay(t *testing.T, upstream string) *pgRelay {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := &pgRelay{ln: ln, upstream: upstream}
	t.Cleanup(func() { _ = ln.Close(); r.set(true) })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			r.mu.Lock()
			if r.down {
				r.mu.Unlock()
				_ = c.Close()
				continue
			}
			up, err := net.Dial("tcp", r.upstream)
			if err != nil {
				r.mu.Unlock()
				_ = c.Close()
				continue
			}
			r.conns = append(r.conns, c, up)
			r.mu.Unlock()
			go func() { _, _ = io.Copy(up, c); _ = up.Close(); _ = c.Close() }()
			go func() { _, _ = io.Copy(c, up); _ = up.Close(); _ = c.Close() }()
		}
	}()
	return r
}

func (r *pgRelay) set(down bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.down = down
	if down {
		for _, c := range r.conns {
			_ = c.Close()
		}
		r.conns = nil
	}
}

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
	relay := newPGRelay(t, u.Host)
	u.Host = relay.ln.Addr().String()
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

	relay.set(true)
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
	relay.set(false)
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
