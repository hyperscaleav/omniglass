package bus_test

import (
	"context"
	"errors"
	"fmt"
	"github.com/hyperscaleav/omniglass/internal/outpost/identity/identitytest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/protobuf/proto"

	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// An install upgraded from before the ack-after-commit ingest path holds the
// OG_TELEMETRY stream the lanes used, with batches in it. The boot retires it
// before it opens the request subscription: moved off every subject a
// publisher uses, its stored batches landed (once each, by the receipt), and
// the stream deleted once empty (#3300).

// legacyInstall boots a server on dir, leaves it holding a legacy stream with
// the batches stored in it, and stops it, as the old release's last run did.
func legacyInstall(t *testing.T, r ledgerRig, dir string, seqs ...uint64) {
	t.Helper()
	defer bus.ForceJetStream()() // the old release ran JetStream on every boot
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1, StoreDir: dir, CA: r.ca}, r.gw)
	if err != nil {
		t.Fatalf("start the old release's bus: %v", err)
	}
	if err := srv.CreateLegacyTelemetryStream(); err != nil {
		srv.Shutdown()
		t.Fatalf("create the legacy stream: %v", err)
	}
	nc := r.connect(t, srv)
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}
	for _, seq := range seqs {
		b, _ := proto.Marshal(r.ledgered(seq, seq-1))
		if _, err := collection.PublishBatch(r.ctx, js, collection.TelemetrySubject(ledgerOutpost), b, fmt.Sprintf("old-%d", seq), 10*time.Second); err != nil {
			srv.Shutdown()
			t.Fatalf("store batch %d on the stream: %v", seq, err)
		}
	}
	nc.Close()
	srv.Shutdown()
}

// connectURL is the outpost's own connection to the bus at url, under its CA.
func (r ledgerRig) connectURL(t *testing.T, caPEM []byte, url string) *nats.Conn {
	t.Helper()
	nc, err := nats.Connect(url, busca.Trust(caPEM), identitytest.Login(t, url, caPEM, ledgerOutpost, r.token),
		nats.CustomInboxPrefix(collection.InboxPrefix(ledgerOutpost)))
	if err != nil {
		t.Fatalf("outpost connect: %v", err)
	}
	t.Cleanup(nc.Close)
	return nc
}

func streamGone(t *testing.T, srv *bus.Server) bool {
	t.Helper()
	exists, _, _, err := srv.TelemetryStreamState(context.Background())
	if err != nil {
		t.Fatalf("read the stream: %v", err)
	}
	return !exists
}

func TestABootDrainsAndDeletesAnUpgradedInstallsTelemetryStream(t *testing.T) {
	r := newLedgerRig(t)
	dir := t.TempDir()
	legacyInstall(t, r, dir, 1, 2, 3)

	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1, StoreDir: dir, CA: r.ca}, r.gw)
	if err != nil {
		t.Fatalf("boot over the legacy stream: %v", err)
	}
	defer srv.Shutdown()
	nc := r.connect(t, srv)

	if n := r.receipts(t); n != 3 {
		t.Fatalf("%d receipts after the boot, want the 3 stored batches landed", n)
	}
	for seq := 1; seq <= 3; seq++ {
		if n := r.logLines(t, fmt.Sprintf("ledger-%d", seq)); n != 1 {
			t.Fatalf("batch %d landed %d times, want once", seq, n)
		}
	}
	if !streamGone(t, srv) {
		t.Fatal("OG_TELEMETRY is still there after the boot")
	}
	// A request now gets the server's word and nothing else ahead of it.
	m := nats.NewMsg(collection.TelemetrySubject(ledgerOutpost))
	b, _ := proto.Marshal(r.ledgered(4, 3))
	m.Data = b
	m.Header.Set(jetstream.MsgIDHeader, "new-4")
	reply, err := nc.RequestMsg(m, 20*time.Second)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if string(reply.Data) != collection.AckOK {
		t.Fatalf("first reply %q, want %q", reply.Data, collection.AckOK)
	}
}

