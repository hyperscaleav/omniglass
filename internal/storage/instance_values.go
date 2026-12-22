package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/transport"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// An owner-level question over an instanced key (ADR-0456, ADR-2877).
// `instance` names which one of several values of one key on one owner a row
// is, and `source` its observer (the endpoint whose task collected it, the
// sender a push names, `<component>/<endpoint>` for a fanned value). A reader
// that asks about the owner as a whole (the empty instance) reduces across
// every perspective (instance and source) of the key on the owner that is
// still live; a reader that names an instance reads exactly that instance and
// never reduces across instances. These are the reads and the two
// reductions the readers share: reconciliation's worst case and settlement's
// any-instance-agrees.

// latestObservedPerInstanceSQL reads the newest observed row of each live
// perspective of one key on an owner arc ($1 owner kind, $2 arc, $3 key, $4
// the transport names, $5 the native probe keys), newest first. A perspective
// is an (instance, source) pair, walked source first: which value of the key a row is, and who
// observed it (ADR-2877; a fanned row's source is its managing component and
// endpoint, sourceKeySQL, so pairs a managing component's rename split are one
// perspective), since two sources of one row (two endpoints, or two managing
// components) are two series, the transition guard keeping each to its own
// latest (writePropertySets). The
// pairs are walked one index probe at a time and each one's newest row is a
// probe of its own (property_source_series_idx leads with owner, type,
// source and instance, the walk readCalcInput makes), never a read of the
// key's whole history, which on the metric lane is the firehose.
// Observed only, the walk as well as the probe: the index is partial on
// observed rows, so a pair holding only intended or calculated rows is never
// walked (latestIntendedSQL reads told).
//
// Which perspectives are live is liveInstanceSQL's to say.
// Each perspective's newest row is by `ts desc, id desc` and ts must lead (#712):
// the lane is observed, whose ts a caller supplies, so a late-arriving older
// sample must not become current by being written last. The declared and intended lanes'
// order is insertion instead (seriesOrderSQL).
// lane is property or metric; value is the column expression read as value.
// A property read adds a sixth column, when its series last observed its value
// (#3091, property_observed), NULL with no stamp. The last column is the
// component a fanned value came through, empty for any other.
func latestObservedPerInstanceSQL(lane, value, col string) string {
	walk, newest := observedPerspectivesSQL(lane, value, col)
	stamp := ""
	if lane == "property" {
		stamp = ", " + observedLookupSQL("$2::uuid", "(select k.id from property_type_in_effect() k where k.name = $3)",
			"x.instance", "x.provenance", "x.source", "x.upstream_component_id")
	}
	return walk + `
		select x.value, x.ts, x.provenance, x.instance, ` + sourceRendered("x") + stamp + `, coalesce(x.upstream_component_id::text, '') from ` + newest + ` x
		where ` + liveInstanceSQL("x.instance", "x.source", "x.upstream_component_id", "$1", "$2", "$4", "$3", "$5") + `
		order by x.ts desc, x.id desc`
}

