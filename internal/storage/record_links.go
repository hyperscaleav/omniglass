package storage

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// A service keeps what it reports about a record on itself, under the
// record's instance (#3820, ADR-3820): the record's key and value
// (RecordInstance), so two keys that share a value keep apart. Which component the record describes is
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

// KeptRecord marks a row a service keeps under one of its records, as the
// fan-out lands it (#3820): Relationship is the relationship that linked the
// record to a component when the batch was resolved, "" when none did. The
// row lands on the service, under the record. While that relationship is live
// the row is evaluated as the component's own value, a value that came
// through the service; while it is not, no rule evaluates it at all, on the
// service or anywhere else.
type KeptRecord struct {
	Relationship string
}

// RecordInstance is the instance a service keeps a record's rows under
// (#3820): the id of the record's key (its property type, which a rename
// does not change), a colon, and the record's value, so two records of one
// service that share a value under two keys (a room and a device both "7")
// never share an instance. A sample that names a part of the record (a
// room's camera) is kept under that, a slash, and the part. Pure.
func RecordInstance(keyID, value, part string) string {
	inst := keyID + ":" + value
	if part != "" {
		inst += "/" + part
	}
	return inst
}

// recordInstanceSQL is RecordInstance of the record a relationship row r (an
// alias of recordRows, or any row with key_id and value) names, as SQL.
func recordInstanceSQL(r string) string {
	return `(` + r + `.key_id::text || ':' || ` + r + `.value)`
}

// recordKeySQL is the key id at the head of a record's instance (an SQL
// expression), or null for an instance that is no record's (a port, the
// empty instance): only an instance that starts with a uuid and a colon is
// cast, so no other instance can fail the read.
func recordKeySQL(instance string) string {
	return `(case when ` + instance + ` ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}:' then left(` + instance + `, 36)::uuid end)`
}

// recordAtSQL is the predicate that a relationship row r (an alias of
// recordRows) names the record whose own rows are kept at instance (an SQL
// expression): recordInstanceSQL(r) = instance, said by key and by value so an
// index on (upstream, key, value) finds the row. A part of a record names no
// relationship.
func recordAtSQL(r, instance string) string {
	return r + `.key_id = ` + recordKeySQL(instance) + ` and ` + r + `.value = substr(` + instance + `, 38)`
}

// recordSourcesSQL is the observers a service has a property of a record from,
// as one column, source (service, typeID and record, the record's instance,
// SQL expressions). It walks the service's sources of the key one index probe
// at a time and keeps those with a row under the record, so it reads none of
// the record's history. The walk names no record: a service has a source an
// endpoint.
func recordSourcesSQL(service, typeID, record string) string {
	of := `x.component_id = ` + service + ` and x.property_type_id = ` + typeID + ` and x.provenance = 'observed'`
	return `(with recursive src(source) as (
			(select x.source from property x where ` + of + ` order by x.source limit 1)
			union all
			select nx.source from src cross join lateral (select x.source from property x
				where ` + of + ` and x.source > src.source order by x.source limit 1) nx)
		select src.source from src where exists (select 1 from property x where ` + of + ` and x.source = src.source
			and x.instance = ` + record + ` and x.upstream_component_id is null))`
}

// recordValuesSQL is the values a record's instance (an SQL expression) may
// name: the text after the key, whole, and up to its first slash (a part of
// the record).
func recordValuesSQL(instance string) string {
	v := `substr(` + instance + `, 38)`
	return `(` + v + `, split_part(` + v + `, '/', 1))`
}

// recordLinksSQL is the relationships that name the component owner (an SQL
// expression) as what a service's record describes (recordLinksWhereSQL).
func recordLinksSQL(owner string, history bool) string {
	return recordLinksWhereSQL("r.downstream_component_id = "+owner, history)
}

// recordLinksWhereSQL is the relationships of services' records to
// components that hold where (an SQL predicate over r, a row of recordRows),
// as (service, service_name, component, record, valid_from, valid_to,
// linked_at): live ones only, from the start of time, for a current read;
// every one, from its start to its end, for a history read. linked_at is when
// the relationship began, either way.
func recordLinksWhereSQL(where string, history bool) string {
	from, to, live := "'-infinity'::timestamptz", "'infinity'::timestamptz", " and r.ended_at is null"
	if history {
		from, to, live = "r.created_at", "coalesce(r.ended_at, 'infinity'::timestamptz)", ""
	}
	return `(select r.upstream_component_id as service, ` + serviceNameSQL("r") + ` as service_name,
			r.downstream_component_id as component, ` + recordInstanceSQL("r") + ` as record, ` + from + ` as valid_from, ` + to + ` as valid_to,
			r.created_at as linked_at
		from ` + recordRows + ` r
		where r.downstream_component_id is not null and ` + where + live + `)`
}

// ownRecordInstanceSQL is whether a row the component owner (an SQL
// expression) holds at instance (an SQL expression) is one it keeps under one
// of its records (#3820): the instance is a record's (RecordInstance), or a
// part of one (<key>:<value>/<part>), of any relationship the owner is the upstream of, live or
// ended, or of a record it has kept a row under (kept_record, which outlasts
// the unmatched list and the match). A service's own reads (its identity, its
// own values and history, its events and lines, its instance list) leave such
// rows out: they are about the things its records describe, and show in its
// reported-on-others lists and its unmatched records instead, each held to
// the reader's scope. The empty instance is never a record. A part is matched
// by the value's text before its first slash. Each test is a probe of the
// owner's relationship and kept-record indexes by key and value.
func ownRecordInstanceSQL(owner, instance string) string {
	key, values := recordKeySQL(instance), recordValuesSQL(instance)
	return `(` + instance + ` <> '' and (exists (select 1 from ` + recordRows + ` r
			where r.upstream_component_id = ` + owner + ` and r.key_id = ` + key + ` and r.value in ` + values + `)
		or exists (select 1 from kept_record k where k.service_id = ` + owner + ` and k.key_id = ` + key + ` and k.value in ` + values + `)))`
}

// notKeptOwnSQL is the predicate, after an and, that a component's own row
// (owner its component_id, instance and upstream its columns, SQL
// expressions) is no row it keeps under one of its records
// (ownRecordInstanceSQL). Every reader of a component's own rows takes it, so
// a service's own reads (its values, history, events and lines) never carry
// what it keeps about the things its records describe: those are read on the
// component through the relationship, held to the reader's scope of that
// component, or on the service's own reported lists, held the same way. A
// relayed row (upstream set) or a row with no instance passes with no probe.
func notKeptOwnSQL(owner, instance, upstream string) string {
	return ` and not (` + upstream + ` is null and ` + ownRecordInstanceSQL(owner, instance) + `)`
}

