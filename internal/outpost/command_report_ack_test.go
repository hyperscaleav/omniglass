package outpost

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
)

// The command report as a request (#3303): sent again until a server says it
// recorded it. The server's recording is in internal/bus; here a responder
// stands in for the servers, answering each request as the test scripts.

// statusResponder answers each request on edge's status subject with the
// next scripted word; an empty word is a request the server never answers
// (dropped in transit, or its server killed).
type statusResponder struct {
	mu    sync.Mutex
	words []string
	seen  int
}

func (r *statusResponder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.seen
}

func startStatusResponder(t *testing.T, words ...string) (*nats.Conn, *statusResponder) {
	t.Helper()
	ns, err := server.NewServer(&server.Options{Host: "127.0.0.1", Port: -1, NoLog: true, NoSigs: true})
	if err != nil {
		t.Fatal(err)
	}
	ns.Start()
	t.Cleanup(ns.Shutdown)
	if !ns.ReadyForConnections(10 * time.Second) {
		t.Fatal("nats-server not ready")
	}
	nc, err := nats.Connect(ns.ClientURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nc.Close)
	r := &statusResponder{words: words}
	if _, err := nc.Subscribe(collection.CommandStatusSubject("edge"), func(m *nats.Msg) {
		r.mu.Lock()
		i := r.seen
		r.seen++
		r.mu.Unlock()
		if i < len(r.words) && r.words[i] != "" {
			_ = m.Respond([]byte(r.words[i]))
		}
	}); err != nil {
		t.Fatal(err)
	}
	if err := nc.Flush(); err != nil {
		t.Fatal(err)
	}
	return nc, r
}

func shortReportRetry(t *testing.T, timeout, budget time.Duration) {
	t.Helper()
	pt, pb := commandReportTimeout, commandReportBudget
	commandReportTimeout, commandReportBudget = timeout, budget
	t.Cleanup(func() { commandReportTimeout, commandReportBudget = pt, pb })
}

// A report whose first delivery is dropped, and whose second a server could not
// record, is sent a third time and acked: three requests, one ack.
func TestACommandReportIsSentAgainUntilAServerRecordsIt(t *testing.T) {
	// Serial: shortReportRetry shortens the package's command report timing.
	shortReportRetry(t, 100*time.Millisecond, 30*time.Second)
	nc, resp := startStatusResponder(t, "", collection.AckRetry, collection.AckOK)
	if err := reportCommandStatus(context.Background(), nc, "edge", []byte(`{"id":7}`), commandReportTimeout, func() float64 { return 0 }); err != nil {
		t.Fatalf("report: %v", err)
	}
	if got := resp.count(); got != 3 {
		t.Fatalf("%d requests, want the dropped one, the one answered retry, and the one acked", got)
	}
}

// A server's refusal is final: sending it again changes nothing.
func TestARefusedCommandReportIsNotSentAgain(t *testing.T) {
	// Serial: shortReportRetry shortens the package's command report timing.
	shortReportRetry(t, 100*time.Millisecond, 30*time.Second)
	nc, resp := startStatusResponder(t, collection.AckRefused, collection.AckOK)
	err := reportCommandStatus(context.Background(), nc, "edge", []byte(`{"id":7}`), commandReportTimeout, func() float64 { return 0 })
	if !errors.Is(err, collection.ErrAckRefused) {
		t.Fatalf("err = %v, want the refusal", err)
	}
	if got := resp.count(); got != 1 {
		t.Fatalf("%d requests after a refusal, want 1", got)
	}
}

// With no server answering, the report is sent again until its budget is
// spent, then given up on: the command's redelivery is the next try.
func TestACommandReportGivesUpWhenItsBudgetIsSpent(t *testing.T) {
	// Serial: shortReportRetry shortens the package's command report timing.
	shortReportRetry(t, 20*time.Millisecond, 400*time.Millisecond)
	nc, resp := startStatusResponder(t)
	start := time.Now()
	if err := reportCommandStatus(context.Background(), nc, "edge", []byte(`{"id":7}`), commandReportTimeout, func() float64 { return 0 }); err == nil {
		t.Fatal("an unanswered report returned nil")
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("took %v, want it bounded by its budget", took)
	}
	if got := resp.count(); got < 2 {
		t.Fatalf("%d requests, want it sent again", got)
	}
}