// observedPerspectivesSQL is the walk latestObservedPerInstanceSQL reads by,
// in two parts: the recursive CTE that walks an owner's observed
// perspectives of one key ($1 owner kind, $2 arc, $3 key), and the subquery
// that reads each one's newest row as (value, ts, id, provenance, instance,
// source, upstream_component_id), one per perspective, judged live by no one:
// a reader that keeps only the live ones filters it (latestObservedPerInstanceSQL),
// and one that lists a missing row beside them classifies it
// (instancePerspectivesSQL). lane, value and col are latestObservedPerInstanceSQL's.
func observedPerspectivesSQL(lane, value, col string) (walk, newest string) {
	walk = fmt.Sprintf(`with recursive inst(instance, source) as (
			(select instance, source from %[1]s
				where owner_kind = $1 and %[2]s = $2 and %[1]s_type_id = (select k.id from %[1]s_type_in_effect() k where k.name = $3)
				  and provenance = 'observed'
				order by source, instance limit 1)
			union all
			select nx.instance, nx.source from inst cross join lateral (
				select x.instance, x.source from %[1]s x
					where x.owner_kind = $1 and x.%[2]s = $2 and x.%[1]s_type_id = (select k.id from %[1]s_type_in_effect() k where k.name = $3)
					  and x.provenance = 'observed' and (x.source, x.instance) > (inst.source, inst.instance)
					order by x.source, x.instance limit 1) nx)`, lane, col)
	newest = fmt.Sprintf(`(
			select distinct on (i.instance, n.upstream_component_id, %[4]s) n.value, n.ts, n.id, n.provenance, i.instance, i.source, n.upstream_component_id
			from inst i,
				lateral (select %[2]s as value, ts, provenance, id, upstream_component_id from %[1]s
					where owner_kind = $1 and %[3]s = $2 and %[1]s_type_id = (select k.id from %[1]s_type_in_effect() k where k.name = $3)
					  and instance = i.instance and source = i.source and provenance = 'observed'
					order by ts desc, id desc limit 1) n
			where n.value is not null%[5]s
			order by i.instance, n.upstream_component_id, %[4]s, n.ts desc, n.id desc)`, lane, value, col,
		sourceKeySQL("i.source", "n.upstream_component_id"), notOwnRecordSQL(col, "$2::uuid", "i.instance"))
	if col == "component_id" {
		newest = newestPerspectivesSQL(`select * from ` + newest + ` own union all ` + linkedPerspectivesSQL(lane, value))
	}
	return walk, newest
}

// newestPerspectivesSQL is the newest row of each perspective among rows (a
// query of rows as observedPerspectivesSQL's newest shapes them): a
// component's own beside those it reads through a relationship (#3820). A row
// an older release stored on the component from the same service and endpoint
// is the same perspective, so the newer of the two is its value, never both.
func newestPerspectivesSQL(rows string) string {
	key := sourceKeySQL("z.source", "z.upstream_component_id")
	return `(select distinct on (z.instance, z.upstream_component_id, ` + key + `) z.* from (` + rows + `) z
		order by z.instance, z.upstream_component_id, ` + key + `, z.ts desc, z.id desc)`
}

// linkedPerspectivesSQL is the newest observed row of each perspective of
// one key ($3) a component ($1 owner kind, $2 arc) reads through a live
// relationship to a service's record (#3820, recordLinksSQL): per service and
// endpoint, the newest row the service keeps under the record, shaped as
// observedPerspectivesSQL's newest reads it. lane and value are its. The
// service's sources of the key are walked one index probe at a time, and each
// one's newest row under the record is a probe of its own
// (property_source_series_idx leads with owner, type, source and instance), so
// the read never grows with the record's history. The walk names no record:
// a service has a source an endpoint, and one that reported nothing under
// this record costs one empty probe.
func linkedPerspectivesSQL(lane, value string) string {
	return fmt.Sprintf(`(
			select n.value, n.ts, n.id, n.provenance, ''::text as instance, `+linkedSourceSQL("l", "n")+` as source, l.service as upstream_component_id
			from `+recordLinksSQL("$2::uuid", false)+` l
			cross join lateral (
				with recursive k(id) as (select k.id from %[1]s_type_in_effect() k where k.name = $3),
				src(source) as (
					(select x.source from %[1]s x
						where x.component_id = l.service and x.%[1]s_type_id = (select id from k) and x.provenance = 'observed'
						order by x.source limit 1)
					union all
					select nx.source from src cross join lateral (select x.source from %[1]s x
						where x.component_id = l.service and x.%[1]s_type_id = (select id from k) and x.provenance = 'observed'
						  and x.source > src.source
						order by x.source limit 1) nx)
				select nv.*, src.source from src cross join lateral (
					select %[2]s as value, ts, provenance, id from %[1]s
					where component_id = l.service and %[1]s_type_id = (select id from k) and instance = l.record
					  and source = src.source and provenance = 'observed' and upstream_component_id is null
					order by ts desc, id desc limit 1) nv) n
			where $1 = 'component' and n.value is not null)`, lane, value)
}

