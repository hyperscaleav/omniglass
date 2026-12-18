package storage

import (
	"context"
	"fmt"

	"github.com/hyperscaleav/omniglass/internal/relationship"
)

// What the upstream last said of the row a relationship is on (#3634): the
// link of the port a component is connected through, and the state of the
// outlet or PoE port that powers it. The console marks a row that is off
// ("port ge2 down", "outlet 3 off"), which is what explains the component
// being dark.
//
// A connection reads the port's link (PortLinkKey), and down means off. A
// power relationship reads the state key its upstream's driver names in its
// power `provides` entry, and the words that entry says mean off. Both ends
// of a listed relationship are already within the caller's read, and a
// component's values are read with the component, so no further check is
// needed here.

// portDownWord is what a switch reports for a port with no link.
const portDownWord = "down"

// stateAsk is one relationship to read the upstream's word for.
type stateAsk struct {
	relType, upstreamID, instance string
}

// readRelationshipStates fills UpstreamState and UpstreamOff on each live
// power and connection relationship that is on a row of a component. It reads
// the whole list in one statement, never one relationship at a time.
func readRelationshipStates(ctx context.Context, q querier, rels []*Relationship) error {
	var at []int
	var asks []stateAsk
	for i, r := range rels {
		if r.EndedAt != nil || r.UpstreamKind != relationship.KindComponent || r.UpstreamInstance == "" || r.Key != "" {
			continue
		}
		if r.Type == relationship.TypePower || r.Type == relationship.TypeConnection {
			at = append(at, i)
			asks = append(asks, stateAsk{r.Type, r.UpstreamID, r.UpstreamInstance})
		}
	}
	if len(asks) == 0 {
		return nil
	}
	types, comps, instances := make([]string, len(asks)), make([]string, len(asks)), make([]string, len(asks))
	for i, a := range asks {
		types[i], comps[i], instances[i] = a.relType, a.upstreamID, a.instance
	}
	rows, err := q.Query(ctx, `
		with ask as materialized (
			select a.n, a.type, a.component, a.instance
			from unnest($1::text[], $2::uuid[], $3::text[]) with ordinality as a(type, component, instance, n)
		), fed as materialized (
			select distinct on (e.component) e.component, pv->'state'->>'key' as key, pv->'state'->'off' as off
			from endpoint e join driver d on d.id = e.driver_id
			cross join lateral jsonb_array_elements(case when jsonb_typeof(d.spec->'provides') = 'array' then d.spec->'provides' else '[]'::jsonb end) pv
			where e.component in (select component from ask where type = '`+relationship.TypePower+`')
			  and pv->>'type' = '`+relationship.TypePower+`' and coalesce(pv->'state'->>'key', '') <> ''
			order by e.component, e.name
		), keyed as (
			select ask.n, ask.component, ask.instance, '`+PortLinkKey+`' as key, '["`+portDownWord+`"]'::jsonb as off
			from ask where ask.type = '`+relationship.TypeConnection+`'
			union all
			select ask.n, ask.component, ask.instance, fed.key, fed.off from ask join fed on fed.component = ask.component where ask.type = '`+relationship.TypePower+`'
		), kind as materialized (
			select t.id, t.name from property_type_in_effect() t where t.name in (select key from keyed)
		)
		select k.n, v.value, coalesce(k.off ? v.value, false)
		from keyed k join kind on kind.name = k.key
		join lateral (
			select p.value #>> '{}' as value from property p
			where p.component_id = k.component and p.property_type_id = kind.id and p.instance = k.instance and p.provenance = 'observed'
			  and `+liveObserverOfSQL("p", "k.component", "k.key", "$4", "$5")+`
			order by p.ts desc, p.id desc limit 1) v on true`, types, comps, instances, transportNames(), nativeKeys())
	if err != nil {
		return fmt.Errorf("storage: what the upstreams said of their rows: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var n int
		var said string
		var off bool
		if err := rows.Scan(&n, &said, &off); err != nil {
			return fmt.Errorf("storage: what the upstreams said of their rows: %w", err)
		}
		rels[at[n-1]].UpstreamState, rels[at[n-1]].UpstreamOff = said, off
	}
	return rows.Err()
}
