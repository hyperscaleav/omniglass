package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
)

// Deleting a service deletes everything it reported, on every page that shows it
// (#3820, ADR-3820). The person is told how many components and systems that is
// before they delete. This is the count.

// HistoryLost is how many components and systems hold something a delete
// takes: a value, an event or a log line the deleted component reported.
type HistoryLost struct {
	Components, Systems int
}

// historyLostSQL counts what the links of the service $1 name, live or ended,
// that holds a row it reported. It asks for one row of each, by the owner's own
// index, so it costs the service's links and not their history.
const historyLostSQL = `with l as materialized (select distinct r.downstream_component_id as c, r.downstream_system_id as s from %s r where r.upstream_component_id = $1::uuid)
	select count(distinct l.c), count(distinct l.s) from l where
		exists (select 1 from metric_series m where m.owner_id = coalesce(l.c, l.s) and m.upstream_component_id = $1::uuid)
		or exists (select 1 from property_observed o where o.owner_id = coalesce(l.c, l.s) and o.observer like $1::text || '/%%')
		or exists (select 1 from event e where e.component_id = l.c and e.upstream_component_id = $1::uuid)
		or exists (select 1 from event e where e.system_id = l.s and e.upstream_component_id = $1::uuid)
		or exists (select 1 from log_line g where g.component_id = l.c and g.upstream_component_id = $1::uuid)`

func historyLost(ctx context.Context, q querier, service string) (HistoryLost, error) {
	var n HistoryLost
	if err := q.QueryRow(ctx, fmt.Sprintf(historyLostSQL, recordRows), service).Scan(&n.Components, &n.Systems); err != nil {
		return n, fmt.Errorf("storage: count what loses history with %s: %w", service, err)
	}
	return n, nil
}

// PreviewDeleteComponent is what deleting the component would take from others:
// how many components and systems hold history it reported (#3820). It is a
// count over all of them: some may be outside the caller's read, and a warning
// that left them out would say less is lost than is. The component resolves in
// read and must be inside action, the delete's own, as the delete checks it.
func (p *PG) PreviewDeleteComponent(ctx context.Context, name string, read, action scope.Set) (HistoryLost, error) {
	c, err := resolveScoped(ctx, p.pool, componentConfig, name, read, action)
	if err != nil {
		return HistoryLost{}, err
	}
	return historyLost(ctx, p.pool, c.ID)
}

// PreviewDeleteOutpost is PreviewDeleteComponent for an outpost's delete, which
// takes its platform component. An outpost with none takes nothing.
func (p *PG) PreviewDeleteOutpost(ctx context.Context, name string, read, action scope.Set) (HistoryLost, error) {
	if err := RejectAddressForm("outpost", name); err != nil {
		return HistoryLost{}, err
	}
	if !read.All || !action.All {
		return HistoryLost{}, ErrOutpostForbidden
	}
	var component *string
	err := p.pool.QueryRow(ctx, `select platform_component_id::text from outpost where name = $1`, name).Scan(&component)
	if errors.Is(err, pgx.ErrNoRows) {
		return HistoryLost{}, ErrOutpostNotFound
	} else if err != nil {
		return HistoryLost{}, fmt.Errorf("storage: preview the delete of outpost %q: %w", name, err)
	}
	if component == nil {
		return HistoryLost{}, nil
	}
	return historyLost(ctx, p.pool, *component)
}