// serviceNameSQL is the name of the service a relationship row r (an alias
// of recordRows) starts at, looked up rather than joined: joined, the planner
// may reach the service's rows by the service alone and test each against
// the record after, a walk over every record a large service keeps, where
// (service, type, record) is one index probe.
func serviceNameSQL(r string) string {
	return `(select sc.name from component sc where sc.id = ` + r + `.upstream_component_id)`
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
// valid_to. types narrows both to the metric types a read wants (typeSQL).
func ownerMetricSeriesSQL(kind, owner, types string, history bool) string {
	return `(select s.id, s.owner_kind, s.owner_id, s.metric_type_id, s.instance, s.provenance, s.source, s.upstream_component_id,
			'-infinity'::timestamptz as valid_from, 'infinity'::timestamptz as valid_to
		from metric_series s where s.owner_id = ` + owner + ` and s.owner_kind = ` + kind + typeSQL("s.metric_type_id", types) + `
			and (` + kind + ` <> 'component' or not (s.upstream_component_id is null and ` + ownRecordInstanceSQL("s.owner_id", "s.instance") + `))
		union all
		select s.id, 'component'::text, ` + owner + `, s.metric_type_id, ''::text, s.provenance, ` + linkedSourceSQL("l", "s") + `, l.service,
			l.valid_from, l.valid_to
		from ` + recordLinksSQL(owner, history) + ` l
		join metric_series s on s.owner_id = l.service and s.owner_kind = 'component' and s.instance = l.record
			and s.upstream_component_id is null` + typeSQL("s.metric_type_id", types) + `
		where ` + kind + ` = 'component')`
}

// linkedNewestSQL is the newest sample of each marked series ($1 components,
// $2 keys, $3 instances, $4 sources, as newestOf passes them) that a service
// keeps under a record a live relationship links to the component: a mark
// with no instance whose source is <service>/<endpoint> (#3820). Its columns
// are newestOf's, the service as the series' managing component, and when
// the relationship began. Each series is one index probe for its newest row.
func linkedNewestSQL(lane rules.Lane, days string) string {
	links := recordLinksWhereSQL("r.downstream_component_id = any($1::uuid[])", false)
	endpoint := `substr(k.src, char_length(l.service_name) + 2)`
	from := `from unnest($1::uuid[], $2::text[], $3::text[], $4::text[]) as k(c, key, inst, src)
			join ` + links + ` l on l.component = k.c and k.inst = '' and left(k.src, char_length(l.service_name) + 1) = l.service_name || '/'`
	if lane == rules.LaneMetric {
		return `select l.component::text, t.name, ''::text, k.src, n.ts, n.value::text, l.service::text, l.linked_at
			` + from + `
			join metric_type_in_effect() t on t.name = k.key
			join metric_series s on s.owner_id = l.service and s.owner_kind = 'component' and s.metric_type_id = t.id and s.instance = l.record
				and s.source = ` + endpoint + ` and s.upstream_component_id is null and s.provenance in ('observed', 'calculated')
			cross join lateral (` + metricNewestSQL("s.id", days) + `) n`
	}
	return `select l.component::text, t.name, ''::text, k.src, n.ts, n.value #>> '{}', l.service::text, l.linked_at
			` + from + `
			join property_type_in_effect() t on t.name = k.key
			cross join lateral (select s.ts, s.value from property s
				where s.component_id = l.service and s.property_type_id = t.id and s.instance = l.record and s.source = ` + endpoint + `
					and s.upstream_component_id is null and s.provenance in ('observed', 'calculated')
				order by s.ts desc, s.id desc limit 1) n`
}

// linkShaped is whether the series m names could be one a record's link
// brings to its component (#3820): the component's own value (the empty
// instance) under an observer that names a service (<service>/<endpoint>),
// the shape newestOf reads links for. Pure.
func linkShaped(m seriesMark) bool {
	return m.instance == "" && strings.Contains(m.source, "/")
}

// linksGone is the marks among marks whose newest sample (newest) came
// through a record's relationship that no longer stands (#3820). An
// evaluation reads its samples before it takes any lock, so a link can end
// between that read and the judging: the end settled the series without the
// record, and judging the value read would raise from a record no longer
// linked, an alarm nothing could clear. Read after the series' locks, in a
// statement of its own, so an end that held them has committed and is seen.
// A mark whose sample was the component's own is never gone. The same
// relationship must still stand (its linked_at): a link made again is its
// own, and marks the series due itself. unread names the marks whose sample
// a wake carried and the database no longer has a newest for, on a series a
// link would bring (linkShaped): the relationship it came through is not
// known, so any live link of the service to the component keeps it.
func linksGone(ctx context.Context, tx pgx.Tx, marks []seriesMark, newest map[seriesMark]newestSample, unread map[seriesMark]bool) (map[seriesMark]bool, error) {
	var comps, srcs []string
	var ats []*time.Time
	for _, m := range marks {
		if n, ok := newest[m]; ok && !n.linkedAt.IsZero() {
			at := n.linkedAt
			comps, srcs, ats = append(comps, m.component), append(srcs, m.source), append(ats, &at)
		} else if unread[m] {
			comps, srcs, ats = append(comps, m.component), append(srcs, m.source), append(ats, nil)
		}
	}
	if len(comps) == 0 {
		return nil, nil
	}
	links := recordLinksWhereSQL("r.downstream_component_id = any($1::uuid[])", false)
	rows, err := tx.Query(ctx, `select k.c::text, k.s, k.at from unnest($1::uuid[], $2::text[], $3::timestamptz[]) as k(c, s, at)
		where not exists (select 1 from `+links+` l where l.component = k.c and (k.at is null or l.linked_at = k.at)
			and left(k.s, char_length(l.service_name) + 1) = l.service_name || '/')`, comps, srcs, ats)
	if err != nil {
		return nil, fmt.Errorf("storage: the links the newest samples came through: %w", err)
	}
	type link struct {
		component, source string
		at                *time.Time
	}
	ended, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (link, error) {
		var l link
		return l, r.Scan(&l.component, &l.source, &l.at)
	})
	if err != nil {
		return nil, fmt.Errorf("storage: the links the newest samples came through: %w", err)
	}
	gone := map[seriesMark]bool{}
	for _, l := range ended {
		for _, m := range marks {
			if m.component != l.component || m.source != l.source {
				continue
			}
			if l.at == nil && unread[m] || l.at != nil && newest[m].linkedAt.Equal(*l.at) {
				gone[m] = true
			}
		}
	}
	return gone, nil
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
	return `(select ` + eventCols + ` from event where component_id ` + match + notKeptOwnSQL("component_id", "instance", "upstream_component_id") + `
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
	return `(select ` + logLineCols + ` from log_line where component_id ` + match + notKeptOwnSQL("component_id", "instance", "upstream_component_id") + `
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
// SQL expression), shaped as property (propertiesOfSQL).
func componentPropertiesSQL(owner string, history bool) string {
	return propertiesOfSQL("= "+owner, "", history)
}

// typeSQL is the predicate that col (a row's type id) is one types names
// (the right side of a comparison, as "= $2::uuid"), or nothing for every
// type. A read that names its types here lets each row a service keeps under
// a record be found by one index probe on (service, type, record), not by
// a walk over every record the service keeps.
func typeSQL(col, types string) string {
	if types == "" {
		return ""
	}
	return " and " + col + " " + types
}

// propertiesOfSQL is the property rows the components that match read (match
// as componentEventsSQL takes it), shaped as property: their own, and every
// row a service keeps under a record that names one of them: for a history
// read, every relationship's rows inside its time; for a current read, the
// live relationships' rows, whatever their time. types narrows both to the
// property types a read wants (typeSQL).
func propertiesOfSQL(match, types string, history bool) string {
	return `(select ` + propertyRowCols + ` from property where component_id ` + match + typeSQL("property_type_id", types) +
		notKeptOwnSQL("component_id", "instance", "upstream_component_id") + `
		union all
		select v.id, v.ts, v.owner_kind, ''::text, v.provenance, ` + linkedSourceSQL("l", "v") + `, v.source_rule, v.source_rule_version,
			v.event_id, l.component, v.system_id, v.location_id, v.outpost_id, v.property_type_id, v.value, v.command_id,
			v.source_rule_id, l.service, v.cause, v.root_alarm_id
		from ` + recordLinksWhereSQL("r.downstream_component_id "+match, history) + ` l
		join property v on v.component_id = l.service and v.instance = l.record and v.upstream_component_id is null
			and v.ts >= l.valid_from and v.ts < l.valid_to` + typeSQL("v.property_type_id", types) + `)`
}

// newestPropertiesOfSQL is propertiesOfSQL's current read for a reader that
// wants one property type's newest row (types names one type): the
// components' own rows, and of the rows a service keeps under a record a live
// relationship links to one of them, only each relationship's newest row
// that holds filter (an SQL predicate over the row v, and the relationship l,
// a row of recordLinksWhereSQL), newest by order (over v). Each is one probe
// of (service, type, record) for its newest row, so the read never grows with
// the record's history (#3820), where an ordered read of propertiesOfSQL
// sorts every row the record ever kept. The reader's own filter and order
// must be filter's and order's, so the newest row it keeps is among these.
func newestPropertiesOfSQL(match, types, filter, order string) string {
	return `(select ` + propertyRowCols + ` from property where component_id ` + match + typeSQL("property_type_id", types) +
		notKeptOwnSQL("component_id", "instance", "upstream_component_id") + `
		union all
		select v.id, v.ts, v.owner_kind, ''::text, v.provenance, ` + linkedSourceSQL("l", "v") + `, v.source_rule, v.source_rule_version,
			v.event_id, l.component, v.system_id, v.location_id, v.outpost_id, v.property_type_id, v.value, v.command_id,
			v.source_rule_id, l.service, v.cause, v.root_alarm_id
		from ` + recordLinksWhereSQL("r.downstream_component_id "+match, false) + ` l
		cross join lateral (select v.* from property v where v.component_id = l.service and v.instance = l.record
			and v.upstream_component_id is null` + typeSQL("v.property_type_id", types) + ` and ` + filter + `
			order by ` + order + ` limit 1) v)`
}

// metricSeriesOfSQL is ownerMetricSeriesSQL for the components that match
// (match as componentEventsSQL takes it): their own series, for all time,
// and each series a service keeps under a record that names one of them,
// inside that relationship's time.
func metricSeriesOfSQL(match, types string, history bool) string {
	return `(select s.id, s.owner_kind, s.owner_id, s.metric_type_id, s.instance, s.provenance, s.source, s.upstream_component_id,
			'-infinity'::timestamptz as valid_from, 'infinity'::timestamptz as valid_to
		from metric_series s where s.owner_kind = 'component' and s.owner_id ` + match + typeSQL("s.metric_type_id", types) +
		notKeptOwnSQL("s.owner_id", "s.instance", "s.upstream_component_id") + `
		union all
		select s.id, 'component'::text, l.component, s.metric_type_id, ''::text, s.provenance, ` + linkedSourceSQL("l", "s") + `, l.service,
			l.valid_from, l.valid_to
		from ` + recordLinksWhereSQL("r.downstream_component_id "+match, history) + ` l
		join metric_series s on s.owner_id = l.service and s.owner_kind = 'component' and s.instance = l.record
			and s.upstream_component_id is null` + typeSQL("s.metric_type_id", types) + `)`
}

// keptRowSQL is whether a row on owner at instance (SQL expressions) is one
// a service keeps under a record (#3820): its instance is a record's value,
// or starts with one and a slash (a part of the record), and the owner is a
// service that has heard that record (service_record), has kept a row under
// it (kept_record, as ownRecordInstanceSQL reads it), or a relationship names
// it. Each probe is one index lookup.
func keptRowSQL(owner, instance string) string {
	key, values := recordKeySQL(instance), recordValuesSQL(instance)
	return `(exists (select 1 from service_record sr where sr.service_id = ` + owner + `
			and sr.key_id = ` + key + ` and sr.value in ` + values + `)
		or exists (select 1 from kept_record k where k.service_id = ` + owner + `
			and k.key_id = ` + key + ` and k.value in ` + values + `)
		or exists (select 1 from ` + recordRows + ` r where r.upstream_component_id = ` + owner + `
			and r.key_id = ` + key + ` and r.value in ` + values + `))`
}

// linkedHeldSQL is the predicate that a service keeps, under a record a live
// relationship links to component (an SQL expression), a stored value of a
// metric type metricMatch names or a property type propertyMatch names (each
// a comparison's right side) (#3820): the component holds that input
// through the relationship, as a calc rule reads it.
func linkedHeldSQL(component, metricMatch, propertyMatch string) string {
	return `exists (select 1 from ` + recordRows + ` hr where hr.ended_at is null and hr.downstream_component_id = ` + component + ` and (
			exists (select 1 from metric_series hs where hs.owner_id = hr.upstream_component_id and hs.owner_kind = 'component'
				and hs.instance = ` + recordInstanceSQL("hr") + ` and hs.upstream_component_id is null and hs.metric_type_id = ` + metricMatch + `)
			or exists (select 1 from property hx where hx.component_id = hr.upstream_component_id and hx.instance = ` + recordInstanceSQL("hr") + `
				and hx.upstream_component_id is null and hx.property_type_id = ` + propertyMatch + `)))`
}

// linkMemo remembers, for one batch, which components a relationship links a
// service's record to (anyLinked), so the batch asks the database once per
// component, not once per read.
type linkMemo struct {
	mu    sync.Mutex
	known map[linkAsk]bool
}

// linkAsk is one question a linkMemo answers: whether the component has a
// live link (history false) or any link, live or ended (history true).
type linkAsk struct {
	component string
	history   bool
}

type linkMemoKey struct{}

// withLinkMemo gives ctx a linkMemo for the batch it carries, unless it has
// one already.
func withLinkMemo(ctx context.Context) context.Context {
	if _, ok := ctx.Value(linkMemoKey{}).(*linkMemo); ok {
		return ctx
	}
	return context.WithValue(ctx, linkMemoKey{}, &linkMemo{known: map[linkAsk]bool{}})
}

// unknownLinks is the ids known has no answer for, and whether any id it
// does know is linked. Pure.
func unknownLinks(known map[linkAsk]bool, ids []string, history bool) (unknown []string, linked bool) {
	for _, id := range ids {
		v, ok := known[linkAsk{id, history}]
		switch {
		case !ok:
			unknown = append(unknown, id)
		case v:
			linked = true
		}
	}
	return unknown, linked
}

// memberLinksSQL is two columns for a component row c (an alias): whether
// a relationship links a service's record to it now, and whether one ever
// did (#3820). A read of members takes them along (noteMemberLinks), so the
// members' reads ask nothing more. Each is one index probe.
func memberLinksSQL(c string) string {
	ever := `exists (select 1 from ` + recordRows + ` lr where lr.downstream_component_id = ` + c + `.id and lr.value is not null`
	return ever + ` and lr.ended_at is null), ` + ever + `)`
}

// noteMemberLinks puts what each member's read said about its links in the
// memo ctx carries, if any.
func noteMemberLinks(ctx context.Context, members []calcMember) {
	memo, _ := ctx.Value(linkMemoKey{}).(*linkMemo)
	if memo == nil {
		return
	}
	memo.mu.Lock()
	defer memo.mu.Unlock()
	for _, m := range members {
		memo.known[linkAsk{m.id, false}] = m.linked
		memo.known[linkAsk{m.id, true}] = m.everLinked
	}
}

// anyLinked is whether a relationship links a service's record to any of the
// components ids (#3820): a live one for a current read, any one, live or
// ended, for a history read. A read that is false has no rows to take through
// a relationship, so it reads its own rows alone and plans no linked arm. A
// batch that carries a linkMemo asks once per component; without one each
// call asks. Each answer is one index probe per relationship table.
func anyLinked(ctx context.Context, q txQuerier, ids []string, history bool) (bool, error) {
	memo, _ := ctx.Value(linkMemoKey{}).(*linkMemo)
	ask := ids
	if memo != nil {
		memo.mu.Lock()
		unknown, linked := unknownLinks(memo.known, ids, history)
		memo.mu.Unlock()
		if linked {
			return true, nil
		}
		ask = unknown
	}
	if len(ask) == 0 {
		return false, nil
	}
	// One probe answers both questions for each id, so a later read that
	// asks the other one finds its answer in the memo.
	rows, err := q.Query(ctx, `select r.downstream_component_id::text, bool_or(r.ended_at is null) from `+recordRows+` r
		where r.downstream_component_id = any($1::uuid[]) and r.value is not null
		group by r.downstream_component_id`, ask)
	if err != nil {
		return false, fmt.Errorf("storage: which components a record links: %w", err)
	}
	found := map[string]bool{}
	var id string
	var live bool
	if _, err := pgx.ForEachRow(rows, []any{&id, &live}, func() error {
		found[id] = live
		return nil
	}); err != nil {
		return false, fmt.Errorf("storage: which components a record links: %w", err)
	}
	answers := linkAnswers(ask, found)
	if memo != nil {
		memo.mu.Lock()
		maps.Copy(memo.known, answers)
		memo.mu.Unlock()
	}
	for _, id := range ask {
		if answers[linkAsk{id, history}] {
			return true, nil
		}
	}
	return false, nil
}

// linkAnswers is what one probe tells about each asked id: found holds the
// ids some relationship ever linked a record to, each true when one still
// does. An id it does not hold has no link, live or ended. Pure.
func linkAnswers(asked []string, found map[string]bool) map[linkAsk]bool {
	out := make(map[linkAsk]bool, 2*len(asked))
	for _, id := range asked {
		live, ever := found[id]
		out[linkAsk{id, false}] = live
		out[linkAsk{id, true}] = ever
	}
	return out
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

// pageLinksSQL is serviceLinksSQL narrowed to the relationships that name
// one of the components comps (an SQL uuid[] expression): the owners a page
// of what the service reported may show, so a page narrowed to one thing, or
// read by someone who may view few, walks only those relationships' rows.
func pageLinksSQL(service, comps string) string {
	return recordLinksWhereSQL("r.upstream_component_id = "+service+" and r.downstream_component_id = any("+comps+")", true)
}

// reportedEventsSQL is the events a service reported on others (service an
// SQL expression), shaped as event: the rows on another owner naming it as
// their upstream_component_id, and, when comps is set (an SQL uuid[]
// expression, the components the page may show), each event it keeps under a
// record, on the component of comps the record's relationship named when the
// event happened. A read with comps empty (no component on the page, or none a
// relationship ever named, anyLinked) plans no relationship at all. A read of
// a page passes where (a predicate over an event e, such as its range) and
// limit (the page's rows, an SQL expression): each relationship then gives at
// most its limit newest events that hold where, one index walk on (service,
// record, time) that stops there, so a page costs the page times the
// relationships it may show, never every event the records hold in the range.
// A kept event is on the service, a component, so its system, location and
// outpost are null, said as constants so a read of one system plans no
// relationship.
func reportedEventsSQL(service, comps, where, limit string) string {
	own := `(select ` + eventCols + ` from event where upstream_component_id = ` + service
	if comps == "" {
		return own + `)`
	}
	return own + `
		union all
		select e.id, e.ts, e.owner_kind, ''::text, e.message, e.attributes, e.provenance, ` + linkedSourceSQL("l", "e") + `,
			e.source_rule, e.source_rule_version, l.component, null::uuid, null::uuid, null::uuid, e.event_type_id,
			e.origin, e.source_event_id, e.correlation_id, e.source_log_line_id, e.derived_by_rule_id, e.alarm_id, l.service
		from ` + pageLinksSQL(service, comps) + ` l
		cross join lateral (select * from event e where e.component_id = l.service and e.instance = l.record and e.upstream_component_id is null
			and e.ts >= l.valid_from and e.ts < l.valid_to and ` + where + `
			order by e.ts desc, e.id desc limit ` + limit + `) e)`
}

// reportedLogLinesSQL is reportedEventsSQL on the log lane, shaped as
// log_line, by when a line arrived. where is a predicate over a line named
// log_line (its range and filter), and limit bounds each relationship's
// newest lines that hold it.
func reportedLogLinesSQL(service, comps, where, limit string) string {
	own := `(select ` + logLineCols + ` from log_line where upstream_component_id = ` + service
	if comps == "" {
		return own + `)`
	}
	return own + `
		union all
		select g.id, g.ts, ''::text, l.component, g.source, g.severity, g.facility, g.message, g.attributes, g.labels,
			g.correlation_id, g.received_at, l.service
		from ` + pageLinksSQL(service, comps) + ` l
		cross join lateral (select * from log_line log_line where log_line.component_id = l.service and log_line.instance = l.record
			and log_line.upstream_component_id is null
			and coalesce(log_line.received_at, log_line.ts) >= l.valid_from and coalesce(log_line.received_at, log_line.ts) < l.valid_to
			and ` + where + `
			order by coalesce(log_line.received_at, log_line.ts) desc, log_line.id desc limit ` + limit + `) g)`
}

// recordRoute is where a row a service keeps under a record is evaluated
// (#3820): on the component a live relationship links the record to, as a
// value that came through the service (named serviceName).
type recordRoute struct {
	component, serviceName string
	// shared is whether the component's value from one of the service's
	// endpoints can also come from a series other than this record's: another
	// of the service's records linked to it, or a series an older release
	// stored on the component. A reader of the component's newest value then
	// looks at all of them (movedSQL).
	shared bool
	// changedAt is when a relationship of the service to the component last
	// began or ended, or the service was last edited: a landing before it says
	// nothing about what the component's rules have evaluated since
	// (dueMarkOnChangeSQL).
	changedAt time.Time
}

// keptRoutes reads, in one statement, which of the relationships ids are
// live and link a record to a component, and where: what a write's kept rows
// are evaluated as (keptAs). A relationship that has ended since the batch was
// resolved, or that links its record to a system, is not in the map.
//
// The relationships are read by id alone, and which are live is asked of the
// rows found (offset 0 keeps the two apart): on a table with no statistics
// yet, Postgres takes the live rows for few and reads every one of them. A
// component's other relationships are read the same way (componentRelationshipsSQL).
func keptRoutes(ctx context.Context, q txQuerier, ids []string) (map[string]recordRoute, error) {
	rows, err := q.Query(ctx, `with r as materialized (
			select r.id, r.upstream_component_id as service, r.downstream_component_id as component
			from (select * from `+recordRows+` x where x.id = any($1::uuid[]) offset 0) r
			where r.ended_at is null and r.downstream_component_id is not null)
		select r.id::text, r.component::text, sc.name,
			o.others or exists (select 1 from metric_series ms where ms.owner_id = r.component and ms.owner_kind = 'component' and ms.upstream_component_id is not null),
			greatest(o.changed, sc.updated_at)
		from r join (select c.id, c.name, c.updated_at from component c where c.id = any(array(select distinct service from r))) sc on sc.id = r.service
		cross join lateral (select coalesce(bool_or(k.ended_at is null and k.id <> r.id), false) as others, max(greatest(k.created_at, k.ended_at)) as changed
			from `+componentRelationshipsSQL("r.component", "r.service")+` k) o`, ids)
	if err != nil {
		return nil, fmt.Errorf("storage: where the kept records lead: %w", err)
	}
	defer rows.Close()
	out := map[string]recordRoute{}
	for rows.Next() {
		var id string
		var r recordRoute
		if err := rows.Scan(&id, &r.component, &r.serviceName, &r.shared, &r.changedAt); err != nil {
			return nil, fmt.Errorf("storage: where the kept records lead: %w", err)
		}
		out[id] = r
	}
	return out, rows.Err()
}

// componentRelationshipsSQL is every relationship, live or ended, of the
// service to the component (SQL expressions). They are read by the component
// alone, and which are the service's is asked of the few rows found: offset 0
// keeps the two apart, so no statistics can lead Postgres to start from all
// the live relationships, or all the service's.
func componentRelationshipsSQL(component, service string) string {
	return `(select x.* from (select * from ` + recordRows + ` x where x.downstream_component_id = ` + component + ` offset 0) x
		where x.upstream_component_id = ` + service + `)`
}

// componentLinksSQL is those of componentRelationshipsSQL that are live, as
// (service, service_name, component, record).
func componentLinksSQL(component, service string) string {
	return `(select k.upstream_component_id as service, ` + serviceNameSQL("k") + ` as service_name, k.downstream_component_id as component, ` + recordInstanceSQL("k") + ` as record
		from ` + componentRelationshipsSQL(component, service) + ` k where k.ended_at is null)`
}

type keptRoutesKey struct{}

// withKeptRoutes reads, once for a write, where the relationships its kept
// rows name lead (keptRoutes), and carries the answer in ctx to every lane of
// the write. A write with no kept row reads nothing; one that already carries
// the answer (a batch's lanes) reads it again for no lane.
func withKeptRoutes(ctx context.Context, q txQuerier, ids []string) (context.Context, error) {
	if len(ids) == 0 {
		return ctx, nil
	}
	if _, ok := ctx.Value(keptRoutesKey{}).(map[string]recordRoute); ok {
		return ctx, nil
	}
	slices.Sort(ids)
	routes, err := keptRoutes(ctx, q, slices.Compact(ids))
	if err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, keptRoutesKey{}, routes), nil
}

// keptPairs is records services keep rows under: each service with the
// record's key (its id) and value of the same index.
type keptPairs struct {
	services, keys, values []string
}

// ParseRecordInstance reads a record's key id and value back from the
// instance a service keeps its rows under (RecordInstance), the value up to
// its first slash (a part of the record names the record). ok is false for an
// instance that is no record's. Pure.
func ParseRecordInstance(instance string) (keyID, value string, ok bool) {
	keyID, rest, found := strings.Cut(instance, ":")
	if !found || !isUUID(keyID) || rest == "" {
		return "", "", false
	}
	value, _, _ = strings.Cut(rest, "/")
	return keyID, value, value != ""
}

// keptRecordsOf is, for each row of evs a service keeps under a record (of
// gives its KeptRecord and instance), the service (its arc in arcs, aligned
// with evs) and the record's key and value, once each: what noteKeptRecords
// writes. A row whose instance is no record's is passed over. Pure.
func keptRecordsOf[T any](evs []T, arcs []string, of func(T) (*KeptRecord, string)) keptPairs {
	var out keptPairs
	seen := map[[3]string]bool{}
	for i, ev := range evs {
		rec, instance := of(ev)
		if rec == nil || i >= len(arcs) {
			continue
		}
		key, value, ok := ParseRecordInstance(instance)
		if !ok {
			continue
		}
		k := [3]string{arcs[i], key, value}
		if seen[k] {
			continue
		}
		seen[k] = true
		out.services, out.keys, out.values = append(out.services, arcs[i]), append(out.keys, key), append(out.values, value)
	}
	return out
}

// noteKeptRecords writes, in tx, that each service of kept keeps rows under
// its record (#3820), so its own reads leave those
// rows out for as long as they last (ownRecordInstanceSQL), after the
// unmatched list and the match have let the record go. One statement for the
// batch, in key order; a record already noted is passed over. A landing notes
// every lane's records at once (noteLandedRecords), and then no lane does.
func noteKeptRecords(ctx context.Context, tx pgx.Tx, kept keptPairs) error {
	if len(kept.services) == 0 {
		return nil
	}
	if b, ok := tx.(*batchTx); ok && b.notedRecords {
		return nil
	}
	if _, err := tx.Exec(ctx, `insert into kept_record (service_id, key_id, value)
		select distinct k.service, k.key, k.value from unnest($1::uuid[], $2::uuid[], $3::text[]) as k(service, key, value)
		where not exists (select 1 from kept_record h where h.service_id = k.service and h.key_id = k.key and h.value = k.value)
		order by 1, 2, 3
		on conflict do nothing`, kept.services, kept.keys, kept.values); err != nil {
		return fmt.Errorf("storage: note the kept records: %w", err)
	}
	return nil
}

// keptIDs is the relationships the kept rows among rows name, "" for none.
func keptIDs(recs ...*KeptRecord) []string {
	var out []string
	for _, r := range recs {
		if r != nil && r.Relationship != "" {
			out = append(out, r.Relationship)
		}
	}
	return out
}

// evalSeries is a series as a rule evaluates it: its owner, instance and
// observer, and the component the value came through ("" for the owner's
// own).
type evalSeries struct {
	kind, owner, instance, source, by string
}

// keptAs is where a rule evaluates a row (#3820): as itself (s) when it is no
// kept row; as the component's own value, come through the service, when
// rec's relationship links its record to a component now (routes); and
// nowhere (false) when it links it to none. A row about a part of the record
// (an instance of its own beside the record's) names no relationship. Pure.
func keptAs(rec *KeptRecord, routes map[string]recordRoute, s evalSeries) (evalSeries, bool) {
	if rec == nil {
		return s, true
	}
	r, ok := routes[rec.Relationship]
	if !ok || rec.Relationship == "" {
		return evalSeries{}, false
	}
	return evalSeries{kind: "component", owner: r.component, instance: "", source: r.serviceName + "/" + s.source, by: s.owner}, true
}

// keptAsIn is keptAs with the routes ctx carries (withKeptRoutes).
func keptAsIn(ctx context.Context, rec *KeptRecord, s evalSeries) (evalSeries, bool) {
	routes, _ := ctx.Value(keptRoutesKey{}).(map[string]recordRoute)
	return keptAs(rec, routes, s)
}

// storedAt is where a row of the owner at instance from source is stored, with
// what its record's route (by the routes ctx carries) says of it when rec is
// one's. A mark of the series a rule evaluates it as (keptAs) reads the value
// before it from there.
func storedAt(ctx context.Context, rec *KeptRecord, owner, instance, source string) storedSeries {
	at := storedSeries{owner: owner, instance: instance, source: source}
	if rec != nil {
		routes, _ := ctx.Value(keptRoutesKey{}).(map[string]recordRoute)
		r := routes[rec.Relationship]
		at.shared, at.changedAt = r.shared, r.changedAt
	}
	return at
}

// markLinkedRecordsDue marks due, in tx, every series a service keeps under
// a record that the relationships ids now link to a component, on a key an
// enabled component event rule reads (#3820): the component's rules then
// evaluate the record's current value, as they would a value that had just
// landed. A property is a state, so a value reported before the link may
// already be past its rule's sustain. The mark is the series as the
// component's rules evaluate it (keptAs): the component's own value, its
// observer <service>/<endpoint>. It is dated by the link and is old enough
// for the next tick's backstop to read. It starts from the few keys rules
// read and looks up each record's series by key, so it reads one record's
// rows, not every record the service keeps. The lookups are lateral and
// fenced (offset 0) so the planner cannot fold them into one scan of every
// series the service keeps. A property's sources are walked
// (recordSourcesSQL), never read off the record's history.
func markLinkedRecordsDue(ctx context.Context, tx pgx.Tx, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `insert into component_event_due (component_id, lane, key, instance, source, ts, marked_at, eval_key)
		select x.c, x.lane, x.key, '', x.source, now(), now() - interval '1 second',
			`+evalKeySQL("'component'", "x.c", "null::uuid", "null::uuid")+`
		from (
			select distinct r.downstream_component_id as c, 'metric'::text as lane, mt.name as key, `+serviceNameSQL("r")+` || '/' || ms.source as source
			from `+recordRows+` r
			cross join (select distinct ru.sample_key from component_event_rule ru where ru.enabled and ru.sample_lane = 'metric') k
			join metric_type_in_effect() mt on mt.name = k.sample_key
			cross join lateral (
				select ms.source from metric_series ms
				where ms.owner_id = r.upstream_component_id and ms.metric_type_id = mt.id and ms.instance = `+recordInstanceSQL("r")+`
					and ms.owner_kind = 'component' and ms.upstream_component_id is null and ms.provenance = 'observed'
				offset 0) ms
			where r.id = any($1::uuid[]) and r.downstream_component_id is not null
			union
			select distinct r.downstream_component_id, 'property', pt.name, `+serviceNameSQL("r")+` || '/' || pr.source
			from `+recordRows+` r
			cross join (select distinct ru.sample_key from component_event_rule ru where ru.enabled and ru.sample_lane = 'property') k
			join property_type_in_effect() pt on pt.name = k.sample_key
			cross join lateral `+recordSourcesSQL("r.upstream_component_id", "pt.id", recordInstanceSQL("r"))+` pr
			where r.id = any($1::uuid[]) and r.downstream_component_id is not null
		) x
		order by x.c, x.lane, x.key, x.source
		on conflict (component_id, lane, key, instance, source) do update
			set ts = greatest(component_event_due.ts, excluded.ts), marked_at = least(component_event_due.marked_at, excluded.marked_at),
				eval_key = excluded.eval_key`, ids); err != nil {
		return fmt.Errorf("storage: mark the linked records due: %w", err)
	}
	return nil
}

// wakeLinkedComponents asks, in tx, every component the relationships ids
// link a record to, and every system it is a member of, to evaluate again
// (#3820): a record's values began to describe the component, so its event
// rules read its current value (markLinkedRecordsDue), its calc rules compute
// again and its systems' rules read it again. The marks go in the order of
// Locking: calc marks, then due marks, then the systems'.
func wakeLinkedComponents(ctx context.Context, tx pgx.Tx, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `select distinct r.downstream_component_id::text from `+recordRows+` r
		where r.id = any($1::uuid[]) and r.downstream_component_id is not null order by 1`, ids)
	if err != nil {
		return fmt.Errorf("storage: the components the records link: %w", err)
	}
	comps, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	if err := markLinkedCalcs(ctx, tx, comps); err != nil {
		return err
	}
	if err := markLinkedRecordsDue(ctx, tx, ids); err != nil {
		return err
	}
	return wakeLinkedSystems(ctx, tx, comps)
}

