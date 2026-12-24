package storage

import (
	"context"
	"fmt"
	"time"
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
	// Asked again of the row itself: a landing or a link may have it since.
	tag, err := p.pool.Exec(ctx, `delete from service_record where id = any(array(select a.id from (`+aged+`) a limit $2)) and heard_at < $1 and not was_linked`, before, int64(limit)-total)
	if err != nil {
		return total, fmt.Errorf("storage: prune records not heard: %w", err)
	}
	if total += tag.RowsAffected(); total >= int64(limit) {
		return total, nil
	}
	tag, err = p.pool.Exec(ctx, `delete from service_record s where s.id = any(array(select s.id from service_record s
			where s.heard_at < $1 and s.was_linked and not s.has_values and not exists (select 1 from `+recordRows+` r
				where r.upstream_component_id = s.service_id and r.key_id = s.key_id and r.value = s.value and r.ended_at is null) limit $2))
		and s.heard_at < $1 and not s.has_values`, before, int64(limit)-total)
	if err != nil {
		return total, fmt.Errorf("storage: prune records with nothing to keep: %w", err)
	}
	return total + tag.RowsAffected(), nil
}
