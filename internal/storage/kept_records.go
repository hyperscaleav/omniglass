package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// What a component holds that is its own, and what it keeps under its records
// (#3820), read by the instances its rows are at and never row by row: a
// service can keep years of changes under thousands of records.

// ownPropertyTypesSQL is the property types a component (an SQL expression)
// has an observed row of its own of, as one column, id: at an instance that
// is none of its records' (ownRecordInstanceSQL) and holds want (an SQL
// predicate over x.instance). types narrows it to the types it names (typeSQL).
//
// It walks the distinct (type, instance) pairs of property_series_idx, one
// index probe a pair, and leaves a type at its first own instance. So a type
// the component reports itself costs one probe or a few, and one it only
// keeps under records costs a probe a record, whatever history each holds.
func ownPropertyTypesSQL(component, types, want string) string {
	row := func(where string) string {
		return `select x.property_type_id, x.instance, (` + want + `) and not ` + ownRecordInstanceSQL(component, "x.instance") + ` as own from property x
			where x.component_id = ` + component + ` and x.provenance = 'observed'` + typeSQL("x.property_type_id", types) + where + `
			order by x.property_type_id, x.instance limit 1`
	}
	return `(with recursive w(type, instance, own) as (
			(` + row("") + `)
			union all
			select n.* from w cross join lateral (
				(` + row(` and w.own and x.property_type_id > w.type`) + `)
				union all
				(` + row(` and not w.own and (x.property_type_id, x.instance) > (w.type, w.instance)`) + `)) n)
		select w.type as id from w where w.own)`
}

// What a service kept under a record goes, every value with it, once the
// record was never linked to anything and the service has not reported it for
// as long as that kind of data is kept (ADR-3820). A service that names its
// records by ids that change (a meeting's, say) would otherwise keep the last
// value of each for good. Everything else keeps its last values: a record a
// relationship names or ever named, and a component's own.

// keptAtOnce is the most records one round of PruneKeptRecords works on, all
// under one hold of their service's row.
const keptAtOnce = 200

// keptLockWait is how long a prune waits for a service's row before it leaves
// the service for the next pass.
const keptLockWait = "2s"

// waitingRecordSQL is whether the service_record row s waits for a person, or
// is matched and about to be linked: what the Approvals page lists comes from
// one.
const waitingRecordSQL = `(s.outcome in ('matched', 'several', 'shared') or s.moved)`

// silentRecordsSQL is the records of the service $1 a prune may let go of: it
// never linked one, nothing about one waits, and none was reported within the
// shortest window ($2 the metric lane's days, $3 the property lane's, or a
// type's own).
const silentRecordsSQL = `select k.key_id, k.value, k.heard_at from kept_record k
	where k.service_id = $1::uuid and not k.linked
		and k.heard_at < now() - make_interval(days => least($2::int, $3::int,
			(select min(t.retention_days) from metric_type t), (select min(t.retention_days) from property_type t)))
		and not exists (select 1 from service_record s where s.service_id = k.service_id and s.key_id = k.key_id and s.value = k.value and ` + waitingRecordSQL + `)`

// distinctInstancesSQL walks the distinct instances of the service's rows of
// an event or log table, one index probe each.
func distinctInstancesSQL(table, service string) string {
	return `(with recursive w(instance) as (
			(select x.instance from ` + table + ` x where x.component_id = ` + service + ` order by x.instance limit 1)
			union all
			select n.instance from w cross join lateral (select x.instance from ` + table + ` x
				where x.component_id = ` + service + ` and x.instance > w.instance order by x.instance limit 1) n)
		select instance from w)`
}

// recordNamesSQL is the values the record's instance i may name, as (value):
// the text after its key, and that text up to its first slash. An instance
// does not say whether its slash is the record's own or starts a part of it.
func recordNamesSQL(i string) string {
	return `(select substr(` + i + `, 38) as value union select split_part(substr(` + i + `, 38), '/', 1))`
}

