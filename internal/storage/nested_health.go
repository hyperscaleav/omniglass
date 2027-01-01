package storage

import (
	"context"
	"fmt"
	"log/slog"
	"slices"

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

// recountBatch is how many listed locations one boot transaction recounts, so
// a location above several of them is worked out once for all of them.
const recountBatch = 100

// HealNestedSystemHealth recomputes, at boot, the locations the upgrade listed
// as ones that may have counted an inner system twice (#4061), and takes them
// off the list, so the work runs once. A migration cannot run the rollup. It
// reports how many of those locations' recorded health changed.
func (p *PG) HealNestedSystemHealth(ctx context.Context) (int, error) {
	// A location deleted since has nothing to recount and no name.
	rows, err := p.pool.Query(ctx, `
		select d.location_id::text, coalesce(l.name, '')
		from location_health_recount_due d left join location l on l.id = d.location_id
		order by 1`)
	if err != nil {
		return 0, fmt.Errorf("storage: read the locations to recount: %w", err)
	}
	type at struct{ ID, Name string }
	locs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[at])
	if err != nil {
		return 0, fmt.Errorf("storage: read the locations to recount: %w", err)
	}
	changed := 0
	for batch := range slices.Chunk(locs, recountBatch) {
		ids := make([]string, 0, len(batch))
		refs := make([]ownerRef, 0, len(batch))
		for _, l := range batch {
			ids = append(ids, l.ID)
			if l.Name != "" {
				refs = append(refs, ownerRef{ID: l.ID, Name: l.Name})
			}
		}
		wrote := 0
		err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
			var before int64
			if err := tx.QueryRow(ctx, `select coalesce(max(id), 0) from property`).Scan(&before); err != nil {
				return err
			}
			if err := p.recomputeChain(ctx, tx, nil, nil, refs); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `select count(distinct location_id) from property
				where id > $1 and location_id = any($2::uuid[])`, before, ids).Scan(&wrote); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `delete from location_health_recount_due where location_id = any($1::uuid[])`, ids)
			return err
		})
		if err != nil {
			slog.Warn("some locations could not have their health recounted; the next start tries again",
				"locations", len(ids), "error", err.Error())
			continue
		}
		changed += wrote
	}
	return changed, nil
}
