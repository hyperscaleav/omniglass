package storage

import "testing"

// The reconcile's watermark moves to a pass's newest id only once every
// transaction that had a transaction id by the pass after it has ended
// (#3650): a snapshot's xmin at or past that later pass's own transaction id.
func TestTheReconcileHorizonWaitsForTheTransactionsOfThePassAfter(t *testing.T) {
	t.Parallel()
	var h reconcileHorizon
	// Pass 1 sees newest id 100; nothing it can move to yet.
	if got := h.pass(100, 50, 60); got != 0 {
		t.Fatalf("first pass = %d, want 0", got)
	}
	// Pass 2 (its own id 70) closes pass 1, but transaction 55 is still running.
	if got := h.pass(200, 55, 70); got != 0 {
		t.Fatalf("with 55 running = %d, want 0", got)
	}
	// Pass 3: everything below 70 has ended, so 100 is safe; 200 waits for
	// pass 3's own id (80), and 75 is still running.
	if got := h.pass(300, 75, 80); got != 100 {
		t.Fatalf("pass 3 = %d, want 100", got)
	}
	// Pass 4: nothing is running (xmin is the pass's own id): 200 and 300 are safe.
	if got := h.pass(400, 90, 90); got != 300 {
		t.Fatalf("pass 4 = %d, want 300", got)
	}
	if len(h.pending) != 1 || h.pending[0].hi != 400 {
		t.Fatalf("pending = %+v, want only pass 4", h.pending)
	}
}

// A pass is never safe on its own snapshot: a row at or below its newest id
// can belong to an insert that has taken its id and not yet its transaction
// id, which only the next pass's snapshot is sure to count.
func TestTheReconcileHorizonNeverTrustsAPassAlone(t *testing.T) {
	t.Parallel()
	var h reconcileHorizon
	if got := h.pass(100, 60, 60); got != 0 {
		t.Fatalf("a pass with nothing running = %d, want 0 until the next pass", got)
	}
	if got := h.pass(100, 61, 61); got != 100 {
		t.Fatalf("the next pass = %d, want 100", got)
	}
}

// forget drops the passes the watermark has already reached, so a horizon
// held back by a long transaction does not grow once the span lets it go.
func TestTheReconcileHorizonForgetsWhatTheWatermarkPassed(t *testing.T) {
	t.Parallel()
	var h reconcileHorizon
	for i := range int64(5) {
		h.pass(100*(i+1), 1, 10+uint64(i)) // transaction 1 never ends
	}
	h.forget(300)
	if len(h.pending) != 2 || h.pending[0].hi != 400 {
		t.Fatalf("pending = %+v, want passes 400 and 500", h.pending)
	}
}
