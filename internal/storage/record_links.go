package storage

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// A service keeps what it reports about a record on itself, under the
// record's instance (#3820, ADR-3820): the record's value, which is the
// relationship's upstream_instance. Which component the record describes is
// the relationship, and a read of that component takes the service's rows
// through it, by time. These are the pieces every component read shares, so
// no reader draws the line elsewhere.
//
// A row taken through a relationship reads as a value that came through the
// service always has (ADR-1282): no instance of its own (the service's
// endpoint is no endpoint of the component), its source <service>/<endpoint>,
// and the service as its upstream_component_id. So the origin line, the
// observer and the liveness test read it as they read a fanned row.
//
// A current read takes the live relationships only, and every value the
// record holds, whatever its time: a property is a state, so a value
// reported before the relationship began still holds. A history read takes
// every relationship that named the component, live or ended, and only the
// rows inside each one's time (from its start to its end), so a record that
// moved from one component to another leaves each one's past where it was.
//
// A record's sample that names an instance of its own (value/instance, a part
// of the thing) is kept on the service and is not read through the
// relationship yet.

// recordLinksSQL is the relationships that name the component owner (an SQL
// expression) as what a service's record describes (recordLinksWhereSQL).
func recordLinksSQL(owner string, history bool) string {
	return recordLinksWhereSQL("r.downstream_component_id = "+owner, history)
}

// recordLinksWhereSQL is the relationships of services' records to
// components that hold where (an SQL predicate over r, a row of recordRows),
// as (service, service_name, component, record, valid_from, valid_to): live
// ones only, from the start of time, for a current read; every one, from its
// start to its end, for a history read.
func recordLinksWhereSQL(where string, history bool) string {
	from, to, live := "'-infinity'::timestamptz", "'infinity'::timestamptz", " and r.ended_at is null"
	if history {
		from, to, live = "r.created_at", "coalesce(r.ended_at, 'infinity'::timestamptz)", ""
	}
	return `(select r.upstream_component_id as service, sc.name as service_name, r.downstream_component_id as component,
			r.value as record, ` + from + ` as valid_from, ` + to + ` as valid_to
		from ` + recordRows + ` r join component sc on sc.id = r.upstream_component_id
		where r.downstream_component_id is not null and ` + where + live + `)`
}

// linkedSourceSQL is how a row taken through a relationship names its
// observer: the service's current name and the row's own source, its
// endpoint.
func linkedSourceSQL(links, row string) string {
	return links + `.service_name || '/' || ` + row + `.source`
}

// ownerMetricSeriesSQL is the metric series an owner reads (kind and owner
// are SQL expressions), as (id, owner_kind, owner_id, metric_type_id,
// instance, provenance, source, upstream_component_id, valid_from,
// valid_to): its own, for all time, and for a component each series a
// service keeps under a record that names it (recordLinksSQL), inside that
// relationship's time. A reader bounds a series' samples by valid_from and
// valid_to.
func ownerMetricSeriesSQL(kind, owner string, history bool) string {
	return `(select s.id, s.owner_kind, s.owner_id, s.metric_type_id, s.instance, s.provenance, s.source, s.upstream_component_id,
			'-infinity'::timestamptz as valid_from, 'infinity'::timestamptz as valid_to
		from metric_series s where s.owner_id = ` + owner + ` and s.owner_kind = ` + kind + `
		union all
		select s.id, 'component'::text, ` + owner + `, s.metric_type_id, ''::text, s.provenance, ` + linkedSourceSQL("l", "s") + `, l.service,
			l.valid_from, l.valid_to
		from ` + recordLinksSQL(owner, history) + ` l
		join metric_series s on s.owner_id = l.service and s.owner_kind = 'component' and s.instance = l.record
			and s.upstream_component_id is null
		where ` + kind + ` = 'component')`
}

// eventCols is every column of event, in the table's order, as a row taken
// through a relationship lists them too.
const eventCols = `id, ts, owner_kind, instance, message, attributes, provenance, source, source_rule, source_rule_version,
	component_id, system_id, location_id, outpost_id, event_type_id, origin, source_event_id, correlation_id,
	source_log_line_id, derived_by_rule_id, alarm_id, upstream_component_id`