// markLinkedCalcs marks, in tx, the calc rules of the components comps (in
// id order), so each computes with the values a record's link brings or
// without those it takes away (#3820). Every enabled calc rule bound to a
// component is marked; its serve settles whether it computes there, as it does
// for a landing's mark.
func markLinkedCalcs(ctx context.Context, tx pgx.Tx, comps []string) error {
	if len(comps) == 0 {
		return nil
	}
	_, keyVal := componentCalc.markKey("o.id")
	if _, err := tx.Exec(ctx, `insert into component_calc_rule_pending (rule_id, component_id, eval_key)
		select r.id, o.id`+keyVal+` from component_calc_rule r, component o
		where r.enabled and o.id = any($1::uuid[]) and `+componentCalc.boundSQL("r.id", "o")+`
		order by r.id, o.id
		on conflict on constraint component_calc_rule_pending_key do update set marked_at = component_calc_rule_pending.marked_at where false`, comps); err != nil {
		return fmt.Errorf("storage: mark the linked components' calc rules: %w", err)
	}
	return nil
}

// wakeLinkedSystems marks, in tx, the standard rules of the systems the
// components comps are members of due (#3820). The marks carry the write's
// time, as any write that changes what a system's rules read does
// (markSystemsChanged).
func wakeLinkedSystems(ctx context.Context, tx pgx.Tx, comps []string) error {
	if len(comps) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `select distinct downstream_system_id::text from membership_relationship where upstream_component_id = any($1::uuid[]) order by 1`, comps)
	if err != nil {
		return fmt.Errorf("storage: the linked components' systems: %w", err)
	}
	systems, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	return markStandardRulesDueIn(withChange(ctx), tx, systems...)
}

