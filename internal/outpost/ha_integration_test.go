package outpost_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/delivery"
	"github.com/hyperscaleav/omniglass/internal/labfootprint"
	"github.com/hyperscaleav/omniglass/internal/outpost"
)

// Telemetry and command status acked after the commit, with servers dying
// (#3300, #3303): an outpost's real spool over a cluster of real servers and
// one real Postgres. A server is killed where a test holds a landing, at a
// point a crash can fall, and the outpost's batches are shown to land once,
// in order, on whoever is left.

// outpostLogs is how many outpost_log rows carry message.
func outpostLogs(t *testing.T, r *outpost.HARig, message string) int {
	t.Helper()
	return r.Count(t, `select count(*) from outpost_log where message = $1`, message)
}

func receiptCount(t *testing.T, r *outpost.HARig) int {
	t.Helper()
	return r.Count(t, `select count(*) from telemetry_receipt where outpost = 'edge-1'`)
}

// A batch whose server dies after the commit but before the reply is sent
// again by the outpost, to the survivor, and lands once: the receipt holds
// the copy to a no-op, and the survivor acks it.
func TestABatchWhoseServerDiesAfterItsCommitLandsOnce(t *testing.T) {
	t.Parallel()
	r := outpost.NewHARig(t, 2, 4)
	committed, hold := make(chan struct{}), make(chan struct{})
	var once sync.Once
	victim := -1 // whichever server the queue group hands the batch to
	r.SetAfter(func(server int, seq uint64, landed bool) {
		if !landed {
			return
		}
		held := false
		once.Do(func() {
			victim, held = server, true
			close(committed)
		})
		if held {
			<-hold // the server is held between its commit and its reply
		}
	})
	r.SendLog(t, "after-commit")
	select {
	case <-committed:
	case <-time.After(15 * time.Second):
		t.Fatal("no server committed the batch")
	}
	// Committed, not yet answered: the outpost still holds the batch.
	if p := r.Pending(); p != 1 {
		t.Fatalf("the spool holds %d batches while the server sits between its commit and its reply, want the batch kept", p)
	}
	r.Kill(victim)
	close(hold)

	r.WaitPending(t, 0, 30*time.Second)
	if n := receiptCount(t, r); n != 1 {
		t.Fatalf("%d receipts, want the batch's one", n)
	}
	if n := outpostLogs(t, r, "after-commit"); n != 1 {
		t.Fatalf("the batch landed %d times, want once", n)
	}
	if got := fmt.Sprint(r.Landed()); got != "[1]" {
		t.Fatalf("batches committed %s, want [1]: the survivor's copy held to a no-op", got)
	}
}

// A batch whose server dies before the commit lands once, on a survivor.
func TestABatchWhoseServerDiesBeforeItsCommitLandsOnASurvivor(t *testing.T) {
	t.Parallel()
	r := outpost.NewHARig(t, 2, 4)
	entered, hold := make(chan struct{}), make(chan struct{})
	var once sync.Once
	victim := -1 // whichever server the queue group hands the batch to
	r.SetBefore(func(server int, seq uint64) error {
		held := false
		once.Do(func() {
			victim, held = server, true
			close(entered)
		})
		if !held {
			return nil
		}
		<-hold
		return errors.New("the process died mid-batch")
	})
	r.SendLog(t, "before-commit")
	select {
	case <-entered:
	case <-time.After(15 * time.Second):
		t.Fatal("no server began landing the batch")
	}
	r.Kill(victim)
	close(hold)

	r.WaitPending(t, 0, 30*time.Second)
	if n := receiptCount(t, r); n != 1 {
		t.Fatalf("%d receipts, want the batch's one", n)
	}
	if n := outpostLogs(t, r, "before-commit"); n != 1 {
		t.Fatalf("the batch landed %d times, want once", n)
	}
}

