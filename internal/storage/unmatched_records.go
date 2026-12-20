package storage

import (
	"context"
	"fmt"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"slices"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// A service's unmatched records (#1282, ADR-1282 point 7, #3633). A sample
// naming a record no manages relationship names lands on no system and no
// component: the ingest counts what it heard per service, key and value, and
// the batch adds it here in its own transaction, under its receipt, so a
// redelivery counts nothing twice. The list is bounded per service (the least
// recently heard go first) and aged out, as the unclaimed sources are
// (ADR-1024 decision 10).

// UnmatchedBound and UnmatchedMaxAge bound the unmatched records per service.
const (
	UnmatchedBound  = 1024
	UnmatchedMaxAge = 7 * 24 * time.Hour
)

// UnmatchedRecordWrite is what one batch heard of one record no relationship
// names: how many samples named it, first and last, and the keys they
// carried.
type UnmatchedRecordWrite struct {
	ManagedByID string
	Key         string
	Value       string
	Count       int64
	FirstAt     time.Time
	LastAt      time.Time
	Keys        []string
}

// UnmatchedRecord is one of a service's unmatched records. Keys are the
// metric, property and event type names its samples carried, each held by its
// type's id and shown by its current name.
type UnmatchedRecord struct {
	Key   string
	Value string
	// RelationshipType is the type that would match the record: the one the
	// service's driver provides for its key, else manages.
	RelationshipType string
	Count            int64
	FirstHeardAt     time.Time
	LastHeardAt      time.Time
	Keys             []string
}

// writeUnmatchedRecords adds a batch's unmatched records (one statement for
// every row), then holds each service it touched to the bound and lets go of
// its aged rows. A key no property type holds any longer is skipped by the
// join: the list names only a key a relationship could name.
func writeUnmatchedRecords(ctx context.Context, tx pgx.Tx, us []UnmatchedRecordWrite) error {
	// Postgres prices the insert below (its join on the types in effect) far
	// above what it costs and, with JIT on, compiles it on every landing: about
	// 100 ms of a 250 ms statement at 5,000 records (#3760).
	if err := noJIT(ctx, tx); err != nil {
		return err
	}
	managers := []string{}
	ids, keys, values, firsts, lasts := make([]string, 0, len(us)), make([]string, 0, len(us)), make([]string, 0, len(us)), make([]time.Time, 0, len(us)), make([]time.Time, 0, len(us))
	counts, carried := make([]int64, 0, len(us)), make([]string, 0, len(us))
	for _, u := range us {
		if !slices.Contains(managers, u.ManagedByID) {
			managers = append(managers, u.ManagedByID)
		}
		ks := slices.Clone(u.Keys)
		slices.Sort(ks)
		ids, keys, values = append(ids, u.ManagedByID), append(keys, u.Key), append(values, u.Value)
		firsts, lasts, counts = append(firsts, u.FirstAt), append(lasts, u.LastAt), append(counts, u.Count)
		carried = append(carried, pgTextArray(slices.Compact(ks)))
	}
	if _, err := tx.Exec(ctx, `
		insert into unmatched_record (upstream_component_id, key_id, value, heard_count, first_heard_at, last_heard_at, carried_type_ids)
		select u.upstream::uuid, t.id, u.value, u.n, u.first_at, u.last_at, array(
			select coalesce(mt.id, pt.id, et.id) from unnest(u.keys::text[]) as k(name)
			left join metric_type_in_effect() mt on mt.name = k.name
			left join property_type_in_effect() pt on pt.name = k.name
			left join event_type_in_effect() et on et.name = k.name
			where coalesce(mt.id, pt.id, et.id) is not null)
		from unnest($1::text[], $2::text[], $3::text[], $4::bigint[], $5::timestamptz[], $6::timestamptz[], $7::text[])
			as u(upstream, key, value, n, first_at, last_at, keys)
		join property_type_in_effect() t on t.name = u.key
		on conflict (upstream_component_id, key_id, value) do update set
			heard_count = unmatched_record.heard_count + excluded.heard_count,
			first_heard_at = least(unmatched_record.first_heard_at, excluded.first_heard_at),
			last_heard_at = greatest(unmatched_record.last_heard_at, excluded.last_heard_at),
			carried_type_ids = (select coalesce(array_agg(distinct k), '{}') from unnest(unmatched_record.carried_type_ids || excluded.carried_type_ids) k)`,
		ids, keys, values, counts, firsts, lasts, carried); err != nil {
		return fmt.Errorf("storage: record unmatched records: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		delete from unmatched_record u using (
			select upstream_component_id, key_id, value, row_number() over (partition by upstream_component_id order by last_heard_at desc, value) as n
			from unmatched_record where upstream_component_id = any($1::uuid[])) r
		where u.upstream_component_id = r.upstream_component_id and u.key_id = r.key_id and u.value = r.value
			and (r.n > $2 or u.last_heard_at < now() - $3::interval)`,
		managers, UnmatchedBound, UnmatchedMaxAge.String()); err != nil {
		return fmt.Errorf("storage: hold the unmatched records to their bound: %w", err)
	}
	return nil
}

// pgTextArray renders a list as a Postgres text array literal, each element
// quoted, so a batch's rows ride one array of arrays-as-text.
func pgTextArray(xs []string) string {
	out := []byte{'{'}
	for i, x := range xs {
		if i > 0 {
			out = append(out, ',')
		}
		out = append(out, '"')
		for _, r := range []byte(x) {
			if r == '"' || r == '\\' {
				out = append(out, '\\')
			}
			out = append(out, r)
		}
		out = append(out, '"')
	}
	return string(append(out, '}'))
}

// ListUnmatchedRecords reads a service's unmatched records, most recently
// heard first, within their age. The service resolves inside read
// (component:read), so one outside it is the non-disclosing
// ErrComponentNotFound: the list discloses only what that service heard. A
// record a live relationship names is left out: a batch already on its way
// when the relationship was made can still have left one.
func (p *PG) ListUnmatchedRecords(ctx context.Context, observerRef string, read scope.Set) ([]UnmatchedRecord, error) {
	c, err := scopedByNameInScope(ctx, p.pool, componentConfig, observerRef, "component", read)
	if err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, `
		select t.name, u.value, coalesce(`+recordTypeSQL("u.upstream_component_id", "t.name")+`, '`+relationship.TypeManages+`'), u.heard_count, u.first_heard_at, u.last_heard_at,
			array(select coalesce(mt.name, pt.name, et.name) from unnest(u.carried_type_ids) as k(id)
				left join metric_type mt on mt.id = k.id
				left join property_type pt on pt.id = k.id
				left join event_type et on et.id = k.id
				where coalesce(mt.name, pt.name, et.name) is not null
				order by 1)
		from unmatched_record u join property_type t on t.id = u.key_id
		where u.upstream_component_id = $1 and u.last_heard_at >= now() - $2::interval
			and not exists (select 1 from `+recordRows+` r
				where r.upstream_component_id = u.upstream_component_id and r.key_id = u.key_id and r.value = u.value and r.ended_at is null)
		order by u.last_heard_at desc, t.name, u.value`, c.ID, UnmatchedMaxAge.String())
	if err != nil {
		return nil, fmt.Errorf("storage: list unmatched records: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (UnmatchedRecord, error) {
		var u UnmatchedRecord
		err := r.Scan(&u.Key, &u.Value, &u.RelationshipType, &u.Count, &u.FirstHeardAt, &u.LastHeardAt, &u.Keys)
		return u, err
	})
}

// recordTypeSQL is the relationship type a service's driver provides for a
// record key (each an SQL expression), or null when it names none: the driver
// of the service's product, which a pushing service has, or of any of its
// endpoints, which a polled one has.
func recordTypeSQL(service, key string) string {
	return `(select pv->>'type' from driver d
		cross join jsonb_array_elements(case when jsonb_typeof(d.spec->'provides') = 'array' then d.spec->'provides' else '[]'::jsonb end) pv
		where (d.id = (select p.driver_id from component c join product p on p.id = c.product_id where c.id = ` + service + `)
			or d.id in (select e.driver_id from endpoint e where e.component = ` + service + `))
		  and pv->'record_key'->>'key' = ` + key + `
		order by pv->>'type' limit 1)`
}