// linkedSeriesSQL is the rule series the records the relationships $1 link
// reach on their components (#3820): every rule on a key the service keeps
// under a record, and every enabled rule bound to the component (by the
// component or its product), on the component's own value (the empty
// instance). The bound rules count whether the record carries their key yet
// or not: a batch that brings a record's first value of a key may land while
// the link ends, after the end read what the record carries, and its rule's
// series must be one the end locks, so the batch waits for the end and then
// judges no value of a link that has ended. Each row is the relationship,
// the rule, the component, and whether the series holds a streak.
//
// held is what the end settles, read once it holds the locks: the series on a
// key the record carries that a rule holds something on (a pending streak, a
// firing, or an open alarm). A bound rule on a key the record never carried
// is left out: what it holds came from the component's own values, and ending
// the link must not start its streak again.
func linkedSeriesSQL(held bool) string {
	holds, bound := "", `
				or (ru.enabled and ru.sample_lane in ('metric', 'property') and exists (select 1 from component_event_rule_binding b
					where b.rule_id = ru.id and (b.component_id = r.downstream_component_id
						or b.product_id = (select bc.product_id from component bc where bc.id = r.downstream_component_id))))`
	if held {
		bound = ""
		holds = `
			and (st.rule_id is not null
				or exists (select 1 from component_event_rule_firing f where f.rule_id = ru.id
					and f.component_id = r.downstream_component_id and f.instance = '')
				or exists (select 1 from alarm a where a.component_id = r.downstream_component_id and a.cleared_at is null
					and ` + ruleAlarmOn("ru.id", "''") + `))`
	}
	return `select r.id::text, ru.id::text, r.downstream_component_id::text, st.rule_id is not null
		from ` + recordRows + ` r
		join component_event_rule ru on true
		left join component_event_rule_state st on st.rule_id = ru.id and st.component_id = r.downstream_component_id and st.instance = ''
		where r.id = any($1::uuid[]) and r.downstream_component_id is not null` + holds + `
			and ((ru.sample_lane = 'metric' and exists (select 1 from metric_series ms join metric_type_in_effect() mt on mt.id = ms.metric_type_id
					where ms.owner_id = r.upstream_component_id and ms.owner_kind = 'component' and ms.instance = ` + recordInstanceSQL("r") + `
						and ms.upstream_component_id is null and mt.name = ru.sample_key))
				or (ru.sample_lane = 'property' and exists (select 1 from property pr join property_type_in_effect() pt on pt.id = pr.property_type_id
					where pr.component_id = r.upstream_component_id and pr.instance = ` + recordInstanceSQL("r") + `
						and pr.upstream_component_id is null and pt.name = ru.sample_key))` + bound + `)
		order by r.downstream_component_id, ru.id, r.id`
}

