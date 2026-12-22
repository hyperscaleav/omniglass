package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/scope"
)

// One outpost's endpoints (#3579): what an outpost's detail shows, so an
// operator sees what is wrong with what it collects without the console
// reading every task and endpoint in the fleet. Each row carries the facts a
// grouped, searchable list needs: the endpoint, its component, the system the
// component belongs to first, its location, whether a task collects it, the
// reach verdict and when the endpoint last delivered anything.

// EndpointFreshFor is how long an endpoint stays fresh after it last
// delivered a batch. Past it, the console reads the endpoint as stale: its
// verdict is the last one it heard, no longer a live one. It matches the
// reachability panel's staleness window, so the two pages agree.
const EndpointFreshFor = 150 * time.Second

// OutpostEndpoint is one endpoint an outpost collects, as its detail lists it.
type OutpostEndpoint struct {
	ID        string
	Name      string
	Label     string
	Transport string
	// The component the endpoint hangs off; nil for one that has none.
	ComponentID    *string
	Component      *string
	ComponentLabel *string
	// The component's primary system, when it is a member of one.
	SystemID    *string
	System      *string
	SystemLabel *string
	// The component's location, when it is placed.
	LocationID    *string
	Location      *string
	LocationLabel *string
	// TaskEnabled is whether an enabled task collects the endpoint.
	TaskEnabled bool
	// Reach is the latest reach verdict (up or down) and when it last
	// changed; nil before the first probe lands.
	Reach   *string
	ReachAt *time.Time
	// LastSeenAt is when the endpoint last delivered a batch; nil until one
	// lands.
	LastSeenAt *time.Time
}

// OutpostEndpoints is an outpost's endpoints and the outpost they belong to.
type OutpostEndpoints struct {
	// OutpostID is the outpost's id, the topic a live page follows it by.
	OutpostID string
	Endpoints []OutpostEndpoint
}

// ListOutpostEndpoints returns the endpoints the named outpost collects, as
// the one placement resolver gives them, filtered by the caller's component
// read scope as ListEndpoints is (an endpoint with no component shows only to
// an all read). An outpost is fleet-wide, so it needs an all outpost read; an
// outpost the caller cannot read and one that does not exist are the one
// ErrOutpostNotFound, so the answer says nothing of which. One statement,
// whatever the outpost carries: the placement is worked out for the
// endpoints that could be on this outpost, not for the whole fleet.
func (p *PG) ListOutpostEndpoints(ctx context.Context, name string, outpostRead, componentRead scope.Set) (*OutpostEndpoints, error) {
	if err := RejectAddressForm("outpost", name); err != nil {
		return nil, err
	}
	if !outpostRead.All {
		return nil, ErrOutpostNotFound
	}
	out := &OutpostEndpoints{Endpoints: []OutpostEndpoint{}}
	if err := p.pool.QueryRow(ctx, `select user_id::text from outpost where name = $1`, name).Scan(&out.OutpostID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrOutpostNotFound
		}
		return nil, fmt.Errorf("storage: outpost endpoints %q: %w", name, err)
	}
	if componentRead.Empty() {
		return out, nil
	}
	// $1 the outpost's name, $2 and $3 the live observer's arguments, $4 the
	// verdict's key; the scope filter's arguments follow.
	args := []any{name, transportNames(), nativeKeys(), probekeys.EndpointReachable}
	// An all read sees every endpoint, a component-less one too; a scoped
	// read matches through the component, so a component-less endpoint has
	// no match and stays hidden, as on the endpoint list.
	with, pred := "", "true"
	if !componentRead.All {
		f := newReadFilter(componentTable, componentRead, len(args)+1)
		if f.With == "" {
			return out, nil // every scope root is malformed: nothing is in scope
		}
		with, pred = f.With, f.Pred("c.id")
		args = append(args, f.Args...)
	}
	rows, err := p.pool.Query(ctx, with+`
		select i.id::text, i.name, coalesce(i.label, ''), i.transport,
			c.id::text, c.name, coalesce(nullif(btrim(c.label), ''), c.name),
			s.id::text, s.name, coalesce(nullif(btrim(s.label), ''), s.name),
			l.id::text, l.name, coalesce(nullif(btrim(l.label), ''), l.name),
			exists (select 1 from task t where t.endpoint_id = i.id and t.enabled),
			v.value, v.ts, el.last_seen_at
		from endpoint i
		`+placementForSQL("i", "pl", candidateEndpointsSQL("$1"))+`
		left join component c on c.id = i.component
		left join membership_relationship m on m.upstream_component_id = c.id and m.is_primary
		left join system s on s.id = m.downstream_system_id
		left join location l on l.id = c.location_id
		left join endpoint_live el on el.endpoint_id = i.id
		left join lateral (
			select property.value #>> '{}' as value, property.ts from property
			where property.component_id = i.component
			  and property.property_type_id = (select id from property_type_in_effect() where name = $4)
			  and property.instance = i.name and property.provenance = 'observed'
			  and `+liveObserverOfSQL("property", "i.component", "$4", "$2", "$3")+`
			order by property.ts desc, property.id desc
			limit 1) v on true
		where pl.outpost_id = (select user_id from outpost where name = $1)
		  and `+pred+`
		order by i.label nulls last, i.name`, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: outpost endpoints %q: %w", name, err)
	}
	defer rows.Close()
	for rows.Next() {
		var e OutpostEndpoint
		if err := rows.Scan(&e.ID, &e.Name, &e.Label, &e.Transport,
			&e.ComponentID, &e.Component, &e.ComponentLabel,
			&e.SystemID, &e.System, &e.SystemLabel,
			&e.LocationID, &e.Location, &e.LocationLabel,
			&e.TaskEnabled, &e.Reach, &e.ReachAt, &e.LastSeenAt); err != nil {
			return nil, fmt.Errorf("storage: scan outpost endpoint: %w", err)
		}
		out.Endpoints = append(out.Endpoints, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: outpost endpoints %q: %w", name, err)
	}
	return out, nil
}
