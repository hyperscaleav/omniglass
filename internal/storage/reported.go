package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// What a managing component reported on others (#3739): the values, events and
// log lines it sent that landed on a component or a system it manages or
// schedules. Each read starts from that component's manages and schedules
// relationships, the ended ones too, so data that landed before a relationship
// ended still shows, then reads what those owners hold that it reported
// (upstream_component_id). That keeps the read on the owner's own indexes and
// adds none to the largest tables.
//
// A reader needs view on both ends: the managing component (the route's check)
// and the owner. An owner the reader cannot view is left out, with no count of
// it (revised 2026-12-18: a count would tell one tenant how many systems another
// has).

// reportedOwners are the components and systems a managing component has ever
// managed or scheduled that the reader may view.
type reportedOwners struct {
	components, systems []string
	// ended holds the owners whose every relationship with the managing
	// component has ended: what they hold arrived, and is no longer being
	// reported.
	ended map[string]bool
}

// ReportedOwner narrows a reported read to one component or system, for a page
// that shows what a managing component reported on that one thing (#3739). The
// caller has already resolved it in the reader's view; the storage read only
// narrows.
type ReportedOwner struct {
	Kind string // "component" or "system"
	ID   string
}

// onlyOwner is the one owner a read was narrowed to, if any.
func onlyOwner(only []ReportedOwner) (ReportedOwner, bool) {
	if len(only) == 0 {
		return ReportedOwner{}, false
	}
	return only[0], true
}

