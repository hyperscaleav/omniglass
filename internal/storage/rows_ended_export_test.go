package storage

import (
	"context"
	"time"
)

// ExportEndRowOnly ends a table row as the sweep's statement does and stops
// before the rules run, as a server that stops there leaves it.
func ExportEndRowOnly(ctx context.Context, p *PG, componentID, instance string, now time.Time) error {
	_, err := p.endRows(ctx, `update table_instance ti set ended_at = $1, end_reason = 'operator'
		from endpoint e where e.id = ti.endpoint_id and e.component = $2::uuid and ti.instance = $3 and ti.ended_at is null
		returning e.component::text, e.name, ti.instance`, now, componentID, instance)
	return err
}

// ExportLockWaiters is how many of the database's sessions wait for a lock.
func ExportLockWaiters(ctx context.Context, p *PG) (n int, err error) {
	err = p.pool.QueryRow(ctx, `select count(*) from pg_stat_activity where datname = current_database() and wait_event_type = 'Lock'`).Scan(&n)
	return n, err
}

// ExportEndedRerunBatch is how many components one transaction of the sweep
// takes.
const ExportEndedRerunBatch = endedRerunBatch
