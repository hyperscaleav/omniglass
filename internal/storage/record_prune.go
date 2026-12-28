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

// PruneUnmatchedRecords is the time to live of a record its service stopped
// reporting (#3773), whatever the service still sends. A record not heard since
// before leaves the unmatched list, with the latest values kept for a person to
// read. One no link ever named that keeps nothing then goes entirely. What a
// record sent stays for its own retention (PruneRecords, ADR-3820). Up to limit
// rows go at once.
//
// Both statements pass over a row someone holds, and ask of the row again once
// they hold it, so a record heard or linked as the pass runs stays.
func (p *PG) PruneUnmatchedRecords(ctx context.Context, before time.Time, limit int) (int64, error) {
	if limit <= 0 {
		return 0, fmt.Errorf("storage: prune unmatched records: limit %d, want at least 1", limit)
	}
	var listed int64
	if err := p.pool.QueryRow(ctx, `
		with doomed as (
			select upstream_component_id, key_id, value from unmatched_record where last_heard_at < $1
			limit $2 for update skip locked
		), gone as (
			delete from unmatched_record u using doomed d
			where u.upstream_component_id = d.upstream_component_id and u.key_id = d.key_id and u.value = d.value
			returning u.upstream_component_id, u.key_id, u.value
		), unread as (
			delete from service_record_field f using gone g
			where f.service_id = g.upstream_component_id and f.key_id = g.key_id and f.value = g.value and not f.compared
		)
		select count(*) from gone`, before, limit).Scan(&listed); err != nil {
		return 0, fmt.Errorf("storage: take the records not heard off the unmatched lists: %w", err)
	}
	if listed >= int64(limit) {
		return listed, nil
	}
	// A record heard lately is on the list, and may not be marked heard yet (a
	// landing marks it at most once a day): it stays.
	tag, err := p.pool.Exec(ctx, `
		with doomed as (
			select s.id from service_record s
			where s.heard_at < $1 and not s.was_linked and not s.has_values
				and not exists (select 1 from `+recordRows+` r where r.upstream_component_id = s.service_id
					and r.key_id = s.key_id and r.value = s.value and r.ended_at is null)
				and not exists (select 1 from unmatched_record m where m.upstream_component_id = s.service_id
					and m.key_id = s.key_id and m.value = s.value and m.last_heard_at >= $1)
			limit $2 for update of s skip locked
		)
		delete from service_record s using doomed d where s.id = d.id`, before, int64(limit)-listed)
	if err != nil {
		return listed, fmt.Errorf("storage: let go of records that keep nothing: %w", err)
	}
	return listed + tag.RowsAffected(), nil
}
