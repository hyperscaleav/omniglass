package storage

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Reading an owner's health history back from health_transition (#4170). No
// page or API reads it yet: they move here in #4171.
//
// A stored time is what the server's clock said and is never changed, so it can
// be wrong. The rows' order never is: id is given under the owner's health lock.
// So a row's time is worked out as it is read, and only here: the earliest
// stored time among it and the owner's later rows. No row then reads later than
// one after it, so no stretch is negative. A row stored years ahead reads as the
// next row's time. A row stored years behind pulls the rows before it back with
// it, and since their own times are still stored, putting that one row right
// puts them all right.

// healthHistory is what an owner's health was between two times, the parameters
// from and to: the change in effect at the first, then each change before the
// second, in order.
//
// A stored time cannot pick the rows by itself, because a row with a wrong one
// may belong inside the range and be stored outside it. Two ids do: the owner's
// last row stored at or before from, and its last stored before to. Every row
// after the second is stored at to or later, so it cannot move the time of a row
// in between, and the rows from the first to the second are all it reads whole.
// Finding them walks the owner's index back from its newest row to from, and
// reads no more of the table.
func healthHistory(ctx context.Context, q querier, ownerKind, ownerID string, from, to time.Time) ([]HealthTransition, error) {
	col, err := ownerColumn(ownerKind)
	if err != nil {
		return nil, fmt.Errorf("storage: health history of a %s: %w", ownerKind, err)
	}
	rows, err := q.Query(ctx, fmt.Sprintf(healthHistorySQL, col), ownerID, from, to)
	if err != nil {
		return nil, fmt.Errorf("storage: health history of %s %s: %w", ownerKind, ownerID, err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (h HealthTransition, err error) {
		err = r.Scan(&h.TS, &h.Value, &h.Cause, &h.RootAlarmID)
		return h, err
	})
}

// healthHistorySQL is the range read, over the owner column it is given. The
// window runs from the newest row back, which costs one pass over the rows; the
// same minimum asked for forwards would cost the square of them.
const healthHistorySQL = `
	select min(ts) over (order by id desc rows unbounded preceding), value, coalesce(cause, ''), coalesce(root_alarm_id::text, '')
	from health_transition
	where %[1]s = $1::uuid
	  and id >= coalesce((select a.id from health_transition a where a.%[1]s = $1::uuid and a.ts <= $2 order by a.id desc limit 1), 0)
	  and id <= (select b.id from health_transition b where b.%[1]s = $1::uuid and b.ts < $3 order by b.id desc limit 1)
	order by id`