// notOwnRecordSQL is the predicate, after a where, that leaves out a row a
// component (the owner arc on column col) keeps under one of its records
// (ownRecordInstanceSQL); nothing for any other owner kind.
func notOwnRecordSQL(col, owner, instance string) string {
	if col != "component_id" {
		return ""
	}
	return " and not " + ownRecordInstanceSQL(owner, instance)
}

// latestObservedMetricPerInstanceSQL is latestObservedPerInstanceSQL on the
// metric lane (#1275): the owner's observed series of the key, each one's
// newest sample a probe of its own, the newest per live perspective (an
// instance and the source that observed it; a perspective has a series per
// collecting outpost, which this merges), newest first. lane is the metric
// lane's days.
func latestObservedMetricPerInstanceSQL(lane string) string {
	return `select x.value, x.ts, x.provenance, x.instance, ` + sourceRendered("x") + `, coalesce(x.upstream_component_id::text, '') from ` +
		observedMetricPerspectivesSQL(lane, liveInstanceSQL("s.instance", "s.source", "s.upstream_component_id", "$1", "$2::uuid", "$4", "$3", "$5")) + ` x
	order by x.ts desc, x.id desc`
}

// observedMetricPerspectivesSQL is the subquery latestObservedMetricPerInstanceSQL
// reads: the newest sample of each observed perspective of one key on an owner
// ($1 owner kind, $2 arc, $3 key) as (value, ts, id, provenance, instance,
// source, upstream_component_id), kept to those where holds (an SQL predicate over
// the series s; "true" keeps every one, for a reader that classifies them,
// instancePerspectivesSQL). lane is the metric lane's days.
func observedMetricPerspectivesSQL(lane, where string) string {
	typeID := "(select k.id from metric_type_in_effect() k where k.name = $3)"
	return newestPerspectivesSQL(`(
		select distinct on (s.instance, s.upstream_component_id, ` + sourceKeySQL("s.source", "s.upstream_component_id") + `) n.value, n.ts, n.id, s.provenance, s.instance, s.source, s.upstream_component_id
		from metric_series s cross join lateral (` + metricNewestSQL("s.id", lane) + `) n
		where ` + metricSeriesWhere("s", "$1", "$2::uuid", typeID) + `
		  and s.provenance = 'observed' and ` + where + `
		  and not ($1 = 'component' and ` + ownRecordInstanceSQL("$2::uuid", "s.instance") + `)
		order by s.instance, s.upstream_component_id, ` + sourceKeySQL("s.source", "s.upstream_component_id") + `, n.ts desc, n.id desc)
		union all
		-- The component's own value a service reports under a record a live
		-- relationship links to it (#3820), one perspective per service and
		-- endpoint.
		(select distinct on (s.upstream_component_id, s.source) n.value, n.ts, n.id, s.provenance, s.instance, s.source, s.upstream_component_id
		from (select ms.id, ms.provenance, ''::text as instance, ` + linkedSourceSQL("l", "ms") + ` as source, l.service as upstream_component_id
			from ` + recordLinksSQL("$2::uuid", false) + ` l
			join metric_series ms on ms.owner_id = l.service and ms.owner_kind = 'component' and ms.metric_type_id = ` + typeID + `
				and ms.instance = l.record and ms.upstream_component_id is null and ms.provenance = 'observed'
			where $1 = 'component') s
		cross join lateral (` + metricNewestSQL("s.id", lane) + `) n
		where ` + where + `
		order by s.upstream_component_id, s.source, n.ts desc, n.id desc)`)
}

