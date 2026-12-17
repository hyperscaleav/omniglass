package storage

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/relationship"
)

// The row a relationship is on (#3634): the word the component's driver counts
// such rows by (outlet, port), and whether the component still reports it. An
// instance is a row of one of the component's tables, the one whose driver
// poll counts rows by a word the type's instances go by (relationship.RowNoun):
// port 3 of a switch is a row of its ports and never of its neighbors.

// rowAsk is one component's row to read: its component, its instance and the
// words the row may go by.
type rowAsk struct {
	componentID, instance string
	nouns                 []string
}

// rowRead is what the component's drivers and tables say of a row. noun is
// empty when no driver of the component has a word for it, or when a row never
// reported could be of two kinds.
type rowRead struct {
	noun         string
	presence     string
	missingSince *time.Time
}

// readRows reads every asked row in one statement, in the order asked.
func readRows(ctx context.Context, q querier, asks []rowAsk) ([]rowRead, error) {
	if len(asks) == 0 {
		return nil, nil
	}
	comps, instances, nouns := make([]string, len(asks)), make([]string, len(asks)), make([]string, len(asks))
	for i, a := range asks {
		comps[i], instances[i], nouns[i] = a.componentID, a.instance, strings.Join(a.nouns, ",")
	}
	// named is a driver that names its rows itself (static instances), which
	// keeps no list of what was reported, so nothing can be said of the row.
	rows, err := q.Query(ctx, `
		with ask as materialized (
			select a.n, a.component, a.instance, string_to_array(a.nouns, ',') as nouns
			from unnest($1::uuid[], $2::text[], $3::text[]) with ordinality as a(component, instance, nouns, n)
		), ep as materialized (
			select e.id, e.component, e.driver_id from endpoint e where e.component in (select component from ask)
		), poll as materialized (
			select d.id as driver_id, pl->>'name' as name, pl->>'row' as noun, jsonb_path_exists(pl, '$ ? (`+pollReadsTable+`)') as reads_table
			from driver d cross join lateral jsonb_array_elements(case when jsonb_typeof(d.spec->'polls') = 'array' then d.spec->'polls' else '[]'::jsonb end) pl
			where d.id in (select driver_id from ep) and coalesce(pl->>'row', '') <> ''
		), tab as (
			select ask.n, ask.instance, ep.id as endpoint_id, poll.name, poll.noun, poll.reads_table
			from ask join ep on ep.component = ask.component join poll on poll.driver_id = ep.driver_id and poll.noun = any(ask.nouns)
		), kind as (
			select n, case when count(distinct noun) = 1 then min(noun) else '' end as noun, bool_or(not reads_table) as named from tab group by n
		), seen as (
			select tab.n, min(tab.noun) as noun, bool_or(ti.ended_at is null and ti.missing_since is null) as live,
				bool_or(ti.ended_at is null) as held, min(ti.missing_since) filter (where ti.ended_at is null) as missing_since
			from tab join table_instance ti on ti.endpoint_id = tab.endpoint_id and ti.function_name = tab.name and ti.instance = tab.instance
			group by tab.n
		)
		select ask.n, coalesce(seen.noun, kind.noun, ''), case
			when seen.live then '`+presenceLive+`' when seen.held then '`+presenceMissing+`' when seen.n is not null then '`+presenceEnded+`'
			when kind.named then '`+presenceUnknown+`' else '`+presenceNeverReported+`' end,
			case when seen.held and not seen.live then seen.missing_since end
		from ask left join kind on kind.n = ask.n left join seen on seen.n = ask.n`, comps, instances, nouns)
	if err != nil {
		return nil, fmt.Errorf("storage: the rows relationships are on: %w", err)
	}
	defer rows.Close()
	out := make([]rowRead, len(asks))
	for rows.Next() {
		var n int
		var r rowRead
		if err := rows.Scan(&n, &r.noun, &r.presence, &r.missingSince); err != nil {
			return nil, fmt.Errorf("storage: the rows relationships are on: %w", err)
		}
		out[n-1] = r
	}
	return out, rows.Err()
}

// readRelationshipRows fills, for each relationship on no record, the word for
// the row at each end and, where nothing else says it, the upstream row's
// presence. A record is the service's own and reads from its relationship.
func readRelationshipRows(ctx context.Context, q querier, rels []*Relationship) error {
	var asks []rowAsk
	var set []func(rowRead)
	for _, r := range rels {
		t, _ := relationship.ByName(r.Type)
		if r.UpstreamInstance != "" && r.Key == "" && r.UpstreamKind == relationship.KindComponent {
			asks = append(asks, rowAsk{r.UpstreamID, r.UpstreamInstance, relationship.RowNouns(t.UpstreamInstances)})
			set = append(set, func(row rowRead) {
				r.UpstreamRow = row.noun
				if r.EndedAt == nil && !t.HasExtraColumn("key") {
					r.Presence, r.MissingSince = row.presence, row.missingSince
				}
			})
		}
		if r.DownstreamInstance != nil && r.DownstreamKind == relationship.KindComponent {
			asks = append(asks, rowAsk{r.DownstreamID, *r.DownstreamInstance, relationship.RowNouns(t.DownstreamInstances)})
			set = append(set, func(row rowRead) { r.DownstreamRow = row.noun })
		}
	}
	rows, err := readRows(ctx, q, asks)
	if err != nil {
		return err
	}
	for i, row := range rows {
		set[i](row)
	}
	return nil
}