// An outpost's batches land in the order it sent them, however often a landing
// fails and a server dies: one in flight is what holds the order. Every third
// landing fails after the outpost has sent it, and the server it began on is
// killed part way through.
func TestAnOutpostsBatchesLandInOrderUnderRetriesAndAKilledServer(t *testing.T) {
	t.Parallel()
	const batches = 30
	r := outpost.NewHARig(t, 2, 4)
	var mu sync.Mutex
	tried := 0
	killed := false
	r.SetBefore(func(server int, seq uint64) error {
		mu.Lock()
		defer mu.Unlock()
		tried++
		if tried == 12 && !killed {
			killed = true
			go r.Kill(0)
		}
		if tried%3 == 0 {
			return errors.New("the database blinked")
		}
		return nil
	})
	for i := 1; i <= batches; i++ {
		r.SendLog(t, fmt.Sprintf("ordered-%02d", i))
	}
	r.WaitPending(t, 0, 60*time.Second)
	got := r.Landed()
	if len(got) != batches {
		t.Fatalf("%d batches landed, want %d: %v", len(got), batches, got)
	}
	for i, seq := range got {
		if seq != uint64(i+1) {
			t.Fatalf("batch %d landed in place %d: out of the order sent: %v", seq, i+1, got)
		}
	}
	if n := receiptCount(t, r); n != batches {
		t.Fatalf("%d receipts, want %d", n, batches)
	}
}

// A server whose landing pool is full answers busy and takes nothing; the
// outpost backs off, and every batch lands once the slot is free. The pool of
// one is held by a batch of another sender on the outpost's credential.
func TestAFullLandingPoolAnswersBusyAndTheOutpostBacksOffThenLandsEverything(t *testing.T) {
	t.Parallel()
	r := outpost.NewHARig(t, 1, 1)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	r.SetBefore(func(server int, seq uint64) error {
		if seq != 0 {
			return nil
		}
		once.Do(func() { close(entered) })
		<-release
		return nil
	})
	held := r.Hold(t, "pool-holder", "pool-holder")
	<-entered
	for i := 1; i <= 5; i++ {
		r.SendLog(t, fmt.Sprintf("busy-%d", i))
	}
	deadline := time.Now().Add(15 * time.Second)
	for r.Busy(0) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the full pool never answered busy")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if n := receiptCount(t, r); n != 0 {
		t.Fatalf("%d receipts while the pool was held", n)
	}
	if p := r.Pending(); p != 5 {
		t.Fatalf("the spool holds %d batches, want all 5 kept while the server was busy", p)
	}
	close(release)
	if w := <-held; w != collection.AckOK {
		t.Fatalf("the holder was answered %q", w)
	}
	r.WaitPending(t, 0, 30*time.Second)
	for i := 1; i <= 5; i++ {
		if n := outpostLogs(t, r, fmt.Sprintf("busy-%d", i)); n != 1 {
			t.Fatalf("batch busy-%d landed %d times, want once", i, n)
		}
	}
	if got := fmt.Sprint(r.Landed()); got != "[1 2 3 4 5]" {
		t.Fatalf("landed %s, want the five in order", got)
	}
}

// The loss ratio reads 0 for every kind after a server is killed mid-run: the
// outpost ticks metrics and self-logs across three servers, the one it is
// connected through dies, and the lab's read over the receipts finds every
// item stored.
func TestLossReadsZeroForEveryKindAfterAServerIsKilledMidRun(t *testing.T) {
	t.Parallel()
	r := outpost.NewHARig(t, 3, 4)
	from := time.Now().UTC().Add(-time.Second)
	at := from
	const ticks = 40
	for i := 1; i <= ticks; i++ {
		at = at.Add(time.Millisecond)
		r.Tick(t, float64(i), at)
		r.SendLog(t, fmt.Sprintf("loss-%02d", i))
		if i == 15 {
			r.Kill(0)
		}
		time.Sleep(5 * time.Millisecond)
	}
	r.WaitPending(t, 0, 60*time.Second)
	time.Sleep(5 * time.Millisecond)
	to := time.Now().UTC()
	time.Sleep(5 * time.Millisecond)
	r.Tick(t, 99, to.Add(time.Millisecond)) // minted after the window: the boot settles
	r.WaitPending(t, 0, 30*time.Second)

	w := delivery.Window{From: from, To: to}
	rows, unsettled, ended := labfootprint.DeliveryOf(labfootprint.DeliveryRead{
		Read: true, Window: w, Receipts: readHAReceipts(t, r, w)})
	if len(unsettled) != 0 || len(ended) != 0 {
		t.Fatalf("unsettled %v ended %v, want the boot settled", unsettled, ended)
	}
	for _, k := range []delivery.Kind{delivery.Metric, delivery.Log} {
		for _, h := range []delivery.Hop{delivery.Outpost, delivery.Ingest} {
			row := rowOf(t, rows, h, k)
			if row.Loss == nil || *row.Loss != 0 {
				t.Fatalf("%s %s: loss %v, want 0 (row %+v)", h, k, row.Loss, row)
			}
			if row.In == 0 {
				t.Fatalf("%s %s: no items in the window, the run did not exercise it", h, k)
			}
		}
	}
}