// sourceKeySQL is a row's source as two rows of one perspective compare it
// (source and managing component SQL expressions): the source itself, but for
// a fanned row (ADR-1282) only its endpoint, since its source carries the
// managing component's name as it was when written and the managing component
// is the row's upstream_component_id beside it. A renamed managing component is the
// same source, so its rows before and after the rename are one perspective, as
// sourceRendered reads them under one current name.
func sourceKeySQL(source, managedBy string) string {
	return fmt.Sprintf(`(case when %[2]s is null then %[1]s else regexp_replace(%[1]s, '^.*/', '') end)`, source, managedBy)
}

// liveInstanceSQL is the one test of whether an observed perspective (an
// instance and the source that observed it) is live (ADR-0456, ADR-2877), the
// predicate every owner-level read that reduces across instances applies, so
// no reader can draw the line elsewhere. It is live when its observer is
// (observerLiveSQL) and its instance is (instanceLiveSQL). Each argument is a
// SQL expression: the instance, the source, the row's managing component
// (upstream_component_id), the owner kind, the owner's arc (its uuid), the
// transport names as a text array (transportNames), the key's name, and the
// native probe keys as a text array (probekeys.Native).
func liveInstanceSQL(instance, source, managedBy, ownerKind, arc, transports, key, native string) string {
	return "(" + observerLiveSQL(instance, source, managedBy, ownerKind, arc, transports, key, native) +
		" and " + instanceLiveSQL(instance, ownerKind, arc, transports, key, native) + ")"
}

// observerLiveSQL is whether a row's observer, named in its source
// (ADR-2877 point 6), still reports the key at the row's instance. A row a
// service reported (ADR-1282) names `<component>/<endpoint>`, an endpoint the
// service holds and the owner does not, so it is live while that endpoint
// exists, its driver still emits the key, and the service has a live
// manages relationship to the owner. Once that ends nothing more reaches
// the owner, so its last value is frozen.
// A record a service pushed (#3633) names no transport after the slash, as a
// push sender's own name does not, so no endpoint need be there: it is live
// while the service's relationship to the owner is.
// Any other row is live when its source is empty, names no transport (a push
// sender's own name, which nothing retires), or names an endpoint the owner
// has now whose driver still emits the key. A source naming a transport the
// owner has no endpoint of is a retired observer: an endpoint's name is its
// transport (ADR-1133), so it names an endpoint since deleted, whose last
// reading is frozen, since nothing prunes a series' latest row. Age cannot
// tell it apart, because a property is transition-only and a live, unchanged
// value carries an old ts.
func observerLiveSQL(instance, source, managedBy, ownerKind, arc, transports, key, native string) string {
	return fmt.Sprintf(`(case when %[2]s is not null then
			(not (regexp_replace(%[1]s, '^.*/', '') = any(%[5]s::text[]))
				or exists (select 1 from endpoint e
					where e.component = %[2]s and e.name = regexp_replace(%[1]s, '^.*/', '')
					  and %[8]s))
			and exists (select 1 from `+recordRows+` r
				where r.ended_at is null and r.upstream_component_id = %[2]s
					and ((%[3]s = 'component' and r.downstream_component_id = %[4]s)
						or (%[3]s = 'system' and r.downstream_system_id = %[4]s)))
		else %[1]s = '' or not (%[1]s = any(%[5]s::text[]))
			or exists (select 1 from endpoint e
				where %[3]s = 'component' and e.component = %[4]s and e.name = %[1]s
				  and %[8]s)
		end)`, source, managedBy, ownerKind, arc, transports, key, native, endpointEmitsSQL("e", key, instance, native))
}

// instanceLiveSQL is whether an observed row's instance still names a value
// the owner has. A probe key keeps its endpoint as its instance (ADR-2877
// point 1), since its value is about the endpoint, so on a probe key (a
// native one) an instance naming a transport is live only while the owner
// has that endpoint. On any other key an instance naming a transport names
// no value of the key: an endpoint is an observer, whose name goes in source
// (#2885 moved every plain value to the empty instance, and the push lane
// refuses such an instance), so it is never live. Any other instance (the
// owner-level one, a row a driver or a push names) is live. Only a component
// has endpoints, so on any other owner an instance naming a transport is
// never live.
func instanceLiveSQL(instance, ownerKind, arc, transports, key, native string) string {
	return fmt.Sprintf(`(%[1]s = '' or not (%[1]s = any(%[4]s::text[]))
		       or (%[5]s = any(%[6]s::text[]) and exists (select 1 from endpoint e
			where %[2]s = 'component' and e.component = %[3]s and e.name = %[1]s)))`,
		instance, ownerKind, arc, transports, key, native)
}