// componentEventsSQL is the events the components that match reads (match
// is the right side of a comparison with a component's id, such as
// "= $1::uuid" or "= any($1::uuid[])"), shaped as the event table so a reader
// can alias it event: their own, and every event a service keeps under a
// record that names one of them, inside the relationship's time.
func componentEventsSQL(match string) string {
	return `(select ` + eventCols + ` from event where component_id ` + match + `
		union all
		select e.id, e.ts, e.owner_kind, ''::text, e.message, e.attributes, e.provenance, ` + linkedSourceSQL("l", "e") + `,
			e.source_rule, e.source_rule_version, l.component, e.system_id, e.location_id, e.outpost_id, e.event_type_id,
			e.origin, e.source_event_id, e.correlation_id, e.source_log_line_id, e.derived_by_rule_id, e.alarm_id, l.service
		from ` + recordLinksWhereSQL("r.downstream_component_id "+match, true) + ` l
		join event e on e.component_id = l.service and e.instance = l.record and e.upstream_component_id is null
			and e.ts >= l.valid_from and e.ts < l.valid_to)`
}

// logLineCols is every column of log_line, in the table's order.
const logLineCols = `id, ts, instance, component_id, source, severity, facility, message, attributes, labels,
	correlation_id, received_at, upstream_component_id`

// componentLogLinesSQL is componentEventsSQL on the log lane, shaped as
// log_line, inside the relationship's time by when a line arrived. A line
// keeps its own source (a log line names the channel it came on, not an
// observer).
func componentLogLinesSQL(match string) string {
	return `(select ` + logLineCols + ` from log_line where component_id ` + match + `
		union all
		select g.id, g.ts, ''::text, l.component, g.source, g.severity, g.facility, g.message, g.attributes, g.labels,
			g.correlation_id, g.received_at, l.service
		from ` + recordLinksWhereSQL("r.downstream_component_id "+match, true) + ` l
		join log_line g on g.component_id = l.service and g.instance = l.record and g.upstream_component_id is null
			and coalesce(g.received_at, g.ts) >= l.valid_from and coalesce(g.received_at, g.ts) < l.valid_to)`
}

// propertyRowCols is every column of property, in the table's order.
const propertyRowCols = `id, ts, owner_kind, instance, provenance, source, source_rule, source_rule_version, event_id,
	component_id, system_id, location_id, outpost_id, property_type_id, value, command_id, source_rule_id,
	upstream_component_id, cause, root_alarm_id`

// componentPropertiesSQL is the property rows a component reads (owner an
// SQL expression), shaped as property: its own, and every row a service
// keeps under a record that names it (recordLinksSQL): for a history read,
// every relationship's rows inside its time; for a current read, the live
// relationships' rows, whatever their time.
func componentPropertiesSQL(owner string, history bool) string {
	return `(select ` + propertyRowCols + ` from property where component_id = ` + owner + `
		union all
		select v.id, v.ts, v.owner_kind, ''::text, v.provenance, ` + linkedSourceSQL("l", "v") + `, v.source_rule, v.source_rule_version,
			v.event_id, ` + owner + `, v.system_id, v.location_id, v.outpost_id, v.property_type_id, v.value, v.command_id,
			v.source_rule_id, l.service, v.cause, v.root_alarm_id
		from ` + recordLinksSQL(owner, history) + ` l
		join property v on v.component_id = l.service and v.instance = l.record and v.upstream_component_id is null
			and v.ts >= l.valid_from and v.ts < l.valid_to)`
}

// serviceLinksSQL is every relationship of the service's records to a
// component (service an SQL expression), live or ended, each from its start
// to its end: what a read of what the service reported takes its rows
// through.
func serviceLinksSQL(service string) string {
	return recordLinksWhereSQL("r.upstream_component_id = "+service, true)
}

// reportedLinksSQL is serviceLinksSQL once per component and record: the
// newest relationship of each record to each component, what a read of the
// service's current reports on others names.
func reportedLinksSQL(service string) string {
	return `(select distinct on (x.component, x.record) x.* from ` + serviceLinksSQL(service) + ` x
		order by x.component, x.record, x.valid_from desc)`
}

// reportedMetricSeriesSQL is the metric series a service reported on others
// (service an SQL expression), as (id, owner_kind, owner_id, metric_type_id,
// instance, provenance, source, upstream_component_id, valid_to): the rows
// that landed on another owner naming it as their upstream_component_id, and
// each series it keeps under a record, once for the component the record's
// newest relationship names, up to that relationship's end.
func reportedMetricSeriesSQL(service string) string {
	return `(select s.id, s.owner_kind, s.owner_id, s.metric_type_id, s.instance, s.provenance, s.source, s.upstream_component_id,
			'infinity'::timestamptz as valid_to
		from metric_series s where s.upstream_component_id = ` + service + `
		union all
		select s.id, 'component'::text, l.component, s.metric_type_id, ''::text, s.provenance, ` + linkedSourceSQL("l", "s") + `, l.service, l.valid_to
		from ` + reportedLinksSQL(service) + ` l
		join metric_series s on s.owner_id = l.service and s.owner_kind = 'component' and s.instance = l.record
			and s.upstream_component_id is null)`
}

