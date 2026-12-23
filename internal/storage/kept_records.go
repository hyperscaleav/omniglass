package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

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

// heldRecordsSQL is the records a service (an SQL expression) holds a row
// under, on any lane, as (key_id, whole, head): the key, the text after it,
// and that text up to its first slash. An instance does not say whether its
// slash is the record's own or starts a part of it, so either may be the
// record's value. Each lane's instances are walked, one index probe each.
func heldRecordsSQL(service string) string {
	walk := func(table string) string {
		return `with recursive w(instance) as (
				(select x.instance from ` + table + ` x where x.component_id = ` + service + ` order by x.instance limit 1)
				union all
				select n.instance from w cross join lateral (select x.instance from ` + table + ` x
					where x.component_id = ` + service + ` and x.instance > w.instance order by x.instance limit 1) n)
			select instance from w`
	}
	return `(select ` + recordKeySQL("i.instance") + ` as key_id, substr(i.instance, 38) as whole, split_part(substr(i.instance, 38), '/', 1) as head from (
			select distinct s.instance from metric_series s where s.owner_id = ` + service + ` and s.owner_kind = 'component'
			union
			(with recursive w(type, instance) as (
				(select x.property_type_id, x.instance from property x where x.component_id = ` + service + ` order by x.property_type_id, x.instance limit 1)
				union all
				select n.* from w cross join lateral (select x.property_type_id, x.instance from property x
					where x.component_id = ` + service + ` and (x.property_type_id, x.instance) > (w.type, w.instance)
					order by x.property_type_id, x.instance limit 1) n)
			select instance from w)
			union
			(` + walk("event") + `)
			union
			(` + walk("log_line") + `)) i
		where ` + recordKeySQL("i.instance") + ` is not null)`
}

// spentKeptRecordsSQL is the rows of kept_record of the service $1 that mark
// nothing any more, noted before $2, at most $3, by key: no relationship, live
// or ended, names the record, the unmatched list does not hold it, and the
// service holds no row under it.
var spentKeptRecordsSQL = `select k.key_id, k.value from kept_record k
	where k.service_id = $1::uuid and k.first_kept_at < $2 and not ` + keptRecordNamedSQL + `
		and not exists (select 1 from held h where h.key_id = k.key_id and k.value in (h.whole, h.head))
	order by k.key_id, k.value limit $3`

// keptRecordNamedSQL is whether something still names the record of a
// kept_record row k.
const keptRecordNamedSQL = `(exists (select 1 from manages_relationship r where r.upstream_component_id = k.service_id and r.key_id = k.key_id and r.value = k.value)
	or exists (select 1 from schedules_relationship r where r.upstream_component_id = k.service_id and r.key_id = k.key_id and r.value = k.value)
	or exists (select 1 from unmatched_record u where u.upstream_component_id = k.service_id and u.key_id = k.key_id and u.value = k.value))`

// PruneKeptRecords deletes up to limit rows of kept_record noted before
// before that mark nothing any more (spentKeptRecordsSQL), and returns how
// many. The table keeps a record's rows out of its service's own reads, so a
// row is needed for as long as one of those rows is there and no longer. A
// service that names its records by ids that change would otherwise grow it for
// good.
//
// It looks without a lock first, a service at a time, so a service with
// nothing to let go of is never held up.
func (p *PG) PruneKeptRecords(ctx context.Context, before time.Time, limit int) (int64, error) {
	if limit <= 0 {
		return 0, fmt.Errorf("storage: prune kept records: limit %d, want at least 1", limit)
	}
	rows, err := p.pool.Query(ctx, `select distinct k.service_id::text from kept_record k
		where k.first_kept_at < $1 and not `+keptRecordNamedSQL+` order by 1`, before)
	if err != nil {
		return 0, fmt.Errorf("storage: prune kept records: %w", err)
	}
	services, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, fmt.Errorf("storage: prune kept records: %w", err)
	}
	var total int64
	for _, service := range services {
		left := int64(limit) - total
		if left <= 0 {
			break
		}
		var spent bool
		if err := p.pool.QueryRow(ctx, `with held as materialized `+heldRecordsSQL("$1::uuid")+`
			select exists (`+spentKeptRecordsSQL+`)`, service, before, 1).Scan(&spent); err != nil {
			return total, fmt.Errorf("storage: prune the kept records of %s: %w", service, err)
		}
		if !spent {
			continue
		}
		n, err := p.pruneServiceKeptRecords(ctx, service, before, left)
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

// pruneServiceKeptRecords is one service's part of PruneKeptRecords. It holds
// the service's row FOR UPDATE and looks again: a landing holds that row FOR
// KEY SHARE from before it finds a record already noted until its rows commit,
// so none is between the two here (Locking). A service too busy to hold
// within two seconds is left for the next pass.
func (p *PG) pruneServiceKeptRecords(ctx context.Context, service string, before time.Time, limit int64) (int64, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("storage: begin prune kept records: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `set local lock_timeout = '2s'`); err != nil {
		return 0, fmt.Errorf("storage: prune kept records: %w", err)
	}
	if _, err := tx.Exec(ctx, `select 1 from component where id = $1::uuid for update`, service); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
			return 0, nil
		}
		return 0, fmt.Errorf("storage: hold %s to prune its kept records: %w", service, err)
	}
	tag, err := tx.Exec(ctx, `with held as materialized `+heldRecordsSQL("$1::uuid")+`
		delete from kept_record d using (`+spentKeptRecordsSQL+`) s
		where d.service_id = $1::uuid and d.key_id = s.key_id and d.value = s.value`, service, before, limit)
	if err != nil {
		return 0, fmt.Errorf("storage: prune the kept records of %s: %w", service, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("storage: commit prune kept records: %w", err)
	}
	return tag.RowsAffected(), nil
}
