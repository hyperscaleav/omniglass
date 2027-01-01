package storage

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5"
)

// countedAtItsPlace is the test that a location counts the system the alias s
// names, which is placed there (#4061): no system around it, its parent or one
// it is a live member of, is at that same location. One that is counts for
// both. An outer system with no location of its own is where system_place puts
// it.
const countedAtItsPlace = `not exists (
	select 1 from (
		select s.parent_id as id
		union all
		select m.downstream_system_id from membership_relationship m
		where m.upstream_system_id = s.id and m.ended_at is null
	) around
	join system o on o.id = around.id
	where coalesce(o.location_id, system_place(o.id)) = s.location_id)`

// HealNestedSystemHealth recomputes, at boot, each location the upgrade listed
// as one that may have counted an inner system twice (#4061), and takes it off
// the list, so the work runs once. A migration cannot run the rollup. It
// reports how many locations' recorded health changed.
func (p *PG) HealNestedSystemHealth(ctx context.Context) (int, error) {
	rows, err := p.pool.Query(ctx, `
		select distinct d.location_id::text, coalesce(l.name, '')
		from location_health_recount_due d left join location l on l.id = d.location_id`)
	if err != nil {
		return 0, fmt.Errorf("storage: read the locations to recount: %w", err)
	}
	type at struct{ ID, Name string }
	locs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[at])
	if err != nil {
		return 0, fmt.Errorf("storage: read the locations to recount: %w", err)
	}
	changed := 0
	for _, l := range locs {
		wrote := false
		err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
			// A location deleted since has nothing to recount.
			if l.Name != "" {
				var before, after int64
				const latest = `select coalesce(max(id), 0) from property where location_id = $1::uuid`
				if err := tx.QueryRow(ctx, latest, l.ID).Scan(&before); err != nil {
					return err
				}
				if err := p.recomputeChain(ctx, tx, nil, nil, []ownerRef{{ID: l.ID, Name: l.Name}}); err != nil {
					return err
				}
				if err := tx.QueryRow(ctx, latest, l.ID).Scan(&after); err != nil {
					return err
				}
				wrote = after != before
			}
			_, err := tx.Exec(ctx, `delete from location_health_recount_due where location_id = $1::uuid`, l.ID)
			return err
		})
		if err != nil {
			slog.Warn("a location could not have its health recounted; the next start tries again",
				"location", l.ID, "error", err.Error())
		} else if wrote {
			changed++
		}
	}
	return changed, nil
}
