package storage

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/jackc/pgx/v5"
)

// The fields drivers match records by (#3760). match_key holds the property
// types some driver's match line reads, so a landing keeps the values of
// those and no others, and the values a component or system already had are
// read once, when a field is first compared.

// matchDriver is one driver with match lines.
type matchDriver struct {
	id   string
	spec *driver.Spec
}

// matchDrivers reads every driver with match lines. One whose spec does not
// parse matches nothing, and says so in the log.
func matchDrivers(ctx context.Context, q querier) ([]matchDriver, error) {
	rows, err := q.Query(ctx, `select id::text, name, spec from driver where spec @? '$.provides[*].match[*]' order by id`)
	if err != nil {
		return nil, fmt.Errorf("storage: read the drivers that match records: %w", err)
	}
	defer rows.Close()
	var out []matchDriver
	for rows.Next() {
		var id, name string
		var raw []byte
		if err := rows.Scan(&id, &name, &raw); err != nil {
			return nil, fmt.Errorf("storage: read the drivers that match records: %w", err)
		}
		sp, err := driver.Parse(raw)
		if err != nil {
			slog.Warn("a driver's match lines do not parse, so it matches nothing", "facility", "match", "driver", name, "error", err.Error())
			continue
		}
		out = append(out, matchDriver{id: id, spec: sp})
	}
	return out, rows.Err()
}

// syncMatchKeys makes match_key exactly the fields some driver's match line
// reads, in the transaction that saved a driver, and reads the current values
// of each one new to it. A value landing at the same moment may be missed, so
// the matching pass reads them once more (refillMatchValues).
func syncMatchKeys(ctx context.Context, tx pgx.Tx) error {
	if err := lockAdvisory(ctx, tx, "match-key"); err != nil {
		return err
	}
	drivers, err := matchDrivers(ctx, tx)
	if err != nil {
		return err
	}
	names := []string{}
	for _, d := range drivers {
		keys, err := d.spec.MatchKeys()
		if err != nil {
			return err
		}
		names = append(names, keys...)
	}
	if _, err := tx.Exec(ctx, `delete from match_key where id <> all(select id from property_type_in_effect() where name = any($1::text[]))`, names); err != nil {
		return fmt.Errorf("storage: let go of the fields nothing compares: %w", err)
	}
	if len(names) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `insert into match_key (id) select id from property_type_in_effect() where name = any($1::text[])
		on conflict (id) do nothing returning id::text`, names)
	if err != nil {
		return fmt.Errorf("storage: keep the fields drivers compare: %w", err)
	}
	added, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("storage: keep the fields drivers compare: %w", err)
	}
	return fillMatchValues(ctx, tx, added)
}

// fillMatchValues reads the current value of each key on every component and
// system that has one, as match_value_keep would have kept it: a value that
// takes another's place takes no polled mark with it.
func fillMatchValues(ctx context.Context, tx pgx.Tx, keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `
		insert into match_value as v (component_id, system_id, key_id, declared, value, seen_ts, declared_by)
		select distinct on (coalesce(p.component_id, p.system_id), p.property_type_id, p.provenance)
			p.component_id, p.system_id, p.property_type_id, p.provenance = 'declared',
			case when char_length(p.value #>> '{}') between 1 and 256 then p.value #>> '{}' end, least(p.ts, now()), p.declared_by
		from property p
		where p.property_type_id = any($1::uuid[]) and p.owner_kind in ('component', 'system') and p.instance = ''
			and p.upstream_component_id is null and p.provenance in ('observed', 'declared')
		order by coalesce(p.component_id, p.system_id), p.property_type_id, p.provenance, p.ts desc, p.id desc
		on conflict (owner_id, key_id, declared) do update set value = excluded.value, seen_ts = excluded.seen_ts, declared_by = excluded.declared_by,
				polled = v.polled and v.value is not distinct from excluded.value
			where excluded.seen_ts >= v.seen_ts
				and (v.value is distinct from excluded.value or v.declared_by is distinct from excluded.declared_by)`, keys); err != nil {
		return fmt.Errorf("storage: read the values drivers compare: %w", err)
	}
	return nil
}

// refillMatchValues reads the values of a newly compared field a second time,
// once nothing that was landing while its driver was saved can still be.
func refillMatchValues(ctx context.Context, tx pgx.Tx) error {
	rows, err := tx.Query(ctx, `update match_key set refilled = true where not refilled and added_at < now() - interval '30 seconds' returning id::text`)
	if err != nil {
		return fmt.Errorf("storage: the fields compared since a moment ago: %w", err)
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("storage: the fields compared since a moment ago: %w", err)
	}
	return fillMatchValues(ctx, tx, keys)
}

// comparedFieldsSQL is the fields a landing keeps with each record: every
// field a driver compares and, when there is any, the make and model a person
// reads to tell what the thing is.
const comparedFieldsSQL = `select t.name from match_key k join property_type t on t.id = k.id
	union select label.key from (values ('manufacturer'), ('model-number')) label(key) where exists (select 1 from match_key)`

// ComparedRecordFields is the names of the fields a landing keeps with each
// record a service reports, read for the consumer to keep beside its catalog.
func (p *PG) ComparedRecordFields(ctx context.Context) (map[string]bool, error) {
	rows, err := p.pool.Query(ctx, comparedFieldsSQL)
	if err != nil {
		return nil, fmt.Errorf("storage: the fields records are compared by: %w", err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("storage: the fields records are compared by: %w", err)
	}
	out := make(map[string]bool, len(names))
	for _, n := range names {
		out[n] = true
	}
	return out, nil
}
