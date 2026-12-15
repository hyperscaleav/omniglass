package storage

import (
	"fmt"
	"slices"
	"strconv"
	"sync"
)

// The reconcile horizon (#3650, #3652): how a reconcile that reads sample rows
// by id moves its watermark without skipping a row that commits late. A row's
// id is taken when its insert runs, but the row is seen only when its
// transaction commits, so a row still open when a higher id commits would fall
// below a watermark at the newest id and never be read. Both reconciles that
// read by id, the system rule reconcile (reconcileStandardMarks) and the
// component rule reconcile (ReconcileEventRules), move their watermarks with
// it.

// reconcileSpan is how far a reconcile's watermark may trail the newest id
// while a transaction stays open (a large backfill): past it the watermark is
// let go, so a pass never reads more than the span. The system rule reconcile
// also starts a fresh process this far back from the newest row.
const reconcileSpan = 100_000

// snapshotBoundsSQL reads the xmin and xmax of the statement's snapshot as
// text, for snapshotBounds. A reconcile reads them in the same statement as
// its newest ids, so they describe the snapshot those ids were seen in.
const snapshotBoundsSQL = `pg_snapshot_xmin(pg_current_snapshot())::text, pg_snapshot_xmax(pg_current_snapshot())::text`

// snapshotBounds is a snapshot's xmin and xmax as snapshotBoundsSQL reads them.
type snapshotBounds struct{ xminText, xmaxText string }

// parse reads the bounds as numbers.
func (s snapshotBounds) parse() (xmin, xmax uint64, err error) {
	if xmin, err = strconv.ParseUint(s.xminText, 10, 64); err != nil {
		return 0, 0, fmt.Errorf("storage: reconcile snapshot: %w", err)
	}
	if xmax, err = strconv.ParseUint(s.xmaxText, 10, 64); err != nil {
		return 0, 0, fmt.Errorf("storage: reconcile snapshot: %w", err)
	}
	return xmin, xmax, nil
}

// reconcileHorizon is a reconcile's record, on one id lane, of the passes
// whose newest id is not yet safe to move the watermark to (#3650): one whose
// rows may still include a transaction's that has not committed.
//
// A row at or below a pass's newest id took its id before that pass's
// snapshot, since the row with the newest id had committed by then. Its
// transaction gets its transaction id in the same insert, right after it takes
// the row id, so by the next pass's snapshot it has one below that snapshot's
// xmax. Once a later snapshot's xmin (the oldest transaction still running)
// is at or past that xmax, every such transaction has ended: each of those
// rows is committed and seen, or rolled back and gone, and the watermark can
// move to the pass's newest id. Only a transaction that has written something
// holds xmin back; a read-only one does not. It assumes no insert stalls
// between taking a row id and writing its row for a whole reconcile interval.
type reconcileHorizon struct {
	mu      sync.Mutex
	pending []horizonPass
}

// horizonPass is one pass's newest id, and the xmax of the snapshot of the
// pass after it (0 until that pass).
type horizonPass struct {
	hi    int64
	after uint64
}

// pass records a pass that saw newest id hi in a snapshot with xmin and xmax,
// and returns the highest id the watermark can now move to (0 for none).
func (h *reconcileHorizon) pass(hi int64, xmin, xmax uint64) int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := range h.pending {
		if h.pending[i].after == 0 {
			h.pending[i].after = xmax
		}
	}
	h.pending = append(h.pending, horizonPass{hi: hi})
	var safe int64
	n := 0
	for n < len(h.pending) && h.pending[n].after != 0 && h.pending[n].after <= xmin {
		safe = max(safe, h.pending[n].hi)
		n++
	}
	h.pending = h.pending[n:]
	return safe
}

// forget drops the passes whose newest id is at or below wm, which the
// watermark has already reached.
func (h *reconcileHorizon) forget(wm int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pending = slices.DeleteFunc(h.pending, func(x horizonPass) bool { return x.hi <= wm })
}
