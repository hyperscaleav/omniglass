package storage

import (
	"context"
	"fmt"
)

// DatabaseSize is the database's on-disk bytes, as pg_database_size reads it
// (#1985): the figure the server gauges as db-size each report window. A
// platform read: no scope, it names no row.
func (p *PG) DatabaseSize(ctx context.Context) (int64, error) {
	var n int64
	if err := p.pool.QueryRow(ctx, `select pg_database_size(current_database())`).Scan(&n); err != nil {
		return 0, fmt.Errorf("storage: read database size: %w", err)
	}
	return n, nil
}

// SeriesStorage is what the metric series cost on disk (#3281): the bytes of
// the series table, the hot metric partitions and the block and trend
// rollups, partitions and indexes included, and how many series there are.
// The series count is the planner's estimate once the table has been
// analyzed, so the read stays cheap on a large fleet, and an exact count
// before then. A platform read: no scope, it names no row.
func (p *PG) SeriesStorage(ctx context.Context) (bytes, series int64, err error) {
	err = p.pool.QueryRow(ctx, `select
		(select coalesce(sum(pg_total_relation_size(t.relid)), 0)::bigint
		   from unnest(array['metric', 'metric_series', 'metric_block', 'metric_trend']) l,
		   lateral pg_partition_tree(to_regclass(l)) t),
		(select case when c.reltuples >= 0 then c.reltuples::bigint
		        else (select count(*) from metric_series) end
		   from pg_class c where c.oid = to_regclass('public.metric_series'))`).Scan(&bytes, &series)
	if err != nil {
		return 0, 0, fmt.Errorf("storage: read series storage: %w", err)
	}
	return bytes, series, nil
}
