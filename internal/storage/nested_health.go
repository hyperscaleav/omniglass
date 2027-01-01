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

// HealNestedSystemHealth recomputes, at boot, each location recorded as not
// healthy that holds a system it no longer counts (#4061): an install that
// counted an inner system twice recorded it so, and a migration cannot run the
// rollup. Only such a location can read worse than it is. It appends the right
// verdict where the record is wrong, and reports how many it changed.
func (p *PG) HealNestedSystemHealth(ctx context.Context) (int, error) {
	rows, err := p.pool.Query(ctx, `
		with health as (
			select id from property_type_in_effect() property_type where name = $1
		), held as (
			select distinct s.location_id as id from system s
			where s.location_id is not null and not (`+countedAtItsPlace+`)
		)
		select l.id::text, l.name from held join location l on l.id = held.id
		where coalesce((select h.value #>> '{}' from property h
			where h.location_id = l.id and h.property_type_id = (select id from health)
			  and h.instance = '' and h.provenance = 'calculated'
			order by h.id desc limit 1), 'healthy') <> 'healthy'`, healthKey)
	if err != nil {
		return 0, fmt.Errorf("storage: read the locations holding an inner system: %w", err)
	}
	type at struct{ ID, Name string }
	locs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[at])
	if err != nil {
		return 0, fmt.Errorf("storage: read the locations holding an inner system: %w", err)
	}
	changed := 0
	for _, l := range locs {
		err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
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
			if after != before {
				changed++
			}
			return nil
		})
		if err != nil {
			slog.Warn("a location holding an inner system could not have its health recomputed; its next health change recomputes it",
				"location", l.ID, "error", err.Error())
		}
	}
	return changed, nil
}