// endpointEmitsSQL is whether the endpoint row e (an alias) still reports
// key at instance: an endpoint with no driver has no spec to have dropped
// it, a native probe key is the node's own, not a driver's emit, so it stays
// live on its endpoint whatever the driver emits, and otherwise the driver's
// current spec must emit it (#1217, driverEmitsSQL).
func endpointEmitsSQL(e, key, instance, native string) string {
	return fmt.Sprintf(`(%[1]s.driver_id is null or %[2]s = any(%[3]s::text[]) or %[4]s)`,
		e, key, native, driverEmitsSQL(e, key, instance))
}

// driverEmitsSQL is whether the endpoint row e's driver (an alias) still
// emits key at instance in its current spec: a poll's or a listener's emit
// of that name (Poll.Emits, Listener.Emits in internal/driver/spec.go), read
// off the spec column so a spec update or a seeded upgrade that drops the
// emit takes effect on the next read with nothing to re-derive. The owner's
// own value (the empty instance) is the bare key's emit. Any other instance
// is a static one (#1252, ADR-2877 point 4), the emit the driver authored as
// `key[instance]`, live while the spec names it and ended when it stops, or
// a table's row (#2886, ADR-2877 points 3 and 4): live while the latest
// complete read of a table the endpoint reads saw it (table_instance last
// observed at its table_read's read), and the poll that reads the table
// still reads one (records with no record key, or an snmp walk, #2853) and
// emits the bare key, so a spec that stops reading the table keeps none of
// its rows live; or an identified table's row (ADR-2865, a records poll with
// a record key and an instance), live while the poll emits the bare key: no
// complete read is accounted for it, so a row a read stops listing holds its
// last value until the poll stops emitting the key or the binding goes. The bare key's
// emit keeps no instance live but the empty one. It is the one place that
// says what a driver emits.
func driverEmitsSQL(e, key, instance string) string {
	return fmt.Sprintf(`exists (select 1 from driver d
				cross join lateral (select jsonb_build_object('n', case when %[3]s = '' then %[2]s else %[2]s || '[' || %[3]s || ']' end) as v) emit
				where d.id = %[1]s.driver_id
				and (jsonb_path_exists(d.spec, '$.polls[*].emits[*] ? (@.name == $n)', emit.v)
				  or jsonb_path_exists(d.spec, '$.listeners[*].emits[*] ? (@.name == $n)', emit.v)
				  or (%[3]s <> '' and jsonb_path_exists(d.spec, '$.polls[*] ? (`+pollReadsIdentifiedTable+`).emits[*] ? (@.name == $k)',
					jsonb_build_object('k', %[2]s)))
				  or (%[3]s <> '' and exists (select 1 from table_instance ti
					join table_read tr on tr.endpoint_id = ti.endpoint_id and tr.function_name = ti.function_name
					where ti.endpoint_id = %[1]s.id and ti.instance = %[3]s and ti.last_observed_at >= tr.read_at and ti.ended_at is null
					  and jsonb_path_exists(d.spec, '$.polls[*] ? (@.name == $f && `+pollReadsTable+`).emits[*] ? (@.name == $k)',
						jsonb_build_object('f', ti.function_name, 'k', %[2]s))))))`,
		e, key, instance)
}

