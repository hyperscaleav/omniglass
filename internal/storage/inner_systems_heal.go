package storage

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5"
)

// HealPlacedInnerSystems recomputes, at boot, the health of every location the
// upgrade put an inner system in (#4569). A location counts the systems that
// name it, and a migration cannot run the rollup. A location whose health has
// been recorded since is passed; one whose verdict does not change records
// nothing and is read again at a later boot. It reports how many it recomputed.
func (p *PG) HealPlacedInnerSystems(ctx context.Context) (int, error) {
	rows, err := p.pool.Query(ctx, `
		select distinct l.id::text as id, l.name from audit_log a
		join location l on l.id::text = a.new->>'location_id'
		where a.resource = 'system' and a.new->>'upgrade' = 'inner-systems-stand-alone' and a.new->>'what' = 'location'
		  and not exists (select 1 from property h where h.location_id = l.id
			and h.property_type_id = (select id from property_type_in_effect() t where t.name = $1)
			and h.instance = '' and h.provenance = 'calculated' and h.ts >= a.ts)`, healthKey)
	if err != nil {
		return 0, fmt.Errorf("storage: read the locations the upgrade put systems in: %w", err)
	}
	type at struct{ ID, Name string }
	locs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[at])
	if err != nil {
		return 0, fmt.Errorf("storage: read the locations the upgrade put systems in: %w", err)
	}
	for _, l := range locs {
		err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
			return p.recomputeChain(ctx, tx, nil, nil, []ownerRef{{ID: l.ID, Name: l.Name}})
		})
		if err != nil {
			slog.Warn("a location the upgrade put a system in could not have its health recomputed; its next health change recomputes it",
				"location", l.ID, "error", err.Error())
		}
	}
	return len(locs), nil
}
