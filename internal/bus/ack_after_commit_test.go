package bus_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/protobuf/proto"

	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/delivery"
	"github.com/hyperscaleav/omniglass/internal/storage"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
)

// Telemetry acked after the Postgres commit (#3300): an outpost sends a batch
// as a core NATS request and a server in the control-plane queue group replies
// only once the batch's transaction has committed. Real Postgres and real NATS;
// the store wrapper below is the only double, and it only holds a landing at
// a chosen point.

// hookStore holds a landing at a chosen point: before its commit (the landing
// has not run) or after it (the batch is stored and the server has not yet
// replied). A nil hook lands straight through.
type hookStore struct {
	*storage.PG
	before func(ctx context.Context, b storage.IngestBatch) error
	after  func(ctx context.Context, b storage.IngestBatch)
}

func (s *hookStore) LandBatch(ctx context.Context, b storage.IngestBatch) (storage.LandResult, error) {
	if s.before != nil {
		if err := s.before(ctx, b); err != nil {
			return storage.LandResult{}, err
		}
	}
	res, err := s.PG.LandBatch(ctx, b)
	if err == nil && s.after != nil {
		s.after(ctx, b)
	}
	return res, err
}

// requestBatch sends ev as the outpost's spool does: a request on its
// telemetry subject under id, and reads the server's word.
func requestBatch(nc *nats.Conn, ev *ogv1.TelemetryBatch, id string, timeout time.Duration) (string, error) {
	b, err := proto.Marshal(ev)
	if err != nil {
		return "", err
	}
	m := nats.NewMsg(collection.TelemetrySubject(ledgerOutpost))
	m.Data = b
	m.Header.Set(jetstream.MsgIDHeader, id)
	reply, err := nc.RequestMsg(m, timeout)
	if err != nil {
		return "", err
	}
	return string(reply.Data), nil
}

// receipts is how many receipts the ledger rig's boot holds.
func (r ledgerRig) receipts(t *testing.T) int {
	t.Helper()
	var n int
	if err := r.conn.QueryRow(r.ctx, `select count(*) from telemetry_receipt where boot = $1`, ledgerBoot).Scan(&n); err != nil {
		t.Fatalf("count receipts: %v", err)
	}
	return n
}