// A request that reaches the server while it is draining is never answered by
// the stream: the stream is off the subject before the first batch lands, so
// the request meets no responder until the server's own subscription opens,
// and then it gets the server's word. Every stored batch lands once.
func TestARequestDuringTheDrainGetsTheServersAnswerNotTheStreams(t *testing.T) {
	r := newLedgerRig(t)
	dir := t.TempDir()
	legacyInstall(t, r, dir, 1, 2)

	urls := make(chan string, 1)
	defer bus.SetLegacyDrainHook(func(url string) { urls <- url })()

	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	var landed atomic.Int32
	store := &hookStore{PG: r.gw, before: func(ctx context.Context, _ storage.IngestBatch) error {
		once.Do(func() { close(entered) })
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		landed.Add(1)
		return nil
	}}
	booted := make(chan *bus.Server, 1)
	go func() {
		srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1, StoreDir: dir, CA: r.ca}, store)
		if err != nil {
			t.Errorf("boot over the legacy stream: %v", err)
		}
		booted <- srv
	}()
	select {
	case <-entered:
	case <-time.After(30 * time.Second):
		t.Fatal("the drain never began landing")
	}

	nc := r.connectURL(t, r.ca.CertPEM(), <-urls)
	m := nats.NewMsg(collection.TelemetrySubject(ledgerOutpost))
	b, _ := proto.Marshal(r.ledgered(3, 2))
	m.Data = b
	m.Header.Set(jetstream.MsgIDHeader, "during-3")
	if reply, err := nc.RequestMsg(m, 2*time.Second); err == nil {
		t.Fatalf("a request during the drain was answered %q, want no answer until the server opens its subscription", reply.Data)
	}

	close(release)
	srv := <-booted
	if srv == nil {
		t.FailNow()
	}
	defer srv.Shutdown()
	// The subscription's interest reaches the bus a moment after the boot
	// returns; an outpost meeting no responder sends again, as this does.
	var reply *nats.Msg
	var err error
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		reply, err = nc.RequestMsg(m, 20*time.Second)
		if !errors.Is(err, nats.ErrNoResponders) || time.Now().After(deadline) {
			break
		}
	}
	if err != nil {
		t.Fatalf("request after the boot: %v", err)
	}
	if string(reply.Data) != collection.AckOK {
		t.Fatalf("reply %q, want %q", reply.Data, collection.AckOK)
	}
	if n := r.receipts(t); n != 3 {
		t.Fatalf("%d receipts, want the 2 stored batches and the request's, each once", n)
	}
	if !streamGone(t, srv) {
		t.Fatal("OG_TELEMETRY is still there after the boot")
	}
}

// The receipt a stored batch leaves is keyed by the outpost's own subject and
// the batch's id, not the partition the old stream filed it under, so the
// drain's landing and a resend of the same batch meet one receipt.
func TestADrainedBatchsReceiptNamesItsOutpostsOwnSubject(t *testing.T) {
	r := newLedgerRig(t)
	dir := t.TempDir()
	legacyInstall(t, r, dir, 1)

	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1, StoreDir: dir, CA: r.ca}, r.gw)
	if err != nil {
		t.Fatalf("boot over the legacy stream: %v", err)
	}
	defer srv.Shutdown()
	want := collection.TelemetrySubject(ledgerOutpost) + " old-1"
	var n int
	if err := r.conn.QueryRow(r.ctx, `select count(*) from telemetry_receipt where batch_id = $1`, want).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("%d receipts keyed %q, want the drained batch's one", n, want)
	}
}

// A stored batch with no Nats-Msg-Id is keyed under the old stream's creation
// epoch and its sequence, so it lands once with a receipt.
func TestADrainedBatchWithNoIDIsKeyedByTheStreamsEpochAndSequence(t *testing.T) {
	r := newLedgerRig(t)
	dir := t.TempDir()
	restore := bus.ForceJetStream() // the old release ran JetStream on every boot
	old, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1, StoreDir: dir, CA: r.ca}, r.gw)
	restore()
	if err != nil {
		t.Fatalf("start the old release's bus: %v", err)
	}
	if err := old.CreateLegacyTelemetryStream(); err != nil {
		old.Shutdown()
		t.Fatalf("create the legacy stream: %v", err)
	}
	nc := r.connect(t, old)
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := proto.Marshal(r.ledgered(1, 0))
	if _, err := js.Publish(r.ctx, collection.TelemetrySubject(ledgerOutpost), b); err != nil {
		old.Shutdown()
		t.Fatalf("store a batch with no id: %v", err)
	}
	nc.Close()
	old.Shutdown()

	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1, StoreDir: dir, CA: r.ca}, r.gw)
	if err != nil {
		t.Fatalf("boot over the legacy stream: %v", err)
	}
	defer srv.Shutdown()
	var id string
	if err := r.conn.QueryRow(r.ctx, `select batch_id from telemetry_receipt where boot = $1`, ledgerBoot).Scan(&id); err != nil {
		t.Fatalf("read the receipt: %v", err)
	}
	prefix := collection.TelemetrySubject(ledgerOutpost) + " seq:"
	rest, ok := strings.CutPrefix(id, prefix)
	if !ok || strings.HasPrefix(rest, "/") || !strings.HasSuffix(rest, "/1") {
		t.Fatalf("receipt keyed %q, want %q<the stream's creation time>/1", id, prefix)
	}
}