// linkedSeries is one row of linkedSeriesSQL.
type linkedSeries struct {
	rel, rule, component string
	streak               bool
}

func readLinkedSeries(ctx context.Context, tx pgx.Tx, ids []string, held bool) ([]linkedSeries, error) {
	rows, err := tx.Query(ctx, linkedSeriesSQL(held), ids)
	if err != nil {
		return nil, fmt.Errorf("storage: what the linked records reach: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (linkedSeries, error) {
		var s linkedSeries
		return s, r.Scan(&s.rel, &s.rule, &s.component, &s.streak)
	})
	if err != nil {
		return nil, fmt.Errorf("storage: what the linked records reach: %w", err)
	}
	return out, nil
}

// linkedHold is what ending one record's relationship must settle on its
// component (#3820): the rule series the record's values reached there that
// a rule holds something on, read under their locks.
type linkedHold struct {
	component string
	// rules is every rule holding something on the component's series, in
	// id order.
	rules []EventRule
	// streak names the rules among them with a pending streak there.
	streak map[string]bool
}

// linkSeriesCapDefault is the most rule series one transaction ending record
// links locks (#3820). Each series is an advisory lock, and Postgres keeps
// every lock a transaction holds in one shared table sized for about 64 a
// connection: a delete locking every series of a service that links
// thousands of records would fill it ("out of shared memory") for every
// session. A delete that reaches more ends its links in parts
// (endServiceLinks).
const linkSeriesCapDefault = 500