// reportedEventsSQL is the events a service reported on others (service an
// SQL expression), shaped as event: the rows on another owner naming it as
// their upstream_component_id, and each event it keeps under a record, on the
// component the record's relationship named when the event happened.
func reportedEventsSQL(service string) string {
	return `(select ` + eventCols + ` from event where upstream_component_id = ` + service + `
		union all
		select e.id, e.ts, e.owner_kind, ''::text, e.message, e.attributes, e.provenance, ` + linkedSourceSQL("l", "e") + `,
			e.source_rule, e.source_rule_version, l.component, e.system_id, e.location_id, e.outpost_id, e.event_type_id,
			e.origin, e.source_event_id, e.correlation_id, e.source_log_line_id, e.derived_by_rule_id, e.alarm_id, l.service
		from ` + serviceLinksSQL(service) + ` l
		join event e on e.component_id = l.service and e.instance = l.record and e.upstream_component_id is null
			and e.ts >= l.valid_from and e.ts < l.valid_to)`
}

// reportedLogLinesSQL is reportedEventsSQL on the log lane, shaped as
// log_line, by when a line arrived.
func reportedLogLinesSQL(service string) string {
	return `(select ` + logLineCols + ` from log_line where upstream_component_id = ` + service + `
		union all
		select g.id, g.ts, ''::text, l.component, g.source, g.severity, g.facility, g.message, g.attributes, g.labels,
			g.correlation_id, g.received_at, l.service
		from ` + serviceLinksSQL(service) + ` l
		join log_line g on g.component_id = l.service and g.instance = l.record and g.upstream_component_id is null
			and coalesce(g.received_at, g.ts) >= l.valid_from and coalesce(g.received_at, g.ts) < l.valid_to)`
}

// recordRoute is where a series a service keeps under a record is evaluated
// (#3820): on the component a live relationship links the record to, as a
// value that came through the service.
type recordRoute struct {
	component, serviceName string
}

// routedMark is the series a rule on the component evaluates in place of m,
// a series the service keeps under the record r links: the component's own
// value (no instance), its observer the service's endpoint,
// <service>/<endpoint>, as a value that came through a service reads. Pure.
func routedMark(m seriesMark, r recordRoute) seriesMark {
	return seriesMark{lane: m.lane, component: r.component, key: m.key, instance: "", source: r.serviceName + "/" + m.source}
}

