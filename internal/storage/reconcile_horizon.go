package storage

import (
	"context"
	"fmt"
	"slices"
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

// oldestRunningSQL is the oldest transaction still running in the statement's
// snapshot (its xmin). A reconcile reads it in the same statement as its newest
// ids, so it describes the snapshot those ids were seen in.
const oldestRunningSQL = `pg_snapshot_xmin(pg_current_snapshot())::text::bigint`

// passTransaction takes a transaction id for a reconcile pass, before the pass
// reads its newest ids: it is above the id of every transaction that had one by
// then. A snapshot's xmax would not do (#3710): it is one past the newest
// transaction that has finished, and a newer one may still be running. It is a
// statement of its own because Postgres runs one that takes an id without
// parallel workers, and the read of the newest ids can need them after a long
// outage.
func (p *PG) passTransaction(ctx context.Context) (own uint64, err error) {
	if err := p.pool.QueryRow(ctx, `select pg_current_xact_id()::text::bigint`).Scan(&own); err != nil {
		return 0, fmt.Errorf("storage: reconcile transaction: %w", err)
	}
	return own, nil
}

// reconcileHorizon is a reconcile's record, on one id lane, of the passes
// whose newest id is not yet safe to move the watermark to (#3650): one whose
// rows may still include a transaction's that has not committed.
//
// A row at or below a pass's newest id took its id before that pass's
// snapshot, since the row with the newest id had committed by then. Its
// transaction gets its transaction id in the same insert, right after it takes
// the row id, so by the next pass it has one, below that pass's own. Once a
// snapshot's xmin (the oldest transaction still running) is at or past that
// pass's own id, every such transaction has ended: each of those
// rows is committed and seen, or rolled back and gone, and the watermark can
// move to the pass's newest id. Only a transaction that has written something
// holds xmin back; a read-only one does not. It assumes no insert stalls
// between taking a row id and writing its row for a whole reconcile interval.
type reconcileHorizon struct {
	mu      sync.Mutex
	pending []horizonPass
}

// horizonPass is one pass's newest id, and the transaction id of the pass after
// it (0 until that pass).
type horizonPass struct {
	hi    int64
	after uint64
}

// pass records a pass that took the transaction id own and then saw newest id hi
// in a snapshot with xmin, and returns the highest id the watermark can now move
// to (0 for none).
func (h *reconcileHorizon) pass(hi int64, xmin, own uint64) int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := range h.pending {
		if h.pending[i].after == 0 {
			h.pending[i].after = own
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
