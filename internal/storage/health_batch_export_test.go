package storage

import (
	"context"
)

// ExportRecomputeBothWays recomputes the health of components and systems
// twice, each in a transaction it rolls back: once as one recompute
// (recomputeChain over all of them), once an owner at a time. It returns the
// latest recorded health of every owner each left, as comparable lines.
func (p *PG) ExportRecomputeBothWays(ctx context.Context, components, systems []string) (batch, single []string, err error) {
	refs := func(ids []string) []ownerRef {
		out := make([]ownerRef, len(ids))
		for i, id := range ids {
			out[i] = ownerRef{ID: id}
		}
		return out
	}
	run := func(each bool) ([]string, error) {
		tx, err := p.pool.Begin(ctx)
		if err != nil {
			return nil, err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if each {
			for _, c := range components {
				if err := p.recomputeChain(ctx, tx, refs([]string{c}), nil, nil); err != nil {
					return nil, err
				}
			}
			for _, s := range systems {
				if err := p.recomputeChain(ctx, tx, nil, refs([]string{s}), nil); err != nil {
					return nil, err
				}
			}
		} else if err := p.recomputeChain(ctx, tx, refs(components), refs(systems), nil); err != nil {
			return nil, err
		}
		rows, err := tx.Query(ctx, `select distinct on (coalesce(component_id, system_id, location_id))
				concat_ws('|', coalesce(component_id, system_id, location_id), value #>> '{}', coalesce(cause, ''), coalesce(root_alarm_id::text, ''))
			from property where property_type_id = (select id from property_type_in_effect() property_type where name = $1)
			  and provenance = 'calculated' and instance = ''
			order by coalesce(component_id, system_id, location_id), id desc`, healthKey)
		if err != nil {
			return nil, err
		}
		return scanNames(rows, "health rows")
	}
	if batch, err = run(false); err != nil {
		return nil, nil, err
	}
	single, err = run(true)
	return batch, single, err
}

// ExportRecomputeComponentHealth recomputes the health of components as one
// change, and keeps what it records.
func (p *PG) ExportRecomputeComponentHealth(ctx context.Context, components []string) error {
	refs := make([]ownerRef, len(components))
	for i, id := range components {
		refs[i] = ownerRef{ID: id}
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := p.recomputeChain(ctx, tx, refs, nil, nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