// recordRoutes reads, in one statement, where each mark that names an
// instance is evaluated when a live relationship links its owner's record of
// that value to a component (recordRoute). A mark with no instance, or with
// no live relationship, is not in the map: it is evaluated on its own owner.
// Two records of one service that share a value (two keys) go to the one
// whose key sorts first.
func recordRoutes(ctx context.Context, tx pgx.Tx, marks []seriesMark) (map[seriesMark]recordRoute, error) {
	type pair struct{ c, i string }
	seen := map[pair]bool{}
	var cs, is []string
	for _, m := range marks {
		k := pair{m.component, m.instance}
		if m.instance == "" || seen[k] {
			continue
		}
		seen[k] = true
		cs, is = append(cs, m.component), append(is, m.instance)
	}
	if len(cs) == 0 {
		return nil, nil
	}
	rows, err := tx.Query(ctx, `select distinct on (k.c, k.i) k.c::text, k.i, r.downstream_component_id::text, sc.name
		from unnest($1::uuid[], $2::text[]) as k(c, i)
		join `+recordRows+` r on r.upstream_component_id = k.c and r.value = k.i and r.ended_at is null
			and r.downstream_component_id is not null
		join component sc on sc.id = k.c
		order by k.c, k.i, r.key_id`, cs, is)
	if err != nil {
		return nil, fmt.Errorf("storage: route record series: %w", err)
	}
	defer rows.Close()
	to := map[pair]recordRoute{}
	for rows.Next() {
		var k pair
		var r recordRoute
		if err := rows.Scan(&k.c, &k.i, &r.component, &r.serviceName); err != nil {
			return nil, fmt.Errorf("storage: route record series: %w", err)
		}
		to[k] = r
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(to) == 0 {
		return nil, nil
	}
	out := map[seriesMark]recordRoute{}
	for _, m := range marks {
		if r, ok := to[pair{m.component, m.instance}]; ok {
			out[m] = r
		}
	}
	return out, nil
}

// evaluatedAs is the series a rule evaluates for m and the component the
// value came through ("" for a component's own value): m routed when routes
// sends it to a component (routedMark), else m with managedBy, its own. Pure.
func evaluatedAs(m seriesMark, managedBy string, routes map[seriesMark]recordRoute) (seriesMark, string) {
	if r, ok := routes[m]; ok {
		return routedMark(m, r), m.component
	}
	return m, managedBy
}

// markLinkedRecordsDue marks due, in tx, every series a service keeps under
// a record that the relationships ids now link to a component, on a key an
// enabled component event rule reads (#3820): the component's rules then
// evaluate the record's current value, as they would a value that had just
// landed. A property is a state, so a value reported before the link may
// already be past its rule's sustain. The mark is dated by the link and is
// old enough for the next tick's backstop to read.
func markLinkedRecordsDue(ctx context.Context, tx pgx.Tx, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `insert into component_event_due (component_id, lane, key, instance, source, ts, marked_at, eval_key)
		select x.c, x.lane, x.key, x.instance, x.source, now(), now() - interval '1 second',
			`+evalKeySQL("'component'", "x.c", "null::uuid", "null::uuid")+`
		from (
			select distinct ms.owner_id as c, 'metric'::text as lane, mt.name as key, ms.instance, ms.source
			from `+recordRows+` r
			join metric_series ms on ms.owner_id = r.upstream_component_id and ms.owner_kind = 'component'
				and ms.instance = r.value and ms.upstream_component_id is null and ms.provenance = 'observed'
			join metric_type mt on mt.id = ms.metric_type_id
			where r.id = any($1::uuid[]) and r.downstream_component_id is not null
				and exists (select 1 from component_event_rule ru where ru.enabled and ru.sample_lane = 'metric' and ru.sample_key = mt.name)
			union
			select distinct pr.component_id, 'property', pt.name, pr.instance, pr.source
			from `+recordRows+` r
			join property pr on pr.component_id = r.upstream_component_id and pr.instance = r.value
				and pr.upstream_component_id is null and pr.provenance = 'observed'
			join property_type pt on pt.id = pr.property_type_id
			where r.id = any($1::uuid[]) and r.downstream_component_id is not null
				and exists (select 1 from component_event_rule ru where ru.enabled and ru.sample_lane = 'property' and ru.sample_key = pt.name)
		) x
		order by x.c, x.lane, x.key, x.instance, x.source
		on conflict (component_id, lane, key, instance, source) do update
			set ts = greatest(component_event_due.ts, excluded.ts), marked_at = least(component_event_due.marked_at, excluded.marked_at),
				eval_key = excluded.eval_key`, ids); err != nil {
		return fmt.Errorf("storage: mark the linked records due: %w", err)
	}
	return nil
}

// endLinkedStreaks ends, in tx, the streaks the record the relationship id
// links held on its component (#3820): a rule's pending fire or clear on the
// component's own value, on a key the service keeps under the record. Once
// the relationship ends, the record's values no longer describe the
// component, so what they had started there does not go on. Each streak's
// series lock is taken first, in order, as an evaluation takes it.
func endLinkedStreaks(ctx context.Context, tx pgx.Tx, id string) error {
	rows, err := tx.Query(ctx, `select st.rule_id::text, st.component_id::text
		from `+recordRows+` r
		join component_event_rule_state st on st.component_id = r.downstream_component_id and st.instance = ''
		join component_event_rule ru on ru.id = st.rule_id
		where r.id = $1::uuid and r.downstream_component_id is not null
			and ((ru.sample_lane = 'metric' and exists (select 1 from metric_series ms join metric_type_in_effect() mt on mt.id = ms.metric_type_id
					where ms.owner_id = r.upstream_component_id and ms.owner_kind = 'component' and ms.instance = r.value
						and ms.upstream_component_id is null and mt.name = ru.sample_key))
				or (ru.sample_lane = 'property' and exists (select 1 from property pr join property_type_in_effect() pt on pt.id = pr.property_type_id
					where pr.component_id = r.upstream_component_id and pr.instance = r.value
						and pr.upstream_component_id is null and pt.name = ru.sample_key)))
		order by 1, 2`, id)
	if err != nil {
		return fmt.Errorf("storage: the linked record's streaks: %w", err)
	}
	type streak struct{ rule, component string }
	held, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (streak, error) {
		var s streak
		return s, r.Scan(&s.rule, &s.component)
	})
	if err != nil {
		return fmt.Errorf("storage: the linked record's streaks: %w", err)
	}
	for _, s := range held {
		if err := lockRuleSeries(ctx, tx, s.rule, s.component, ""); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `delete from component_event_rule_state where rule_id = $1 and component_id = $2 and instance = ''`,
			s.rule, s.component); err != nil {
			return fmt.Errorf("storage: end the linked record's streak: %w", err)
		}
	}
	return nil
}