// hearKeptRecordsSQL brings kept_record.heard_at of the service $1 up to when
// it last reported each record, by whatever still says so: a property's stamp
// (written whether or not the value changed), a metric's newest sample, an
// event, a log line, the unmatched list, and the match's row, which is marked
// at most once a day. Each kind of row goes on its own window, so the pass
// writes down what they say while they are there. Only a record not heard for
// a day is looked at, so one reported all the time costs a write a day.
var hearKeptRecordsSQL = `update kept_record k set heard_at = least(e.at, now())
	from (select y.key_id, y.value, max(y.at) as at from (
			select ` + recordKeySQL("i.instance") + ` as key_id, v.value, i.at from (
				select o.instance, max(o.observed_at) as at from property_observed o where o.owner_id = $1::uuid and o.instance <> '' group by o.instance
				union all
				select ms.instance, n.ts from metric_series ms cross join lateral (` + metricNewestRawSQL("ms.id") + `) n where ms.owner_id = $1::uuid and ms.instance <> ''
				union all
				select w.instance, n.ts from ` + distinctInstancesSQL("event", "$1::uuid") + ` w
					cross join lateral (select x.ts from event x where x.component_id = $1::uuid and x.instance = w.instance order by x.ts desc limit 1) n
				union all
				select w.instance, n.at from ` + distinctInstancesSQL("log_line", "$1::uuid") + ` w
					cross join lateral (select coalesce(x.received_at, x.ts) as at from log_line x where x.component_id = $1::uuid and x.instance = w.instance
						order by coalesce(x.received_at, x.ts) desc limit 1) n) i
			cross join lateral ` + recordNamesSQL("i.instance") + ` v
			union all
			select u.key_id, u.value, u.last_heard_at from unmatched_record u where u.upstream_component_id = $1::uuid
			union all
			select s.key_id, s.value, s.heard_at from service_record s where s.service_id = $1::uuid) y
		where y.key_id is not null group by 1, 2) e
	where k.service_id = $1::uuid and k.key_id = e.key_id and k.value = e.value and not k.linked
		and k.heard_at < now() - interval '1 day' and e.at > k.heard_at`

// spentKeptSQL is what the service $1 holds under the first $4 records, by
// key, that a prune has work on: ones with a value past its window ($2, $3 as
// silentRecordsSQL, or its type's own), and ones that hold nothing, so only
// the note is left. One row a held thing, with due whether its window has
// passed: a property by its type and instance while it has a reported value, a
// metric series by its id once its samples have gone (the metric lane takes
// those), an event and a log line by its instance, never due here. A row whose instance another record, one
// still reported or linked, may own is no silent record's.
var spentKeptSQL = `with silent as materialized (` + silentRecordsSQL + `),
	inst as (
		select 'metric' as kind, ms.metric_type_id as type_id, ms.instance, ms.id as series,
			coalesce(t.retention_days, $2::int) as days, exists (` + metricNewestRawSQL("ms.id") + `) as waits
		from metric_series ms join metric_type t on t.id = ms.metric_type_id where ms.owner_id = $1::uuid and ms.instance <> ''
		union all
		select 'property', w.type, w.instance, null::bigint, coalesce(t.retention_days, $3::int),
			not exists (select 1 from property o where o.component_id = $1::uuid and o.property_type_id = w.type and o.instance = w.instance and o.provenance = 'observed')
		from (with recursive w(type, instance) as (
				(select x.property_type_id, x.instance from property x where x.component_id = $1::uuid order by x.property_type_id, x.instance limit 1)
				union all
				select n.* from w cross join lateral (select x.property_type_id, x.instance from property x
					where x.component_id = $1::uuid and (x.property_type_id, x.instance) > (w.type, w.instance)
					order by x.property_type_id, x.instance limit 1) n)
			select * from w) w join property_type t on t.id = w.type
		union all
		select 'event', null::uuid, w.instance, null::bigint, null::int, false from ` + distinctInstancesSQL("event", "$1::uuid") + ` w
		union all
		select 'log', null::uuid, w.instance, null::bigint, null::int, false from ` + distinctInstancesSQL("log_line", "$1::uuid") + ` w),
	named as materialized (
		select i.*, ` + recordKeySQL("i.instance") + ` as key_id, v.value from inst i cross join lateral ` + recordNamesSQL("i.instance") + ` v
		where ` + recordKeySQL("i.instance") + ` is not null),
	held as materialized (
		select n.*, not n.waits and n.days is not null and s.heard_at < now() - make_interval(days => n.days)
			and not exists (select 1 from kept_record o cross join lateral ` + recordNamesSQL("n.instance") + ` v
				where o.service_id = $1::uuid and o.key_id = n.key_id and o.value = v.value
					and not exists (select 1 from silent q where q.key_id = o.key_id and q.value = o.value)) as due
		from named n join silent s on s.key_id = n.key_id and s.value = n.value),
	chosen as (
		select s.key_id, s.value from silent s
		where exists (select 1 from held h where h.key_id = s.key_id and h.value = s.value and h.due)
			or (not exists (select 1 from held h where h.key_id = s.key_id and h.value = s.value)
				and not exists (select 1 from unmatched_record u where u.upstream_component_id = $1::uuid and u.key_id = s.key_id and u.value = s.value
					and u.last_heard_at >= now() - $5::interval))
		order by s.key_id, s.value limit $4)
	select c.key_id::text, c.value, coalesce(h.kind, ''), coalesce(h.type_id::text, ''), coalesce(h.instance, ''), coalesce(h.series, 0), coalesce(h.due, false)
	from chosen c left join held h on h.key_id = c.key_id and h.value = c.value
	order by 1, 2, 3, 4, 5`