// The reply is the commit's word: nothing answers while the landing is held
// before its commit, and the batch is stored by the time the reply arrives.
func TestABatchIsAckedOnlyAfterItsCommit(t *testing.T) {
	r := newLedgerRig(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	store := &hookStore{PG: r.gw, before: func(ctx context.Context, _ storage.IngestBatch) error {
		once.Do(func() { close(entered) })
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, store)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	nc := r.connect(t, srv)

	type answer struct {
		word string
		err  error
	}
	got := make(chan answer, 1)
	go func() {
		w, err := requestBatch(nc, r.ledgered(1, 0), "ack-1", 10*time.Second)
		got <- answer{w, err}
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the server never began landing the batch")
	}
	select {
	case a := <-got:
		t.Fatalf("the server answered %q (err %v) before the batch committed", a.word, a.err)
	case <-time.After(500 * time.Millisecond):
	}
	if n := r.receipts(t); n != 0 {
		t.Fatalf("%d receipts while the landing was held before its commit", n)
	}
	close(release)
	a := <-got
	if a.err != nil || a.word != collection.AckOK {
		t.Fatalf("answer = %q, %v; want %q", a.word, a.err, collection.AckOK)
	}
	if n := r.receipts(t); n != 1 {
		t.Fatalf("%d receipts at the moment of the ack, want the batch's one", n)
	}
}

// A batch sent again after it landed is acked and lands nothing: the receipt
// keeps it once, whichever server takes the copy.
func TestACopyOfALandedBatchIsAckedAndLandsNothing(t *testing.T) {
	r := newLedgerRig(t)
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, r.gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	nc := r.connect(t, srv)
	for i := range 3 {
		w, err := requestBatch(nc, r.ledgered(1, 0), "ack-copy", 10*time.Second)
		if err != nil || w != collection.AckOK {
			t.Fatalf("send %d: answer %q, %v; want %q", i+1, w, err, collection.AckOK)
		}
	}
	if n := r.receipts(t); n != 1 {
		t.Fatalf("%d receipts, want 1", n)
	}
	if n := r.logLines(t, "ledger-1"); n != 1 {
		t.Fatalf("the batch's self-log landed %d times, want once", n)
	}
}

// A full landing pool answers busy at once and takes nothing, and the same
// batch sent again once a slot is free lands.
func TestAFullLandingPoolAnswersBusy(t *testing.T) {
	r := newLedgerRig(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	store := &hookStore{PG: r.gw, before: func(ctx context.Context, b storage.IngestBatch) error {
		if b.Ledger == nil || b.Ledger.Seq != 1 {
			return nil
		}
		once.Do(func() { close(entered) })
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1, DBPoolSize: 2}, store)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	if got := srv.IngestSlots(); got != 1 {
		t.Fatalf("landing slots = %d, want 1", got)
	}
	nc := r.connect(t, srv)

	first := make(chan string, 1)
	go func() {
		w, _ := requestBatch(nc, r.ledgered(1, 0), "busy-1", 10*time.Second)
		first <- w
	}()
	<-entered
	start := time.Now()
	w, err := requestBatch(nc, r.ledgered(2, 1), "busy-2", 10*time.Second)
	if err != nil || w != collection.AckBusy {
		t.Fatalf("with the pool full the answer was %q, %v; want %q", w, err, collection.AckBusy)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("busy took %v: a full pool must answer at once, not queue", d)
	}
	if srv.IngestBusy() != 1 {
		t.Fatalf("IngestBusy = %d, want 1", srv.IngestBusy())
	}
	if n := r.receipts(t); n != 0 {
		t.Fatalf("%d receipts while one landing was held and one was refused", n)
	}
	close(release)
	if w := <-first; w != collection.AckOK {
		t.Fatalf("the held landing answered %q", w)
	}
	w, err = requestBatch(nc, r.ledgered(2, 1), "busy-2", 10*time.Second)
	if err != nil || w != collection.AckOK {
		t.Fatalf("the refused batch sent again: %q, %v; want %q", w, err, collection.AckOK)
	}
	if n := r.receipts(t); n != 2 {
		t.Fatalf("%d receipts, want both batches", n)
	}
}

// A request with no batch id has no receipt to keep a retry from landing
// twice, so it is refused for good.
func TestARequestWithNoBatchIDIsRefused(t *testing.T) {
	r := newLedgerRig(t)
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, r.gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	nc := r.connect(t, srv)
	b, _ := proto.Marshal(r.ledgered(1, 0))
	reply, err := nc.Request(collection.TelemetrySubject(ledgerOutpost), b, 5*time.Second)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if string(reply.Data) != collection.AckRefused {
		t.Fatalf("answer = %q, want %q", reply.Data, collection.AckRefused)
	}
	if n := r.receipts(t); n != 0 {
		t.Fatalf("%d receipts for a refused request", n)
	}
}

// The server replies with its full-permission client, so a reply subject
// outside the outpost's own inbox is never honored: the batch is dropped
// unread and nothing is published to the subject it named.
func TestAReplyOutsideTheOutpostsInboxIsNeverHonored(t *testing.T) {
	r := newLedgerRig(t)
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, r.gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	nc := r.connect(t, srv)

	victim, err := nats.Connect(srv.ClientURL(), busca.Trust(srv.CACert()), nats.Token(srv.InternalToken()))
	if err != nil {
		t.Fatal(err)
	}
	defer victim.Close()
	heard := make(chan struct{}, 1)
	if _, err := victim.Subscribe("_INBOX.someone-else.>", func(*nats.Msg) { heard <- struct{}{} }); err != nil {
		t.Fatal(err)
	}
	_ = victim.Flush()

	b, _ := proto.Marshal(r.ledgered(1, 0))
	m := nats.NewMsg(collection.TelemetrySubject(ledgerOutpost))
	m.Data, m.Reply = b, "_INBOX.someone-else.token"
	m.Header.Set(jetstream.MsgIDHeader, "forged-reply")
	if err := nc.PublishMsg(m); err != nil {
		t.Fatal(err)
	}
	_ = nc.Flush()
	select {
	case <-heard:
		t.Fatal("the server published to an inbox that is not the outpost's own")
	case <-time.After(time.Second):
	}
	if n := r.receipts(t); n != 0 {
		t.Fatalf("%d receipts: a batch with a forged reply landed", n)
	}
}

// The loss accounting is the lanes' on the request path (ADR-1641): the same
// landing function writes the same receipts, so a hole, a copy and a batch
// given up read as they did. Each of these is the lane test of the same name
// run over requests.

// requestAll sends each batch as the outpost's spool does, each under its own
// id, and fails unless a server answered ok.
func (r ledgerRig) requestAll(t *testing.T, nc *nats.Conn, batches ...*ogv1.TelemetryBatch) {
	t.Helper()
	for _, b := range batches {
		id := fmt.Sprintf("ledger-batch-%d", b.GetLedger().GetSeq())
		if w, err := requestBatch(nc, b, id, 10*time.Second); err != nil || w != collection.AckOK {
			t.Fatalf("batch %d: answer %q, %v; want %q", b.GetLedger().GetSeq(), w, err, collection.AckOK)
		}
	}
}

// A batch of the boot that never reaches a server reads as missing from its
// neighbors' offsets, and the rest as stored.
func TestAWithheldBatchReadsAsMissingOnTheRequestPath(t *testing.T) {
	r := newLedgerRig(t)
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, r.gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	r.requestAll(t, r.connect(t, srv), r.ledgered(1, 0), r.ledgered(2, 1), r.ledgered(4, 3), r.ledgered(5, 4), r.ledgered(6, 5))

	rows, unsettled := r.read(t)
	if len(unsettled) != 0 {
		t.Fatalf("unsettled %v, want the boot settled", unsettled)
	}
	for _, k := range []delivery.Kind{delivery.Metric, delivery.Log} {
		wantRow(t, rows, k, 5, 4, 0, map[delivery.Outcome]uint64{delivery.Stored: 4, delivery.Missing: 1})
	}
}

// A batch sent again after it landed reads deduplicated beside the ratio,
// and the loss stays 0.
func TestACopyOfALandedBatchReadsAsDeduplicatedOnTheRequestPath(t *testing.T) {
	r := newLedgerRig(t)
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, r.gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	nc := r.connect(t, srv)
	r.requestAll(t, nc, r.ledgered(1, 0), r.ledgered(2, 1), r.ledgered(3, 2), r.ledgered(4, 3), r.ledgered(5, 4), r.ledgered(6, 5))
	r.requestAll(t, nc, r.ledgered(2, 1)) // the copy, under the id the first was sent under

	rows, _ := r.read(t)
	for _, k := range []delivery.Kind{delivery.Metric, delivery.Log} {
		wantRow(t, rows, k, 5, 5, 1, map[delivery.Outcome]uint64{delivery.Stored: 5, delivery.Deduplicated: 1})
	}
}

// A batch whose landing keeps failing is answered retry until the outpost has
// been told a hundred landings failed; then the server records it abandoned and
// acks it, and the items read abandoned, not missing.
func TestABatchThatNeverLandsReadsAsAbandonedOnTheRequestPath(t *testing.T) {
	r := newLedgerRig(t)
	store := &hookStore{PG: r.gw, before: func(_ context.Context, b storage.IngestBatch) error {
		if b.Ledger != nil && b.Ledger.Seq == 3 {
			return errors.New("the database blinked")
		}
		return nil
	}}
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, store)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	nc := r.connect(t, srv)
	r.requestAll(t, nc, r.ledgered(1, 0), r.ledgered(2, 1))

	b, _ := proto.Marshal(r.ledgered(3, 2))
	send := func(attempt string) string {
		m := nats.NewMsg(collection.TelemetrySubject(ledgerOutpost))
		m.Data = b
		m.Header.Set(jetstream.MsgIDHeader, "ledger-batch-3")
		m.Header.Set(collection.AttemptHeader, attempt)
		reply, err := nc.RequestMsg(m, 10*time.Second)
		if err != nil {
			t.Fatalf("attempt %s: %v", attempt, err)
		}
		return string(reply.Data)
	}
	for _, attempt := range []string{"1", "2", "50", "99"} {
		if w := send(attempt); w != collection.AckRetry {
			t.Fatalf("attempt %s: answer %q, want %q", attempt, w, collection.AckRetry)
		}
	}
	if w := send("100"); w != collection.AckOK {
		t.Fatalf("attempt 100: answer %q, want the batch given up and acked (%q)", w, collection.AckOK)
	}
	r.requestAll(t, nc, r.ledgered(4, 3), r.ledgered(5, 4), r.ledgered(6, 5))

	rows, unsettled := r.read(t)
	if len(unsettled) != 0 {
		t.Fatalf("unsettled %v", unsettled)
	}
	for _, k := range []delivery.Kind{delivery.Metric, delivery.Log} {
		wantRow(t, rows, k, 5, 4, 0, map[delivery.Outcome]uint64{delivery.Stored: 4, delivery.Abandoned: 1})
	}
}

// A batch the outpost has no standing to send (it names an owner) is recorded
// refused and acked: the outpost has nothing more to do with it, and the loss
// table says why.
func TestAnOwnerNamingBatchReadsAsRefusedOnTheRequestPath(t *testing.T) {
	r := newLedgerRig(t)
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, r.gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	nc := r.connect(t, srv)
	bad := r.ledgered(2, 1)
	bad.Owner = &ogv1.Owner{Kind: "component", Ref: "bar-1"}
	r.requestAll(t, nc, r.ledgered(1, 0), bad, r.ledgered(3, 2), r.ledgered(4, 3), r.ledgered(5, 4), r.ledgered(6, 5))

	rows, unsettled := r.read(t)
	if len(unsettled) != 0 {
		t.Fatalf("unsettled %v", unsettled)
	}
	for _, k := range []delivery.Kind{delivery.Metric, delivery.Log} {
		wantRow(t, rows, k, 5, 4, 0, map[delivery.Outcome]uint64{delivery.Stored: 4, delivery.RefusedOwner: 1})
	}
}