// nativeKeys is every key liveInstanceSQL keeps live on its own endpoint
// whatever the driver emits: the keys a native probe writes
// (probekeys.Native), and the webhook receiver's counts (#1369), which the
// server writes under the endpoint's name and no driver spec emits.
func nativeKeys() []string {
	return append(probekeys.Native(), writerclass.WebhookPostCount, writerclass.WebhookRefusalCount)
}

// transportNames is every registered transport's name, the vocabulary an
// endpoint's name is drawn from (latestObservedPerInstanceSQL's $4).
func transportNames() []string {
	all := transport.All()
	names := make([]string, len(all))
	for i, t := range all {
		names[i] = t.Name
	}
	return names
}

// latestIntendedSQL reads told's candidates on an owner arc ($1 owner kind,
// $2 arc, $3 property key): the newest intended row of each instance a
// command targeting the key on the owner named, newest first. An intended row
// is a command's (ADR-0456: its stamper is the command, on the command's
// instance), so those instances are every series one can sit on, and each is
// one probe, never a walk of the observed instances. Each instance's newest row,
// and the newest across instances, is by `id desc`, insertion order (#712): an
// intended row's ts is the database's now at the command's open, never a
// caller's, so a clock stepping backwards must not make an earlier command's
// intent the told value (seriesOrderSQL). ts is only read out as an annotation.
func latestIntendedSQL(col string) string {
	return fmt.Sprintf(`select n.value, n.ts, n.provenance, i.instance, n.source from
			(select distinct c.instance from command c
				where c.owner_kind = $1 and c.%[2]s = $2
				  and c.command_type_id in (select ct.id from command_type ct
					where ct.target_property_type_id in (select id from property_type where name = $3))) i,
			lateral (select %[1]s as value, ts, provenance, id, source from property
				where owner_kind = $1 and %[2]s = $2 and property_type_id = (select id from property_type_in_effect() property_type where name = $3)
				  and instance = i.instance and provenance = 'intended'
				order by id desc limit 1) n
		where n.value is not null
		order by n.id desc`, declaredCurrentExpr, col)
}

// latestObservedValues reads the current observed value of every live
// instance of one key on an owner: each instance's latest row (ts desc, id
// desc, the rule latestValue applies to one series), returned newest first, so
// the first element is the newest value across instances. An instance whose
// latest row is the unset tombstone has no current value and is left out, as
// is a retired observer (latestObservedPerInstanceSQL). Scope-guarded on the
// owner like latestValue: an unknown or out-of-scope owner folds to no values.
func (p *PG) latestObservedValues(ctx context.Context, q querier, ownerKind, ownerID, key string, s scope.Set) ([]CurrentValue, error) {
	col, err := ownerColumn(ownerKind)
	if err != nil {
		return nil, err
	}
	arc, err := p.ownerArcValueInScope(ctx, q, ownerKind, ownerID, s)
	if isOwnerNotFound(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return readPropertyValues(ctx, q, ownerID, key, observedPropertySQL(col), ownerKind, arc, key, transportNames(), nativeKeys())
}

// readPropertyValues runs a per-instance property read whose rows are
// (value, ts, provenance, instance, source), newest first, and on an observed
// read two more, the series' observed stamp and the component a fanned value
// came through (latestObservedPerInstanceSQL).
func readPropertyValues(ctx context.Context, q querier, ownerID, key, sql string, args ...any) ([]CurrentValue, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: latest values %s/%s: %w", ownerID, key, err)
	}
	defer rows.Close()
	var out []CurrentValue
	for rows.Next() {
		var (
			cv    CurrentValue
			value []byte
		)
		dest := []any{&value, &cv.TS, &cv.Provenance, &cv.Instance, &cv.Source}
		if len(rows.FieldDescriptions()) > len(dest) {
			dest = append(dest, &cv.ObservedAt, &cv.managedBy)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, fmt.Errorf("storage: latest values %s/%s: %w", ownerID, key, err)
		}
		cv.ObservedAt = observedSince(cv.ObservedAt, cv.TS)
		cv.Value = copyRaw(value)
		out = append(out, cv)
	}
	return out, rows.Err()
}