// linkSeriesLimit is the most rule series one transaction ending record links
// locks: linkSeriesCapDefault unless a test lowered it.
func (p *PG) linkSeriesLimit() int {
	if p.linkSeriesCap > 0 {
		return p.linkSeriesCap
	}
	return linkSeriesCapDefault
}

// ruleKeysLockKey holds which keys the rules read still (#3820). An end of
// record links takes it shared before it reads which rules its records
// reach. A rule write that can put a rule on a key takes it exclusive:
// a create, an edit and the boot seed's upsert (lockRuleKeys). So no rule
// comes onto a record's key between an end's read and its commit. Such a
// rule could be judged on the record's value while the link still stands,
// on a series the end never locked, and raise an alarm nothing would clear.
// Ends share it, so they never wait on each other here.
const ruleKeysLockKey = "event-rule/keys"

// lockRuleKeys takes ruleKeysLockKey: shared for an end of record links,
// exclusive for a rule write (Locking says where in the order).
func lockRuleKeys(ctx context.Context, q txQuerier, shared bool) error {
	fn := "pg_advisory_xact_lock"
	if shared {
		fn = "pg_advisory_xact_lock_shared"
	}
	if _, err := q.Exec(ctx, `select `+fn+`(hashtextextended($1, 0))`, ruleKeysLockKey); err != nil {
		return fmt.Errorf("storage: lock the rules' keys: %w", err)
	}
	return nil
}

