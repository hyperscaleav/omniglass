package storage

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// PruneRecords lets go of the records no link ever named (was_linked) and not
// heard since before, with everything they sent, up to limit rows at once: their
// property, event and log rows in parts, then the record, which takes its metric
// series. What a record sent that was ever linked is kept as any value is; one
// linked once that never sent anything has nothing to keep, and goes with its
// last link.
func (p *PG) PruneRecords(ctx context.Context, before time.Time, limit int) (int64, error) {
	if limit <= 0 {
		return 0, fmt.Errorf("storage: prune records: limit %d, want at least 1", limit)
	}
	const aged = `select s.id from service_record s where s.heard_at < $1 and not s.was_linked`
	var total int64
	for _, lane := range []string{"property", "event", "log_line"} {
		tag, err := p.pool.Exec(ctx, `delete from `+lane+` where id = any(array(select v.id from (`+aged+`) a
			join `+lane+` v on v.record_id = a.id limit $2))`, before, int64(limit)-total)
		if err != nil {
			return total, fmt.Errorf("storage: prune the %s rows of records not heard: %w", lane, err)
		}
		if total += tag.RowsAffected(); total >= int64(limit) {
			return total, nil
		}
	}
	// Asked again of the row itself once it is held: a landing or a link may
	// have it since. Taken in the order a landing takes them (Locking).
	tag, err := p.pool.Exec(ctx, `delete from service_record s using (select id from service_record where heard_at < $1 and not was_linked
		order by service_id, key_id, value limit $2 for update) h where s.id = h.id`, before, int64(limit)-total)
	if err != nil {
		return total, fmt.Errorf("storage: prune records not heard: %w", err)
	}
	if total += tag.RowsAffected(); total >= int64(limit) {
		return total, nil
	}
	n, err := p.pruneUnkept(ctx, before, int64(limit)-total)
	if err != nil {
		return total, err
	}
	return total + n, nil
}

// pruneUnkept lets go of up to limit records that were linked once, sent
// nothing that is stored, are silent since before and have no live link. A link
// holds its record's row before it writes (holdRecords) and changes nothing the
// row says that a recheck could read, so the rows are taken first and the live
// link asked of in a later statement: its snapshot sees any link that committed
// while the take waited, and a link that starts after the take waits for it.
// They are taken in the order a landing takes them (Locking), which is the order
// of the index that holds only such records.
func (p *PG) pruneUnkept(ctx context.Context, before time.Time, limit int64) (int64, error) {
	var n int64
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		var ids []string
		rows, err := tx.Query(ctx, `select s.id::text from service_record s
			where s.heard_at < $1 and s.was_linked and not s.has_values and not exists (select 1 from `+recordRows+` r
				where r.upstream_component_id = s.service_id and r.key_id = s.key_id and r.value = s.value and r.ended_at is null)
			order by s.service_id, s.key_id, s.value limit $2 for update of s`, before, limit)
		if err != nil {
			return fmt.Errorf("storage: take the records with nothing to keep: %w", err)
		}
		if ids, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return fmt.Errorf("storage: take the records with nothing to keep: %w", err)
		}
		if len(ids) == 0 {
			return nil
		}
		tag, err := tx.Exec(ctx, `delete from service_record s where s.id = any($1::uuid[])
			and s.heard_at < $2 and s.was_linked and not s.has_values and not exists (select 1 from `+recordRows+` r
				where r.upstream_component_id = s.service_id and r.key_id = s.key_id and r.value = s.value and r.ended_at is null)`, ids, before)
		if err != nil {
			return fmt.Errorf("storage: prune records with nothing to keep: %w", err)
		}
		n = tag.RowsAffected()
		return nil
	})
	return n, err
}