// The drain stops its pull loop and returns only once the loop has let go: a
// drain that runs out its bound with batches still stored takes none after the
// boot returns, so the stream and the store agree on what is left for the next
// boot (#2947, #3302). Landings here are slow enough that the bound falls
// inside the stored batches, and the count of landed batches is read at the
// boot's return and again a while later.
func TestADrainThatRunsOutItsBoundTakesNoBatchAfterTheBootReturns(t *testing.T) {
	r := newLedgerRig(t)
	dir := t.TempDir()
	const stored = 60
	seqs := make([]uint64, stored)
	for i := range seqs {
		seqs[i] = uint64(i + 1)
	}
	legacyInstall(t, r, dir, seqs...)
	defer bus.SetLegacyDrainWait(600 * time.Millisecond)()

	store := &hookStore{PG: r.gw, before: func(ctx context.Context, _ storage.IngestBatch) error {
		time.Sleep(30 * time.Millisecond)
		return nil
	}}
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1, StoreDir: dir, CA: r.ca}, store)
	if err != nil {
		t.Fatalf("boot over the legacy stream: %v", err)
	}
	defer srv.Shutdown()
	atReturn := r.receipts(t)
	if atReturn == 0 || atReturn >= stored {
		t.Fatalf("%d of %d stored batches landed inside the bound, want some and not all (the test needs a drain cut short)", atReturn, stored)
	}
	time.Sleep(time.Second)
	if later := r.receipts(t); later != atReturn {
		t.Fatalf("%d batches landed after the boot returned (%d at the return, %d later): the stop did not hold", later-atReturn, atReturn, later)
	}
	exists, _, msgs, err := srv.TelemetryStreamState(context.Background())
	if err != nil || !exists || msgs != uint64(stored-atReturn) {
		t.Fatalf("stream state exists=%v msgs=%d err=%v, want the stream kept with the %d batches not landed", exists, msgs, err, stored-atReturn)
	}
}

// A landing that is still running when the bound falls finishes before the boot
// returns (#3388). The stop used to trust the pull loop's "closed" signal, which
// can fire while a landing is mid-write, so the boot came back and the batch
// committed after it. Here the first landing is held shut until the bound has
// passed, then released; the boot must wait for it, and the receipt count must
// not change once the boot has returned.
func TestADrainWaitsForALandingInFlightWhenItsBoundFalls(t *testing.T) {
	r := newLedgerRig(t)
	dir := t.TempDir()
	const stored = 5
	seqs := make([]uint64, stored)
	for i := range seqs {
		seqs[i] = uint64(i + 1)
	}
	legacyInstall(t, r, dir, seqs...)
	defer bus.SetLegacyDrainWait(500 * time.Millisecond)()
	defer bus.PauseAfterLaneStop(200 * time.Millisecond)()

	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	store := &hookStore{PG: r.gw, before: func(ctx context.Context, _ storage.IngestBatch) error {
		once.Do(func() {
			close(started)
			<-release
		})
		return nil
	}}
	booted := make(chan error, 1)
	go func() {
		srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1, StoreDir: dir, CA: r.ca}, store)
		if err == nil {
			defer srv.Shutdown()
		}
		booted <- err
		if err == nil {
			<-release
		}
	}()
	<-started
	// Let the bound fall and the stop begin while the landing is held.
	select {
	case err := <-booted:
		t.Fatalf("the boot returned (err=%v) while a landing was still in flight", err)
	case <-time.After(1500 * time.Millisecond):
	}
	if n := r.receipts(t); n != 0 {
		t.Fatalf("%d batches landed while the first was held", n)
	}
	close(release)
	if err := <-booted; err != nil {
		t.Fatalf("boot over the legacy stream: %v", err)
	}
	atReturn := r.receipts(t)
	time.Sleep(500 * time.Millisecond)
	if later := r.receipts(t); later != atReturn {
		t.Fatalf("%d batches landed after the boot returned", later-atReturn)
	}
}