// keptRecordAt is one record of a service: its key's id and its value.
type keptRecordAt struct{ key, value string }

// keptThing is one thing a service holds under a record (spentKeptSQL).
type keptThing struct {
	keptRecordAt
	kind, typeID, instance string
	series                 int64
	due                    bool
}

// PruneKeptRecords lets go of what services kept under records never linked to
// anything and no longer reported, each kind of value once its own window has
// passed since the record's last report (metricDays and propertyDays, or its
// type's own), and of the note of each such record (kept_record) once nothing
// is left under it. What was worked out from a value goes with it: a metric
// series' trends and blocks, a property's stamp and its time in state. It
// returns how many rows went, about limit at most; fewer means there is no
// more to do now.
//
// A service at a time: it reads what is spent without a lock, then holds the
// service's row and looks again at only the records it read (pruneSpent).
func (p *PG) PruneKeptRecords(ctx context.Context, metricDays, propertyDays, limit int) (int64, error) {
	if limit <= 0 {
		return 0, fmt.Errorf("storage: prune kept records: limit %d, want at least 1", limit)
	}
	rows, err := p.pool.Query(ctx, `select distinct service_id::text from kept_record where not linked and heard_at < now() - interval '1 day' order by 1`)
	if err != nil {
		return 0, fmt.Errorf("storage: prune kept records: %w", err)
	}
	services, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, fmt.Errorf("storage: prune kept records: %w", err)
	}
	var total int64
	for _, service := range services {
		if _, err := p.pool.Exec(ctx, hearKeptRecordsSQL, service); err != nil {
			return total, fmt.Errorf("storage: when %s last reported its records: %w", service, err)
		}
		for total < int64(limit) {
			n, err := p.pruneServiceKeptRecords(ctx, service, metricDays, propertyDays, limit-int(total))
			total += n
			if err != nil {
				return total, fmt.Errorf("storage: prune the kept records of %s: %w", service, err)
			}
			if n == 0 {
				break
			}
		}
	}
	return total, nil
}

