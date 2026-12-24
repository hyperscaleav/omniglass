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

// historyLostSQL names what the links of the service $1 name, live or ended,
// that holds a row it reported: the components, then the systems. It asks for
// one row of each, by the owner's own index, so it costs the service's links and
// not their history.
const historyLostSQL = `with l as materialized (select distinct r.downstream_component_id as c, r.downstream_system_id as s from %s r where r.upstream_component_id = $1::uuid)
	select coalesce(array_agg(distinct l.c::text) filter (where l.c is not null), '{}'), coalesce(array_agg(distinct l.s::text) filter (where l.s is not null), '{}') from l where
		exists (select 1 from metric_series m where m.owner_id = coalesce(l.c, l.s) and m.upstream_component_id = $1::uuid)
		or exists (select 1 from property_observed o where o.owner_id = coalesce(l.c, l.s) and o.observer like $1::text || '/%%')
		or exists (select 1 from event e where e.component_id = l.c and e.upstream_component_id = $1::uuid)
		or exists (select 1 from event e where e.system_id = l.s and e.upstream_component_id = $1::uuid)
		or exists (select 1 from log_line g where g.component_id = l.c and g.upstream_component_id = $1::uuid)`

// historyLostBy is the components and systems (by id) that hold something
// deleting the service takes.
func historyLostBy(ctx context.Context, q querier, service string) (components, systems []string, err error) {
	if err := q.QueryRow(ctx, fmt.Sprintf(historyLostSQL, recordRows), service).Scan(&components, &systems); err != nil {
		return nil, nil, fmt.Errorf("storage: count what loses history with %s: %w", service, err)
	}
	return components, systems, nil
}

func historyLost(ctx context.Context, q querier, service string) (HistoryLost, error) {
	components, systems, err := historyLostBy(ctx, q, service)
	return HistoryLost{Components: len(components), Systems: len(systems)}, err
}

// countInRead is how many of ids (rows of tbl) the read scope admits.
func countInRead(ctx context.Context, q querier, tbl scopeTable, ids []string, read scope.Set) (int, error) {
	if len(ids) == 0 || read.All {
		return len(ids), nil
	}
	f := newReadFilter(tbl, read, 2)
	var n int
	if err := q.QueryRow(ctx, f.With+` select count(*) from `+string(tbl)+` t where t.id = any($1::uuid[]) and `+f.Pred("t.id"),
		append([]any{ids}, f.Args...)...).Scan(&n); err != nil {
		return 0, fmt.Errorf("storage: count what loses history in read: %w", err)
	}
	return n, nil
}

// PreviewDeleteComponent is what deleting the component would take from others:
// how many components and systems hold history it reported (#3820), of those
// inside the caller's component read (read) and system read (systemRead). A
// caller whose reads cover the whole fleet is told of all of them. One whose
// reads do not is told of none outside them: a delete that does not cover the
// whole fleet is refused whatever the rest holds (ErrServiceHistoryForbidden),
// so a count of what they may not read would tell them of it and help them with
// nothing. The
// component resolves in read and must be inside action, the delete's own, as
// the delete checks it.
func (p *PG) PreviewDeleteComponent(ctx context.Context, name string, read, systemRead, action scope.Set) (HistoryLost, error) {
	c, err := resolveScoped(ctx, p.pool, componentConfig, name, read, action)
	if err != nil {
		return HistoryLost{}, err
	}
	return historyLostInRead(ctx, p.pool, c.ID, read, systemRead)
}

// historyLostInRead is historyLost of those inside the component and system
// reads.
func historyLostInRead(ctx context.Context, q querier, service string, read, systemRead scope.Set) (HistoryLost, error) {
	components, systems, err := historyLostBy(ctx, q, service)
	if err != nil {
		return HistoryLost{}, err
	}
	var n HistoryLost
	if n.Components, err = countInRead(ctx, q, componentTable, components, read); err != nil {
		return HistoryLost{}, err
	}
	if n.Systems, err = countInRead(ctx, q, systemTable, systems, systemRead); err != nil {
		return HistoryLost{}, err
	}
	return n, nil
}

// PreviewDeleteOutpost is PreviewDeleteComponent for an outpost's delete, which
// takes its platform component. An outpost with none takes nothing. Its read
// and action are the outpost's; componentRead and systemRead bound the count.
func (p *PG) PreviewDeleteOutpost(ctx context.Context, name string, read, componentRead, systemRead, action scope.Set) (HistoryLost, error) {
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
	return historyLostInRead(ctx, p.pool, *component, componentRead, systemRead)
}