// reportedOwnersOf reads the owners the managing component's manages and
// schedules relationships point to (ended ones too) and keeps the ones the
// reader may view. With one given, it reads that owner's relationships alone,
// so a component with thousands of records reads one thing's.
func reportedOwnersOf(ctx context.Context, q querier, managerID string, comp, sys scope.Set, only ...ReportedOwner) (reportedOwners, error) {
	narrow, args := "", []any{managerID}
	one, narrowed := onlyOwner(only)
	if narrowed {
		col := "downstream_component_id"
		if one.Kind == "system" {
			col = "downstream_system_id"
		}
		narrow, args = " and "+col+" = $2::uuid", append(args, one.ID)
	}
	rows, err := q.Query(ctx, `select downstream_component_id::text, downstream_system_id::text, bool_or(ended_at is null)
		from `+recordRows+` r where upstream_component_id = $1::uuid`+narrow+`
		group by downstream_component_id, downstream_system_id`, args...)
	if err != nil {
		return reportedOwners{}, fmt.Errorf("storage: read what %s manages: %w", managerID, err)
	}
	var comps, syss []string
	ended := map[string]bool{}
	for rows.Next() {
		var c, s *string
		var live bool
		if err := rows.Scan(&c, &s, &live); err != nil {
			rows.Close()
			return reportedOwners{}, fmt.Errorf("storage: read what %s manages: %w", managerID, err)
		}
		if c != nil {
			comps = append(comps, *c)
			ended[*c] = !live
		}
		if s != nil {
			syss = append(syss, *s)
			ended[*s] = !live
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return reportedOwners{}, err
	}
	out := reportedOwners{ended: ended}
	for _, side := range []struct {
		tbl  scopeTable
		set  scope.Set
		ids  []string
		seen *[]string
	}{{componentTable, comp, comps, &out.components}, {systemTable, sys, syss, &out.systems}} {
		visible, err := inScopeIDs(ctx, q, side.tbl, side.ids, side.set)
		if err != nil {
			return reportedOwners{}, err
		}
		for _, id := range side.ids {
			if visible[id] {
				*side.seen = append(*side.seen, id)
			}
		}
	}
	return out, nil
}

// ReportedValue is one current value a managing component reported on another owner.
type ReportedValue struct {
	Kind     string // "metric" or "property"
	Key      string
	Label    string
	Unit     string
	Instance string
	Value    json.RawMessage
	// TS is when the value last changed (a property is stored only then) or, for
	// a metric, when its newest sample was taken. ObservedAt is when the managing component
	// last reported it, which is later than TS for a property that stood still.
	TS         time.Time
	ObservedAt time.Time
	OwnerKind  string // "component" or "system"
	OwnerID    string
	Owner      string // its current name
	// Endpoint is the managing component's endpoint the series came through: one
	// that reports one key through two endpoints keeps two series, and this tells
	// them apart.
	Endpoint string
	// RelationshipEnded is true when every relationship that placed the value on
	// its owner has ended, so the value is history and not current.
	RelationshipEnded bool
}

// ReportedValues is the page of values a managing component reported and the
// number the reader may view in all.
type ReportedValues struct {
	Rows  []ReportedValue
	Total int
}

// ReportedValues lists the current value of every series the managing component reported
// on the components and systems it manages or schedules, by owner name, key and instance,
// the first limit of them. compRead and sysRead are the reader's view of each
// tier.
func (p *PG) ReportedValues(ctx context.Context, managerID string, limit int, compRead, sysRead scope.Set, only ...ReportedOwner) (ReportedValues, error) {
	owners, err := reportedOwnersOf(ctx, p.pool, managerID, compRead, sysRead, only...)
	if err != nil {
		return ReportedValues{}, err
	}
	viewable := append(append([]string{}, owners.components...), owners.systems...)
	var out ReportedValues
	if len(viewable) == 0 {
		return out, nil
	}
	// What the managing component keeps under a record that names one of the
	// components (#3820) is read only when a relationship ever named one.
	linked, err := anyLinked(ctx, p.pool, owners.components, true)
	if err != nil {
		return out, err
	}
	series, keptCount := `(select s.*, 'infinity'::timestamptz as valid_to from metric_series s where s.upstream_component_id = $1::uuid)`, ""
	if linked {
		series = reportedMetricSeriesSQL("$1::uuid")
		keptCount = `
		+ (select count(*) from ` + reportedLinksSQL("$1::uuid") + ` l
			join property_observed o on o.component_id = $1::uuid and o.instance = l.record and o.provenance = 'observed'
			where l.component = any($2::uuid[]))`
	}
	if err := p.pool.QueryRow(ctx, `select
		(select count(*) from `+series+` s where s.provenance = 'observed' and s.owner_id = any($2::uuid[]))
		+ (select count(*) from property_observed o where o.observer like $1::text || '/%' and o.provenance = 'observed' and o.owner_id = any($2::uuid[]))`+keptCount,
		managerID, viewable).Scan(&out.Total); err != nil {
		return out, fmt.Errorf("storage: count what %s reported: %w", managerID, err)
	}
	if limit <= 0 {
		return out, nil
	}
	lane, err := p.metricLane(ctx, p.pool)
	if err != nil {
		return out, err
	}
	// The page of series is picked first, and only then is each one's newest
	// sample read, so the read costs the page and not the number of series. A
	// series kept under a record whose relationship has ended reads its value
	// as of that end.
	newest := metricNewestSQL("p.id", lane)
	if linked {
		newest = `select * from (` + metricNewestSQL("p.id", lane) + `) nn where p.valid_to = 'infinity'
			union all
			select * from (` + metricAsOfSQL("p.id", "p.valid_to", lane) + `) na where p.valid_to <> 'infinity'`
	}
	metrics, err := p.pool.Query(ctx, `
		with picked as (
			select s.id, s.owner_kind, s.owner_id, `+ownerNameSQL("s.owner_id")+` as owner, mt.name as key, coalesce(mt.label, '') as label,
				coalesce(mt.unit, '') as unit, s.instance, regexp_replace(s.source, '^.*/', '') as endpoint, s.valid_to
			from `+series+` s
			join metric_type mt on mt.id = s.metric_type_id
			where s.provenance = 'observed' and s.owner_id = any($2::uuid[])
			order by owner, mt.name, s.instance, endpoint
			limit $3)
		select 'metric', p.owner_kind, p.owner_id::text, p.owner, p.key, p.label, p.unit, p.instance, n.ts, to_jsonb(n.value), p.endpoint, n.ts
		from picked p
		cross join lateral (`+newest+`) n
		order by p.owner, p.key, p.instance, p.endpoint`, managerID, viewable, limit)
	if err != nil {
		return out, fmt.Errorf("storage: read the metrics %s reported: %w", managerID, err)
	}
	if out.Rows, err = collectReportedValues(metrics, out.Rows); err != nil {
		return out, err
	}
	for _, arm := range []struct {
		kind, col string
		ids       []string
	}{{"component", "component_id", owners.components}, {"system", "system_id", owners.systems}} {
		if len(arm.ids) == 0 {
			continue
		}
		// The series come from the stamp table, which holds one row each, and
		// the newest value of each from the owner's own series index
		// (property_series_idx, property_system_series_idx).
		// A component's arm adds the properties the managing component keeps
		// under a record that names the component (#3820): their stamps are
		// the managing component's own, under the record's instance, and their
		// newest value up to the end of the record's newest relationship.
		keptArm, keptRead := "", ""
		if arm.kind == "component" && linked {
			keptRead = `
				union all
				(select kr.ts, kr.value from property kr
				where p.linked and kr.component_id = p.read_owner and kr.property_type_id = p.property_type_id and kr.instance = p.read_instance
				  and kr.provenance = 'observed' and kr.upstream_component_id is null and kr.source = p.endpoint and kr.ts < p.valid_to
				order by kr.ts desc, kr.id desc limit 1)`
			keptArm = `
				union all
				select l.component, o.property_type_id, ''::text, ` + ownerNameSQL("l.component") + `, pt.name, coalesce(pt.label, ''),
					o.observer, o.observed_at, $1::uuid, o.instance, true, l.valid_to
				from ` + reportedLinksSQL("$1::uuid") + ` l
				join property_observed o on o.component_id = $1::uuid and o.instance = l.record and o.provenance = 'observed'
				join property_type pt on pt.id = o.property_type_id
				where l.component = any($2::uuid[])`
		}
		props, err := p.pool.Query(ctx, fmt.Sprintf(`
			with picked as (
				select * from (
				select o.%[2]s as owner_id, o.property_type_id, o.instance, `+ownerNameSQL("o."+arm.col)+` as owner, pt.name as key, coalesce(pt.label, '') as label,
					regexp_replace(o.observer, '^.*/', '') as endpoint, o.observed_at,
					o.%[2]s as read_owner, o.instance as read_instance, false as linked, 'infinity'::timestamptz as valid_to
				from property_observed o
				join property_type pt on pt.id = o.property_type_id
				where o.observer like $1::text || '/%%' and o.provenance = 'observed' and o.%[2]s = any($2::uuid[])%[3]s) x
				order by owner, key, instance, endpoint
				limit $3)
			select 'property', '%[1]s', p.owner_id::text, p.owner, p.key, p.label, '', p.instance, n.ts, n.value, p.endpoint, p.observed_at
			from picked p
			cross join lateral (
				(select pr.ts, pr.value from property pr
				where not p.linked and pr.%[2]s = p.read_owner and pr.property_type_id = p.property_type_id and pr.instance = p.read_instance
				  and pr.provenance = 'observed' and pr.upstream_component_id = $1::uuid
				  and regexp_replace(pr.source, '^.*/', '') = p.endpoint
				order by pr.ts desc, pr.id desc limit 1)%[4]s) n
			order by p.owner, p.key, p.instance, p.endpoint`, arm.kind, arm.col, keptArm, keptRead), managerID, arm.ids, limit)
		if err != nil {
			return out, fmt.Errorf("storage: read the properties %s reported: %w", managerID, err)
		}
		if out.Rows, err = collectReportedValues(props, out.Rows); err != nil {
			return out, err
		}
	}
	for i := range out.Rows {
		out.Rows[i].RelationshipEnded = owners.ended[out.Rows[i].OwnerID]
	}
	sort.SliceStable(out.Rows, func(i, j int) bool {
		a, b := out.Rows[i], out.Rows[j]
		if a.Owner != b.Owner {
			return a.Owner < b.Owner
		}
		if a.Key != b.Key {
			return a.Key < b.Key
		}
		if a.Instance != b.Instance {
			return a.Instance < b.Instance
		}
		return a.Endpoint < b.Endpoint
	})
	if len(out.Rows) > limit {
		out.Rows = out.Rows[:limit]
	}
	return out, nil
}

// ownerNameSQL is the current name of the component or system the uuid
// expression names.
func ownerNameSQL(id string) string {
	return `coalesce((select c.name from component c where c.id = ` + id + `), (select y.name from system y where y.id = ` + id + `), '')`
}

func collectReportedValues(rows pgx.Rows, into []ReportedValue) ([]ReportedValue, error) {
	defer rows.Close()
	for rows.Next() {
		var v ReportedValue
		var raw []byte
		if err := rows.Scan(&v.Kind, &v.OwnerKind, &v.OwnerID, &v.Owner, &v.Key, &v.Label, &v.Unit, &v.Instance, &v.TS, &raw, &v.Endpoint, &v.ObservedAt); err != nil {
			return nil, fmt.Errorf("storage: scan a reported value: %w", err)
		}
		v.Value = copyRaw(raw)
		into = append(into, v)
	}
	return into, rows.Err()
}

// ReportedEvent is one event a managing component reported on another owner.
type ReportedEvent struct {
	ID         int64
	TS         time.Time
	Key        string
	Instance   string
	Message    string
	Attributes []byte
	OwnerKind  string
	OwnerID    string
	Owner      string
}

// ReportedEvents is the events a managing component reported in a window,
// newest first, the first limit of them.
type ReportedEvents struct {
	Rows []ReportedEvent
	// More is true when the reader may view more in the range than Rows holds.
	More bool
}

// eventOwners is the condition that keeps events on the owners given, with its
// arguments added to args. A side with no owners adds nothing, so a read
// narrowed to one thing is an equality on that thing's own column and not an
// either-or the planner cannot use an index for.
func eventOwners(args []any, comps, syss []string) (string, []any) {
	var parts []string
	if len(comps) > 0 {
		args = append(args, comps)
		parts = append(parts, fmt.Sprintf("e.component_id = any($%d::uuid[])", len(args)))
	}
	if len(syss) > 0 {
		args = append(args, syss)
		parts = append(parts, fmt.Sprintf("e.system_id = any($%d::uuid[])", len(args)))
	}
	if len(parts) == 0 {
		return "false", args
	}
	if len(parts) == 1 {
		return parts[0], args
	}
	return "(" + parts[0] + " or " + parts[1] + ")", args
}

// keptPageComponents is the bind parameter (numbered param) a page of what a
// service reported names its components by, as reportedEventsSQL takes it,
// or "" when the page reads no row the service keeps under a record (#3820):
// it shows no component, or none a relationship ever named (anyLinked).
func keptPageComponents(ctx context.Context, q txQuerier, components []string, param int) (string, error) {
	if len(components) == 0 {
		return "", nil
	}
	linked, err := anyLinked(ctx, q, components, true)
	if err != nil || !linked {
		return "", err
	}
	return fmt.Sprintf("$%d::uuid[]", param), nil
}

// ReportedEvents lists the events the managing component reported on the components and
// systems it manages or schedules inside rng, newest first. It reads the managing component's own
// events through event_upstream_ts_idx and keeps those on an owner the
// reader may view.
func (p *PG) ReportedEvents(ctx context.Context, managerID string, rng HistoryRange, limit int, compRead, sysRead scope.Set, only ...ReportedOwner) (ReportedEvents, error) {
	owners, err := reportedOwnersOf(ctx, p.pool, managerID, compRead, sysRead, only...)
	if err != nil {
		return ReportedEvents{}, err
	}
	var out ReportedEvents
	if len(owners.components)+len(owners.systems) == 0 || limit <= 0 {
		return out, nil
	}
	bound, args := rng.predicate("e.ts", managerID, limit+1)
	// eventOwners binds the components first, when there are any.
	comps, err := keptPageComponents(ctx, p.pool, owners.components, len(args)+1)
	if err != nil {
		return out, err
	}
	cond, args := eventOwners(args, owners.components, owners.systems)
	rows, err := p.pool.Query(ctx, fmt.Sprintf(`
		select e.id, e.ts, et.name, e.instance, e.message, e.attributes, e.owner_kind, coalesce(e.component_id, e.system_id)::text,
			`+ownerNameSQL("coalesce(e.component_id, e.system_id)")+`
		from `+reportedEventsSQL("$1::uuid", comps, bound, "$2")+` e
		join event_type et on et.id = e.event_type_id
		where %s and %s
		order by e.ts desc, e.id desc
		limit $2`, bound, cond), args...)
	if err != nil {
		return out, fmt.Errorf("storage: read the events %s reported: %w", managerID, err)
	}
	defer rows.Close()
	for rows.Next() {
		var e ReportedEvent
		if err := rows.Scan(&e.ID, &e.TS, &e.Key, &e.Instance, &e.Message, &e.Attributes, &e.OwnerKind, &e.OwnerID, &e.Owner); err != nil {
			return out, fmt.Errorf("storage: scan a reported event: %w", err)
		}
		out.Rows = append(out.Rows, e)
	}
	if len(out.Rows) > limit {
		out.Rows, out.More = out.Rows[:limit], true
	}
	return out, rows.Err()
}

// ReportedLogs is the log lines a managing component reported in a window,
// newest first, each naming the component it landed on in Component.
type ReportedLogs struct {
	Rows []LogLine
	// More is true when the reader may view more matching lines in the range
	// than Rows holds.
	More bool
}

// ReportedLogs lists the log lines the managing component reported on the components it
// manages inside rng, newest first. A system keeps no log of its own, so a
// line about a system stays on the managing component and is not here.
func (p *PG) ReportedLogs(ctx context.Context, managerID string, rng HistoryRange, limit int, filter LogFilter, compRead scope.Set, only ...ReportedOwner) (ReportedLogs, error) {
	// A system keeps no log of its own, so narrowed to one, nothing is read.
	if one, narrowed := onlyOwner(only); narrowed && one.Kind == "system" {
		return ReportedLogs{}, nil
	}
	owners, err := reportedOwnersOf(ctx, p.pool, managerID, compRead, scope.Set{}, only...)
	if err != nil {
		return ReportedLogs{}, err
	}
	var out ReportedLogs
	bound, args := rng.predicate(logArrival, managerID, limit+1)
	cond, args, err := filter.where(args)
	if err != nil {
		return out, err
	}
	if len(owners.components) == 0 || limit <= 0 {
		return out, nil
	}
	args = append(args, owners.components)
	comps, err := keptPageComponents(ctx, p.pool, owners.components, len(args))
	if err != nil {
		return out, err
	}
	rows, err := p.pool.Query(ctx, fmt.Sprintf(`
		select log_line.id, ts, `+ownerNameSQL("log_line.component_id")+`, log_line.component_id::text, instance, source,
			coalesce(severity, ''), coalesce(facility, ''), message, attributes, labels, coalesce(correlation_id, ''), received_at, %s
		from `+reportedLogLinesSQL("$1::uuid", comps, bound+cond, "$2")+` log_line
		where log_line.component_id = any($%d::uuid[]) and %s%s
		order by %s desc, log_line.id desc
		limit $2`, logUpstreamCols, len(args), bound, cond, logArrival), args...)
	if err != nil {
		return out, fmt.Errorf("storage: read the lines %s reported: %w", managerID, err)
	}
	defer rows.Close()
	for rows.Next() {
		var l LogLine
		if err := rows.Scan(&l.ID, &l.TS, &l.Component, &l.ComponentID, &l.Instance, &l.Source, &l.Severity, &l.Facility, &l.Message, &l.Attributes, &l.Labels, &l.CorrelationID, &l.ReceivedAt, &l.UpstreamID, &l.Upstream, &l.UpstreamThrough); err != nil {
			return out, fmt.Errorf("storage: scan a reported log line: %w", err)
		}
		out.Rows = append(out.Rows, l)
	}
	if len(out.Rows) > limit {
		out.Rows, out.More = out.Rows[:limit], true
	}
	return out, rows.Err()
}
