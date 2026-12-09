package outpost

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/delivery"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
	"google.golang.org/protobuf/proto"
)

// The spool on disk (#3413): an outpost keeps what it could not send through a
// restart or an upgrade, and sends it once a server takes it.

// diskSpool is a spool over the folder dir, carrying what an earlier run left.
func diskSpool(t *testing.T, dir string, pub *stubPublisher) *telemetrySpool {
	t.Helper()
	st, carried, problems := openStore(t, dir)
	if len(problems) != 0 {
		t.Fatalf("problems reading the spool folder: %v", problems)
	}
	s := newTelemetrySpool(collection.TelemetrySubject("edge-1"), "edge-1", pub.publish)
	s.useStore(st, carried)
	return s
}

// ledgerOf is the delivery ledger a shipped batch carries.
func ledgerOf(t *testing.T, data []byte) *ogv1.DeliveryLedger {
	t.Helper()
	var ev ogv1.TelemetryBatch
	if err := proto.Unmarshal(data, &ev); err != nil {
		t.Fatalf("decode a shipped batch: %v", err)
	}
	return ev.GetLedger()
}

// A batch no server took before the outpost stopped is sent by the next run,
// under its own id and with its own bytes, so a server that did commit it
// holds the second send to a no-op. Once a server has it, it is gone from disk.
func TestAHeldBatchOutlivesARestart(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pub := &stubPublisher{down: true}
	first := diskSpool(t, dir, pub)
	if err := first.send(selfLog("held across a restart")); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, first)
	if first.pending() != 1 || len(pub.shipped) != 0 {
		t.Fatalf("pending %d, shipped %d: want the batch held", first.pending(), len(pub.shipped))
	}
	sentBefore := pub.attempts[0]
	first.store.close() // the outpost stops without draining

	pub.setDown(false)
	second := diskSpool(t, dir, pub)
	if second.pending() != 1 {
		t.Fatalf("the next run carried %d batches, want 1", second.pending())
	}
	tick(t, second)
	if len(pub.shipped) != 1 {
		t.Fatalf("shipped %d batches after the restart, want 1", len(pub.shipped))
	}
	got := pub.shipped[0]
	if got.id != sentBefore.id || !bytes.Equal(got.data, sentBefore.data) {
		t.Fatalf("the carried batch went out as %s with other bytes; want id %s and the bytes it was minted with", got.id, sentBefore.id)
	}
	second.store.close()
	if _, carried, _ := openStore(t, dir); len(carried) != 0 {
		t.Fatalf("%d batches still on disk once the server had them", len(carried))
	}
}

// A batch on disk is not also kept in memory: the queue holds what the spool
// needs to send it, and reads the bytes when it does.
func TestABatchOnDiskIsNotHeldInMemory(t *testing.T) {
	t.Parallel()
	pub := &stubPublisher{down: true}
	s := diskSpool(t, t.TempDir(), pub)
	for i := 0; i < 3; i++ {
		if err := s.send(selfLog("line")); err != nil {
			t.Fatal(err)
		}
	}
	waitIdle(t, s)
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.queue) != 3 {
		t.Fatalf("queued %d, want 3", len(s.queue))
	}
	for _, b := range s.queue {
		if b.data != nil || !b.onDisk || b.size == 0 {
			t.Fatalf("queued batch %s: %d bytes in memory, on disk %v, size %d", b.id, len(b.data), b.onDisk, b.size)
		}
	}
	if s.bytes == 0 {
		t.Fatal("the spool counts no bytes held")
	}
}

// A carried batch belongs to the run that minted it, so the new run's ledger
// starts fresh: its first batch resolves against its own seqs, not the
// carried ones (#1641).
func TestACarriedBatchLeavesTheNewRunsLedgerAlone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pub := &stubPublisher{down: true}
	first := diskSpool(t, dir, pub)
	for i := 0; i < 3; i++ {
		if err := first.send(selfLog("old run")); err != nil {
			t.Fatal(err)
		}
	}
	waitIdle(t, first)
	first.store.close()

	second := diskSpool(t, dir, pub)
	if err := second.send(selfLog("new run")); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, second)
	pub.mu.Lock()
	last := pub.attempts[len(pub.attempts)-1]
	pub.mu.Unlock()
	if l := ledgerOf(t, last.data); l.GetSeq() != 1 || l.GetResolved() != 0 {
		t.Fatalf("the new run's first batch is seq %d resolved %d, want seq 1 resolved 0", l.GetSeq(), l.GetResolved())
	}
	pub.setDown(false)
	tick(t, second)
	if second.pending() != 0 {
		t.Fatalf("%d batches still held", second.pending())
	}
}