// linkedPart is how many of the relationships rels, in order, one
// transaction ends (#3820): as many as keep the series their records reach
// (reach) at or under limit, counting a series two records share once. It
// always takes the first, whose series are at most the rules on its keys. A
// limit of 0 takes them all. Pure.
func linkedPart(rels []string, reach []linkedSeries, limit int) int {
	if limit <= 0 {
		return len(rels)
	}
	byRel := map[string][]string{}
	for _, s := range reach {
		byRel[s.rel] = append(byRel[s.rel], s.rule+"/"+s.component)
	}
	seen := map[string]bool{}
	for i, id := range rels {
		var add []string
		for _, k := range byRel[id] {
			if !seen[k] && !slices.Contains(add, k) {
				add = append(add, k)
			}
		}
		if i > 0 && len(seen)+len(add) > limit {
			return i
		}
		for _, k := range add {
			seen[k] = true
		}
	}
	return len(rels)
}

// lockLinkedHolds takes, in tx, the locks that settling what the records of
// the live relationships rels hold on their components needs. Then it reads
// what they hold (#3820). It takes them for the first of rels whose series
// fit in limit (linkedPart; 0 for no limit) and says how many that is.
//
// The locks come in the order of Locking, each set once: the rules' keys
// (shared, so no rule moves onto a key the records carry before this
// transaction commits), the rows of the rules the records reach, the
// components' calc marks, the due marks a release may park, and every series
// lock in one statement. Nothing after that takes a series lock, so an end
// never waits on one out of key order.
//
// What the records hold is read last, in a statement of its own. A batch
// may have written a firing under one of these series locks: once the batch
// commits, this read sees it. Read before the locks, the firing would be
// missed, and its alarm left with nothing that could clear it. The holds
// are keyed by relationship. A record that holds nothing has none.
func (p *PG) lockLinkedHolds(ctx context.Context, tx pgx.Tx, rels []*Relationship, limit int) (map[string]*linkedHold, int, error) {
	if err := lockRuleKeys(ctx, tx, true); err != nil {
		return nil, 0, err
	}
	// Postgres prices the reach far above what it costs and, with its
	// default on, compiles it: more time than the read itself. An end's
	// statements are short, so none is compiled (as systemPrints).
	if _, err := tx.Exec(ctx, `set local jit = off`); err != nil {
		return nil, 0, fmt.Errorf("storage: what the linked records reach: %w", err)
	}
	ids := make([]string, len(rels))
	for i, r := range rels {
		ids[i] = r.ID
	}
	reach, err := readLinkedSeries(ctx, tx, ids, false)
	if err != nil {
		return nil, 0, err
	}
	if h := p.linkHook; h != nil {
		h("reach")
	}
	taken := linkedPart(ids, reach, limit)
	if taken < len(ids) {
		ids = ids[:taken]
		reach = slices.DeleteFunc(reach, func(s linkedSeries) bool { return !slices.Contains(ids, s.rel) })
	}
	byID, err := lockLinkedRules(ctx, tx, reach)
	if err != nil {
		return nil, 0, err
	}
	if err := markLinkedCalcs(ctx, tx, linkedComponents(rels[:taken])); err != nil {
		return nil, 0, err
	}
	if len(reach) == 0 {
		return nil, taken, nil
	}
	var locks []string
	for _, s := range reach {
		locks = append(locks, ruleSeriesLockKey(s.rule, s.component, ""))
	}
	var comps, keys, insts []string
	for _, s := range reach {
		if r, ok := byID[s.rule]; ok && r.SampleLane == rules.LaneMetric {
			comps, keys, insts = append(comps, s.component), append(keys, r.SampleKey), append(insts, "")
		}
	}
	if err := lockSeriesReleaseDue(ctx, tx, comps, keys, insts); err != nil {
		return nil, 0, err
	}
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended(k, 0)) from (select distinct k from unnest($1::text[]) as t(k) order by k) s`, locks); err != nil {
		return nil, 0, fmt.Errorf("storage: lock the linked records' series: %w", err)
	}
	if h := p.linkHook; h != nil {
		h("locked")
	}
	held, err := readLinkedSeries(ctx, tx, ids, true)
	if err != nil {
		return nil, 0, err
	}
	holds := map[string]*linkedHold{}
	for _, s := range held {
		r, ok := byID[s.rule]
		if !ok {
			// A rule the reach did not name: on a key the record first carried
			// after the reach was read, and not bound to the component then.
			// Its series is not locked, so it is left as it is.
			continue
		}
		h := holds[s.rel]
		if h == nil {
			h = &linkedHold{component: s.component, streak: map[string]bool{}}
			holds[s.rel] = h
		}
		h.rules = append(h.rules, r)
		if s.streak {
			h.streak[s.rule] = true
		}
	}
	return holds, taken, nil
}

// lockLinkedRules takes, in tx, the row of every rule reach names FOR SHARE,
// by id, and returns the rules by id.
func lockLinkedRules(ctx context.Context, tx pgx.Tx, reach []linkedSeries) (map[string]EventRule, error) {
	if len(reach) == 0 {
		return nil, nil
	}
	ids := make([]string, len(reach))
	for i, s := range reach {
		ids[i] = s.rule
	}
	slices.Sort(ids)
	rows, err := tx.Query(ctx, `select `+eventRuleCols+` from component_event_rule where id = any($1::uuid[]) order by id for share`, slices.Compact(ids))
	if err != nil {
		return nil, fmt.Errorf("storage: lock the linked records' rules: %w", err)
	}
	rs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (EventRule, error) { return scanEventRule(r) })
	if err != nil {
		return nil, fmt.Errorf("storage: lock the linked records' rules: %w", err)
	}
	byID := make(map[string]EventRule, len(rs))
	for _, r := range rs {
		byID[r.ID] = r
	}
	return byID, nil
}

// sweepLinkedDueStreaks acts, in tx, on every streak of h whose sustain has
// already run out by now (#3820), as the sweep would (sweepStreakIn): the
// owed fire opens its alarm, the owed clear clears it. Run while the
// relationship is still live, so the act reads the record's value as the
// component's, as the sweep would have had it come first. Ending the
// relationship then ends only the streaks not yet due (endLinkedStreaks),
// and never swallows what the sweep owed. lockLinkedHolds took its locks; a
// streak outside h is left to the sweep. ctx must defer health
// (deferHealth), so the caller takes its health locks once, last.
func (p *PG) sweepLinkedDueStreaks(ctx context.Context, tx pgx.Tx, h *linkedHold, now time.Time) error {
	if h == nil || len(h.streak) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `select st.component_id::text, st.instance, st.pending, st.since, `+
		componentBindingsSQL("st.component_id", "ru.id")+`, `+ruleCols("ru.")+`
		from component_event_rule_state st
		join component_event_rule ru on ru.id = st.rule_id
		where st.component_id = $1::uuid and st.instance = '' and st.rule_id = any($2::uuid[])
		order by st.rule_id`, h.component, slices.Sorted(maps.Keys(h.streak)))
	if err != nil {
		return fmt.Errorf("storage: the linked record's due streaks: %w", err)
	}
	dues, err := scanDueStreaks(rows, now)
	if err != nil {
		return fmt.Errorf("storage: the linked record's due streaks: %w", err)
	}
	for _, d := range dues {
		if err := p.sweepStreakIn(ctx, tx, d); err != nil {
			return err
		}
	}
	return nil
}

// ClearReasonLinkEnded is the reason an alarm clears with when the only
// value it stood on was a record's, and the relationship linking that record
// to the component ended (#3820): nothing that could clear it reaches the
// component any more.
const ClearReasonLinkEnded = "link_ended"

// endLinkedHold settles, in tx and after the relationship r ended, what the
// record held on its component (h, locked by lockLinkedHolds) (#3820). Once
// the relationship ends, the record's values no longer describe the
// component, so what they started there does not go on: each streak ends,
// and each series is judged again without the record, as a release judges it
// (judgeSeriesTx with release). A series the component still has a value for
// is judged by that value. One left with none lets go of its firing and its
// alarm, audited as actorID, with the reason link_ended. ctx must defer
// health (deferHealth).
func (p *PG) endLinkedHold(ctx context.Context, tx pgx.Tx, actorID string, r *Relationship, h *linkedHold) error {
	if h == nil {
		return nil
	}
	for _, rule := range h.rules {
		if !h.streak[rule.ID] {
			continue
		}
		if _, err := tx.Exec(ctx, `delete from component_event_rule_state where rule_id = $1 and component_id = $2 and instance = ''`,
			rule.ID, h.component); err != nil {
			return fmt.Errorf("storage: end the linked record's streak: %w", err)
		}
	}
	m := newRuleMatcher(p, nil)
	o, err := m.ownerFacts(ctx, tx, h.component)
	if err != nil {
		return err
	}
	cause := clearCause{ClearReasonLinkEnded, "record " + r.Value + " no longer linked from " + r.UpstreamName}
	for _, rule := range h.rules {
		if !rule.Enabled {
			continue
		}
		// The rule as its bindings make it; one no binding reaches any more
		// still lets go of what it held.
		bound, _ := m.bound(rule, o, "")
		if _, err := p.judgeSeriesTx(ctx, tx, actorID, bound, o, "", true, cause); err != nil {
			return err
		}
	}
	return nil
}