// pruneServiceKeptRecords is one round of PruneKeptRecords on one service: at
// most keptAtOnce records and about limit rows. Zero is a service with no more
// to do, or one too busy to hold.
func (p *PG) pruneServiceKeptRecords(ctx context.Context, service string, metricDays, propertyDays, limit int) (int64, error) {
	var any bool
	if err := p.pool.QueryRow(ctx, `select exists (`+silentRecordsSQL+`)`, service, metricDays, propertyDays).Scan(&any); err != nil || !any {
		return 0, err
	}
	since, ok, err := p.keptFence(ctx, service)
	if err != nil || !ok {
		return 0, err
	}
	rows, err := p.pool.Query(ctx, spentKeptSQL, service, metricDays, propertyDays, keptAtOnce, UnmatchedMaxAge.String())
	if err != nil {
		return 0, err
	}
	things, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (keptThing, error) {
		var t keptThing
		return t, r.Scan(&t.key, &t.value, &t.kind, &t.typeID, &t.instance, &t.series, &t.due)
	})
	if err != nil || len(things) == 0 {
		return 0, err
	}
	if h := p.keptHook; h != nil {
		h("walked")
	}
	return p.pruneSpent(ctx, service, since, things, limit)
}

// keptSince is the newest id of each table a record's rows land in.
type keptSince struct{ property, series, event, line int64 }

// keptFence waits out every landing under way for the service, then reads the
// newest ids. A landing holds its service's row FOR KEY SHARE from before it
// writes, so any row under a record that a walk begun after this does not see
// has an id past these. ok is false when the service is too busy to hold.
func (p *PG) keptFence(ctx context.Context, service string) (since keptSince, ok bool, err error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return since, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if ok, err = holdKeptService(ctx, tx, service); err != nil || !ok {
		return since, false, err
	}
	if err := tx.QueryRow(ctx, `select (select coalesce(max(id), 0) from property), (select coalesce(max(id), 0) from metric_series),
		(select coalesce(max(id), 0) from event), (select coalesce(max(id), 0) from log_line)`).Scan(&since.property, &since.series, &since.event, &since.line); err != nil {
		return since, false, err
	}
	return since, true, tx.Commit(ctx)
}

// holdKeptService takes, in tx, the service's row FOR UPDATE, which no landing
// for it passes (Locking). false is a service not held within keptLockWait.
func holdKeptService(ctx context.Context, tx pgx.Tx, service string) (bool, error) {
	if _, err := tx.Exec(ctx, `set local lock_timeout = '`+keptLockWait+`'`); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `select 1 from component where id = $1::uuid for update`, service); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// pruneSpent holds the service's row, checks that each record of things is