// A carried batch dropped at a cap is told as lost on the new run's ledger,
// since its seqs are not the new run's to name, and its file is removed.
func TestADroppedCarriedBatchIsCountedAsLost(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pub := &stubPublisher{down: true}
	first := diskSpool(t, dir, pub)
	if err := first.send(selfLog("old run")); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, first)
	first.mu.Lock()
	carriedID := first.queue[0].id
	first.mu.Unlock()
	first.store.close()

	second := diskSpool(t, dir, pub)
	second.mu.Lock()
	second.maxBatches = 1
	second.mu.Unlock()
	// One batch at a time, with the shipper stopped in between, so the cap
	// never meets a batch in flight: the first new batch drops the carried
	// one, and the second drops the first.
	for _, m := range []string{"new run", "next"} {
		if err := second.send(selfLog(m)); err != nil {
			t.Fatal(err)
		}
		waitIdle(t, second)
	}
	var in, out float64
	for _, r := range second.takeFigures().flow.Readings() {
		if r.Instance == string(delivery.Log) {
			switch r.Key {
			case writerclass.DeliveryInCount:
				in = r.Value
			case writerclass.DeliveryOutCount:
				out = r.Value
			}
		}
	}
	if in != 2 || out != 0 {
		t.Fatalf("log items in %v, out %v; want the two dropped items in and none out", in, out)
	}
	second.mu.Lock()
	held := len(second.queue)
	second.mu.Unlock()
	files, err := filepath.Glob(filepath.Join(dir, "*"+spoolSuffix))
	if err != nil {
		t.Fatal(err)
	}
	if held != 1 || len(files) != 1 {
		t.Fatalf("%d batches held and %d files on disk, want only the new run's last batch", held, len(files))
	}

	// A drop is named by the batches minted after it: one more batch, sent
	// once the server is back, carries the loss.
	second.mu.Lock()
	second.maxBatches = 10
	second.mu.Unlock()
	pub.setDown(false)
	if err := second.send(selfLog("after")); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, second)
	tick(t, second)
	pub.mu.Lock()
	shipped := append([]publishAttempt(nil), pub.shipped...)
	pub.mu.Unlock()
	for _, a := range shipped {
		if a.id == carriedID {
			t.Fatal("the dropped carried batch was sent")
		}
	}
	l := ledgerOf(t, shipped[len(shipped)-1].data)
	for _, r := range l.GetDropped() {
		if r.GetToSeq() >= l.GetSeq() {
			t.Fatalf("the new run names a dropped run past its own seqs: %v", r)
		}
	}
	var lost uint64
	for _, c := range l.GetLost() {
		if c.GetCause() == string(delivery.SpoolOverflow) {
			lost += c.GetCount()
		}
	}
	if lost != 1 {
		t.Fatalf("lost at the cap = %d, want the carried batch's 1 item", lost)
	}
}

// A batch whose file is gone or damaged when its turn comes cannot be sent.
// It is dropped and counted as unreadable, and the batches behind it go on.
func TestABatchThatCannotBeReadBackIsDroppedAndTheRestGoOn(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pub := &stubPublisher{down: true}
	s := diskSpool(t, dir, pub)
	for _, m := range []string{"lost file", "fine"} {
		if err := s.send(selfLog(m)); err != nil {
			t.Fatal(err)
		}
	}
	waitIdle(t, s)
	s.mu.Lock()
	head := s.queue[0]
	s.mu.Unlock()
	if err := os.Remove(s.store.(*diskStore).path(head)); err != nil {
		t.Fatal(err)
	}
	pub.setDown(false)
	tick(t, s)
	if s.pending() != 0 || len(pub.shipped) != 1 {
		t.Fatalf("pending %d, shipped %d: want the unreadable batch dropped and the next one sent", s.pending(), len(pub.shipped))
	}
	// The batches minted after the drop name it.
	if err := s.send(selfLog("after")); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, s)
	var lost bool
	for _, r := range ledgerOf(t, pub.shipped[1].data).GetDropped() {
		lost = lost || r.GetCause() == string(delivery.SpoolUnreadable)
	}
	if !lost {
		t.Fatal("the next batch does not name the unreadable one as dropped")
	}
}

// A held batch whose file is damaged by the time its turn comes is counted as
// lost, so its file is moved to unreadable/: left in place, the next start
// would read it again and send or count it a second time.
func TestAnUnreadableBatchFileIsSetAside(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pub := &stubPublisher{down: true}
	s := diskSpool(t, dir, pub)
	if err := s.send(selfLog("damaged")); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, s)
	s.mu.Lock()
	head := s.queue[0]
	s.mu.Unlock()
	path := s.store.(*diskStore).path(head)
	if err := os.WriteFile(path, []byte("not a batch"), 0o600); err != nil {
		t.Fatal(err)
	}
	pub.setDown(false)
	tick(t, s)
	if s.pending() != 0 {
		t.Fatalf("pending %d, want the damaged batch dropped", s.pending())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the damaged file is still in the folder (%v)", err)
	}
	if _, err := os.Stat(filepath.Join(dir, asideDir, filepath.Base(path))); err != nil {
		t.Fatalf("the damaged file was not moved to %s: %v", asideDir, err)
	}
}

// The age cap counts from when a batch was first queued, not from the
// restart, so a batch carried over many restarts still ages out on time and
// never outlives the server's receipt.
func TestACarriedBatchAgesFromWhenItWasQueued(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pub := &stubPublisher{down: true}
	first := diskSpool(t, dir, pub)
	t0 := time.Now()
	first.now = func() time.Time { return t0 }
	if err := first.send(selfLog("old")); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, first)
	first.store.close()

	second := diskSpool(t, dir, pub)
	second.now = func() time.Time { return t0.Add(maxSpoolAge + time.Minute) }
	tick(t, second)
	if second.pending() != 0 {
		t.Fatalf("%d batches held past the age cap", second.pending())
	}
}