// latestObservedMetricValues is latestObservedValues' numeric-lane twin, the
// double rendered as canonical float text so a comparison is float equality.
// ownerID is an already-resolved arc on every path that reaches it
// (settlement), so it resolves scope-blind like latestMetricValue.
func (p *PG) latestObservedMetricValues(ctx context.Context, q querier, ownerKind, ownerID, key string) ([]CurrentValue, error) {
	if _, err := ownerColumn(ownerKind); err != nil {
		return nil, err
	}
	arc, err := p.ownerArcValue(ctx, q, ownerKind, ownerID)
	if isOwnerNotFound(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	lane, err := p.metricLane(ctx, q)
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, latestObservedMetricPerInstanceSQL(lane), ownerKind, arc, key, transportNames(), nativeKeys())
	if err != nil {
		return nil, fmt.Errorf("storage: latest metric values %s/%s: %w", ownerID, key, err)
	}
	defer rows.Close()
	var out []CurrentValue
	for rows.Next() {
		var (
			cv CurrentValue
			v  float64
		)
		if err := rows.Scan(&v, &cv.TS, &cv.Provenance, &cv.Instance, &cv.Source, &cv.managedBy); err != nil {
			return nil, fmt.Errorf("storage: latest metric values %s/%s: %w", ownerID, key, err)
		}
		cv.Value = json.RawMessage(strconv.FormatFloat(v, 'g', -1, 64))
		out = append(out, cv)
	}
	return out, rows.Err()
}

// latestObservedTargetValues reads every live instance's current observed
// value of a command type's target, on whichever lane the target names (none
// for no target). ownerID is a resolved arc (see latestTargetValue).
func (p *PG) latestObservedTargetValues(ctx context.Context, q querier, ct *CommandType, ownerKind, ownerID string) ([]CurrentValue, error) {
	switch {
	case ct.TargetMetricType != "":
		return p.latestObservedMetricValues(ctx, q, ownerKind, ownerID, ct.TargetMetricType)
	case ct.TargetPropertyType != "":
		return p.latestObservedValues(ctx, q, ownerKind, ownerID, ct.TargetPropertyType, scope.Set{All: true})
	default:
		return nil, nil
	}
}

// sameValue reports whether two current values mean the same JSON value: the
// one comparison every reader that sets an observed value beside a declared or
// intended one shares (Settle, worstCaseValue, agreeingValue). Both are
// already typed (observedValueExpr), so what is left is spelling: 3 and 3.0,
// or an object's key order and spacing. Pure.
func sameValue(a, b json.RawMessage) bool {
	if bytes.Equal(a, b) {
		return true
	}
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}

// worstCaseValue is reconciliation's reduction of the observed instances of a
// key against want (ADR-0456): drift when any instance disagrees with want,
// and the value shown is then the newest disagreeing one, else the newest
// agreeing one. With no want there is nothing to disagree with, so it is the
// newest value and no drift. values is newest first, as latestObservedValues returns
// it. Pure.
func worstCaseValue(want json.RawMessage, values []CurrentValue) (*CurrentValue, bool) {
	if len(values) == 0 {
		return nil, false
	}
	if want != nil {
		for i := range values {
			if !sameValue(values[i].Value, want) {
				return &values[i], true
			}
		}
	}
	return &values[0], false
}

// agreeingValue is settlement's reduction of the observed instances of a
// command's target (ADR-0456): the newest instance that agrees with the
// intended value, else the newest observed on any instance, else nil (nothing
// observed). Judged by Settle, that is settled when any instance agrees,
// failed past the window when instances were observed and none agrees, and
// timed out when nothing was. values is newest first. Pure.
func agreeingValue(intended *CurrentValue, values []CurrentValue) *CurrentValue {
	if len(values) == 0 {
		return nil
	}
	if intended != nil {
		for i := range values {
			if sameValue(values[i].Value, intended.Value) {
				return &values[i]
			}
		}
	}
	return &values[0]
}