func readHAReceipts(t *testing.T, r *outpost.HARig, w delivery.Window) []delivery.Receipt {
	t.Helper()
	rows, err := r.Conn.Query(context.Background(), labfootprint.ReceiptsQuery(w.From, w.To))
	if err != nil {
		t.Fatalf("read receipts: %v", err)
	}
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan a receipt: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read receipts: %v", err)
	}
	receipts, err := labfootprint.ParseReceipts(strings.Join(lines, "\n"))
	if err != nil {
		t.Fatalf("parse receipts: %v", err)
	}
	return receipts
}

// A command's status survives a server killed mid-report: the first server dies
// with the report in hand and nothing recorded, the outpost sends it again, and
// it is recorded once, on the survivor.
func TestACommandStatusSurvivesAServerKilledMidReport(t *testing.T) {
	t.Parallel()
	r := outpost.NewHARig(t, 2, 4)
	r.WithCommand(t)
	entered, hold := make(chan struct{}), make(chan struct{})
	var once sync.Once
	victim := -1 // whichever server the queue group hands the report to
	var mu sync.Mutex
	recorded := map[int]int{}
	r.SetBeforeStatus(func(server int) error {
		mu.Lock()
		recorded[server]++
		mu.Unlock()
		held := false
		once.Do(func() {
			victim, held = server, true
			close(entered)
		})
		if !held {
			return nil
		}
		<-hold
		return errors.New("the process died mid-report")
	})
	done := make(chan error, 1)
	go func() { done <- r.ReportStatus("device said no") }()
	select {
	case <-entered:
	case <-time.After(15 * time.Second):
		t.Fatal("no server took the report")
	}
	r.Kill(victim)
	close(hold)
	if err := <-done; err != nil {
		t.Fatalf("report: %v", err)
	}
	if stamped, e := r.CommandStamp(t); !stamped || e != "device said no" {
		t.Fatalf("stamped=%v error=%q, want the report recorded", stamped, e)
	}
	mu.Lock()
	defer mu.Unlock()
	if survivor := 1 - victim; recorded[survivor] != 1 {
		t.Fatalf("the survivor took the report %d times, want once: %v", recorded[survivor], recorded)
	}
}

// With two landing slots the server could take a batch's successor while the
// batch's own landing is failing, and the property transition guard (ADR-0311)
// reads each batch against the one before it. It cannot: the outpost has one
// batch in flight and sends the next only after the commit's reply, so a batch
// whose landing fails and is retried still lands before the next one, however
// slow its failure is.
func TestAFailedLandingIsRetriedBeforeTheNextBatchWithTwoSlots(t *testing.T) {
	t.Parallel()
	r := outpost.NewHARig(t, 1, 2)
	var mu sync.Mutex
	failed := map[uint64]int{}
	r.SetBefore(func(server int, seq uint64) error {
		mu.Lock()
		defer mu.Unlock()
		if seq == 3 && failed[seq] < 2 {
			failed[seq]++
			// Long enough that a second batch in flight would land inside it.
			time.Sleep(300 * time.Millisecond)
			return errors.New("the database blinked")
		}
		return nil
	})
	for i := 1; i <= 6; i++ {
		r.SendLog(t, fmt.Sprintf("retried-%d", i))
	}
	r.WaitPending(t, 0, 60*time.Second)
	got := r.Landed()
	if len(got) != 6 {
		t.Fatalf("%d batches landed, want 6: %v", len(got), got)
	}
	for i, seq := range got {
		if seq != uint64(i+1) {
			t.Fatalf("batch %d landed in place %d, ahead of or behind a retried batch: %v", seq, i+1, got)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if failed[3] != 2 {
		t.Fatalf("batch 3 failed %d times, want the 2 the test planted", failed[3])
	}
}