// still silent (stillSilent), and deletes what is due under those that are,
// about limit rows. A record left with nothing goes, with its rows on the
// unmatched list and in the match. Every statement is of the records and
// things given, so the hold does not grow with the service.
func (p *PG) pruneSpent(ctx context.Context, service string, since keptSince, things []keptThing, limit int) (int64, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if ok, err := holdKeptService(ctx, tx, service); err != nil || !ok {
		return 0, err
	}
	silent, err := stillSilent(ctx, tx, service, since, things)
	if err != nil {
		return 0, err
	}
	var types, instances []string
	var series []int64
	for _, t := range things {
		if !t.due || !silent[t.keptRecordAt] {
			continue
		}
		if t.kind == "metric" {
			series = append(series, t.series)
		} else {
			types, instances = append(types, t.typeID), append(instances, t.instance)
		}
	}
	var n int64
	del := func(sql string, args ...any) error {
		left := int64(limit) - n
		if left <= 0 {
			return nil
		}
		tag, err := tx.Exec(ctx, sql, append(args, left)...)
		n += tag.RowsAffected()
		return err
	}
	if len(series) > 0 {
		for _, table := range []string{"metric_trend", "metric_block"} {
			if err := del(`delete from `+table+` where ctid = any(array(select x.ctid from `+table+` x where x.series_id = any($1::bigint[]) limit $2))`, series); err != nil {
				return 0, err
			}
		}
		if err := del(`delete from metric_series ms where ms.id = any(array(select x.id from metric_series x where x.id = any($1::bigint[])
				and not exists (select 1 from metric_trend t where t.series_id = x.id) and not exists (select 1 from metric_block b where b.series_id = x.id) limit $2))`, series); err != nil {
			return 0, err
		}
	}
	if len(types) > 0 {
		at := `(select * from unnest($2::uuid[], $3::text[]) as w(type, instance)) w`
		// Its values last: a round that stops short finds the property again by them.
		if err := del(`delete from property_state_trend where ctid = any(array(select x.ctid from `+at+` join property_state_trend x on x.owner_id = $1::uuid
				and x.property_type_id = w.type and x.instance = w.instance limit $4))`, service, types, instances); err != nil {
			return 0, err
		}
		if err := del(`delete from property where id = any(array(select x.id from `+at+` join property x on x.component_id = $1::uuid and x.property_type_id = w.type
				and x.instance = w.instance where x.provenance = 'observed' limit $4))`, service, types, instances); err != nil {
			return 0, err
		}
		// The rest is a row or a few a property.
		for _, table := range []string{"property_observed", "property_state_trend_dirty", "property_state_trend_end"} {
			if _, err := tx.Exec(ctx, `delete from `+table+` x using `+at+` where x.owner_id = $1::uuid and x.property_type_id = w.type and x.instance = w.instance
				and not exists (select 1 from property v where v.component_id = $1::uuid and v.property_type_id = w.type and v.instance = w.instance and v.provenance = 'observed')`,
				service, types, instances); err != nil {
				return 0, err
			}
		}
	}
	left, err := stillHeld(ctx, tx, service, things)
	if err != nil {
		return 0, err
	}
	var keys, values []string
	for r := range silent {
		if !left[r] {
			keys, values = append(keys, r.key), append(values, r.value)
		}
	}
	gone, err := forgetKeptRecords(ctx, tx, service, keys, values)
	if err != nil {
		return 0, err
	}
	return n + gone, tx.Commit(ctx)
}

// stillSilent is the records of things that are as the walk found them, asked
// under the service's row: never linked, nothing about one waiting, none
// reported since, and no row landed under one since the fence.
func stillSilent(ctx context.Context, tx pgx.Tx, service string, since keptSince, things []keptThing) (map[keptRecordAt]bool, error) {
	var keys, values, tkeys, tvalues, types, instances []string
	var series []int64
	seen := map[keptRecordAt]bool{}
	for _, t := range things {
		if !seen[t.keptRecordAt] {
			seen[t.keptRecordAt] = true
			keys, values = append(keys, t.key), append(values, t.value)
		}
		tkeys, tvalues, series, instances = append(tkeys, t.key), append(tvalues, t.value), append(series, t.series), append(instances, t.instance)
		if t.kind == "property" {
			types = append(types, t.typeID)
		} else {
			types = append(types, "")
		}
	}
	rows, err := tx.Query(ctx, `with things as materialized (select * from unnest($4::uuid[], $5::text[], $6::bigint[], $7::text[], $8::text[]) as t(key_id, value, series, type, instance))
		select k.key_id::text, k.value from unnest($2::uuid[], $3::text[]) as r(key_id, value)
		join kept_record k on k.service_id = $1::uuid and k.key_id = r.key_id and k.value = r.value
		where not k.linked
			and not exists (select 1 from service_record s where s.service_id = $1::uuid and s.key_id = k.key_id and s.value = k.value
				and (s.heard_at > k.heard_at or `+waitingRecordSQL+`))
			and not exists (select 1 from unmatched_record u where u.upstream_component_id = $1::uuid and u.key_id = k.key_id and u.value = k.value and u.last_heard_at > k.heard_at)
			and not exists (select 1 from things t join property_observed o on o.owner_id = $1::uuid and o.property_type_id = nullif(t.type, '')::uuid and o.instance = t.instance
				where t.key_id = k.key_id and t.value = k.value and o.observed_at > k.heard_at)
			and not exists (select 1 from things t cross join lateral (`+metricNewestRawSQL("t.series")+`) n
				where t.series <> 0 and t.key_id = k.key_id and t.value = k.value and n.ts > k.heard_at)`,
		service, keys, values, tkeys, tvalues, series, types, instances)
	if err != nil {
		return nil, err
	}
	out := map[keptRecordAt]bool{}
	var r keptRecordAt
	if _, err := pgx.ForEachRow(rows, []any{&r.key, &r.value}, func() error { out[r] = true; return nil }); err != nil {
		return nil, err
	}
	rows, err = tx.Query(ctx, `select x.instance from property x where x.id > $2 and x.component_id = $1::uuid
		union select x.instance from metric_series x where x.id > $3 and x.component_id = $1::uuid
		union select x.instance from event x where x.id > $4 and x.component_id = $1::uuid
		union select x.instance from log_line x where x.id > $5 and x.component_id = $1::uuid`, service, since.property, since.series, since.event, since.line)
	if err != nil {
		return nil, err
	}
	fresh, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	for _, i := range fresh {
		if key, value, ok := ParseRecordInstance(i); ok {
			delete(out, keptRecordAt{key, value})
			_, whole, _ := strings.Cut(i, ":")
			delete(out, keptRecordAt{key, whole})
		}
	}
	return out, nil
}

