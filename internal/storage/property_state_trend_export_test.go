package storage

import (
	"context"
	"time"
)

// SetPropertyStateMark stands the time-in-state rollup's three marks at
// through (#3169), as a pass that has closed every hour before it.
func (p *PG) SetPropertyStateMark(ctx context.Context, through time.Time) error {
	_, err := p.pool.Exec(ctx, `insert into property_state_trend_mark (id, announced_through, compacted_through, kept_from)
		values (true, $1, $1, $1) on conflict (id) do update set announced_through = excluded.announced_through,
			compacted_through = excluded.compacted_through, kept_from = excluded.kept_from`, through)
	return err
}

// SetPropertyStateMarks stands the rollup's first kept hour at keptFrom and
// its announced and compacted marks at through (#3169).
func (p *PG) SetPropertyStateMarks(ctx context.Context, keptFrom, through time.Time) error {
	_, err := p.pool.Exec(ctx, `insert into property_state_trend_mark (id, announced_through, compacted_through, kept_from)
		values (true, $2, $2, $1) on conflict (id) do update set announced_through = excluded.announced_through,
			compacted_through = excluded.compacted_through, kept_from = excluded.kept_from`, keptFrom, through)
	return err
}

// PropertyStateHoldMax is how far the rollup's mark may hold the property
// prune back (#3169).
const PropertyStateHoldMax = stateHoldMax

// PruneStateTrendsSQL is the rollup prune's statement, for the access-path
// test (#3169).
const PruneStateTrendsSQL = pruneStateTrendsSQL
