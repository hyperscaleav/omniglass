package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
)

// Deleting a service deletes the history it kept about the records it
// reported, and with it what the components those records describe show of it
// (#3820, ADR-3820 point 4). The person is told how many components that is
// before they delete. This is the count.

// keptHistoryReadersSQL counts the components that read something the service
// $1 keeps under a record: those a relationship of the service names, live or
// ended, whose record holds a row that component shows. An ended one shows
// what fell inside its time (recordLinksWhereSQL), and a live one its current
// values too, whatever their time. $2 is the metric lane's days.
//
// It asks for one row per relationship and never reads a record's history:
// the service's types are walked one index probe at a time, and each record's
// rows of a type, its events and its lines are a probe of an index that leads
// with the service, the type and the instance. The cheap answers come first.
func keptHistoryReadersSQL() string {
	in := func(ts string) string { return ts + ` >= l.valid_from and ` + ts + ` < l.valid_to` }
	return `with recursive ptype(id) as (
			(select p.property_type_id from property p where p.component_id = $1::uuid order by p.property_type_id limit 1)
			union all
			select n.id from ptype t cross join lateral (select p.property_type_id as id from property p
				where p.component_id = $1::uuid and p.property_type_id > t.id order by p.property_type_id limit 1) n),
		mtype as materialized (select distinct s.metric_type_id as id from metric_series s where s.owner_id = $1::uuid and s.owner_kind = 'component'),
		l as materialized (select k.component, k.record, k.valid_from, k.valid_to, k.valid_to = 'infinity' as live from ` + serviceLinksSQL("$1::uuid") + ` k)
		select count(distinct l.component) from l
		where l.component <> $1::uuid and (
			exists (select 1 from ptype t cross join lateral (select 1 from property p
				where p.component_id = $1::uuid and p.property_type_id = t.id and p.instance = l.record and p.upstream_component_id is null
					and (l.live or (` + in("p.ts") + `)) limit 1) x)
			or exists (select 1 from event e where e.component_id = $1::uuid and e.instance = l.record and e.upstream_component_id is null and ` + in("e.ts") + `)
			or exists (select 1 from log_line g where g.component_id = $1::uuid and g.instance = l.record and g.upstream_component_id is null
				and ` + in("coalesce(g.received_at, g.ts)") + `)
			or exists (select 1 from mtype t join metric_series s on s.owner_id = $1::uuid and s.owner_kind = 'component' and s.metric_type_id = t.id
					and s.instance = l.record and s.upstream_component_id is null
				where l.live
					or exists (select 1 from metric_trend h where h.series_id = s.id and h.hour >= l.valid_from and h.hour + interval '1 hour' <= l.valid_to)
					or exists (select 1 from (` + metricReadSQL("s.id", "l.valid_from", "l.valid_to", "$2::int") + `) m)))`
}

// keptHistoryReaders is how many components show history the component
// service keeps under its records (keptHistoryReadersSQL).
func (p *PG) keptHistoryReaders(ctx context.Context, service string) (int, error) {
	days, err := p.metricLane(ctx, p.pool)
	if err != nil {
		return 0, err
	}
	var n int
	if err := p.pool.QueryRow(ctx, keptHistoryReadersSQL(), service, days).Scan(&n); err != nil {
		return 0, fmt.Errorf("storage: count the components that read what %s keeps: %w", service, err)
	}
	return n, nil
}

// PreviewDeleteComponent is what deleting the component would take from other
// components: how many of them show history it keeps about a record (#3820).
// It is a count only, over every such component: some may be outside the
// caller's read, and a warning that left them out would say less is lost
// than is. The component resolves in read and must be inside action, the
// delete's own, as the delete checks it.
func (p *PG) PreviewDeleteComponent(ctx context.Context, name string, read, action scope.Set) (int, error) {
	c, err := resolveScoped(ctx, p.pool, componentConfig, name, read, action)
	if err != nil {
		return 0, err
	}
	return p.keptHistoryReaders(ctx, c.ID)
}

// PreviewDeleteOutpost is PreviewDeleteComponent for an outpost's delete, which
// takes its platform component. An outpost with none takes nothing.
func (p *PG) PreviewDeleteOutpost(ctx context.Context, name string, read, action scope.Set) (int, error) {
	if err := RejectAddressForm("outpost", name); err != nil {
		return 0, err
	}
	if !read.All || !action.All {
		return 0, ErrOutpostForbidden
	}
	var component *string
	err := p.pool.QueryRow(ctx, `select platform_component_id::text from outpost where name = $1`, name).Scan(&component)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrOutpostNotFound
	} else if err != nil {
		return 0, fmt.Errorf("storage: preview the delete of outpost %q: %w", name, err)
	}
	if component == nil {
		return 0, nil
	}
	return p.keptHistoryReaders(ctx, *component)
}