// stillHeld is the records of things the service still holds something under:
// a thing that was not due, or one whose rows did not all go.
func stillHeld(ctx context.Context, tx pgx.Tx, service string, things []keptThing) (map[keptRecordAt]bool, error) {
	out := map[keptRecordAt]bool{}
	var keys, values, types, instances []string
	var series []int64
	for _, t := range things {
		switch {
		case t.kind == "":
		case t.kind == "event" || t.kind == "log":
			out[t.keptRecordAt] = true
		default:
			keys, values, types, instances, series = append(keys, t.key), append(values, t.value), append(types, t.typeID), append(instances, t.instance), append(series, t.series)
		}
	}
	rows, err := tx.Query(ctx, `select distinct t.key_id, t.value from unnest($2::text[], $3::text[], $4::uuid[], $5::text[], $6::bigint[]) as t(key_id, value, type, instance, series)
		where case when t.series <> 0 then exists (select 1 from metric_series ms where ms.id = t.series)
			else exists (select 1 from property x where x.component_id = $1::uuid and x.property_type_id = t.type and x.instance = t.instance) end`,
		service, keys, values, types, instances, series)
	if err != nil {
		return nil, err
	}
	var r keptRecordAt
	_, err = pgx.ForEachRow(rows, []any{&r.key, &r.value}, func() error { out[r] = true; return nil })
	return out, err
}

// forgetKeptRecords deletes, in tx, the records of the service it holds
// nothing under any more: each one's row on the unmatched list, which keeps
// one for its own age, then its row in the match, then its note, in the order
// of Locking. A record still on the list keeps its note.
func forgetKeptRecords(ctx context.Context, tx pgx.Tx, service string, keys, values []string) (int64, error) {
	if len(keys) == 0 {
		return 0, nil
	}
	at := `(select * from unnest($2::uuid[], $3::text[]) as r(key_id, value) order by 1, 2) r`
	if _, err := tx.Exec(ctx, `delete from unmatched_record u using `+at+` where u.upstream_component_id = $1::uuid and u.key_id = r.key_id and u.value = r.value
		and u.last_heard_at < now() - $4::interval`, service, keys, values, UnmatchedMaxAge.String()); err != nil {
		return 0, err
	}
	listed := `exists (select 1 from unmatched_record u where u.upstream_component_id = $1::uuid and u.key_id = r.key_id and u.value = r.value)`
	if _, err := tx.Exec(ctx, `delete from service_record s using `+at+` where s.service_id = $1::uuid and s.key_id = r.key_id and s.value = r.value and not `+listed, service, keys, values); err != nil {
		return 0, err
	}
	tag, err := tx.Exec(ctx, `delete from kept_record k using `+at+` where k.service_id = $1::uuid and k.key_id = r.key_id and k.value = r.value and not `+listed, service, keys, values)
	return tag.RowsAffected(), err
}
