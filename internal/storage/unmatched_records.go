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
// ServiceRecordAgeBatch is the most aged records one landing lets go of, so
// it never holds a long lock; the next landing takes the rest.
const (
	UnmatchedBound        = 1024
	UnmatchedMaxAge       = 7 * 24 * time.Hour
	ServiceRecordAgeBatch = 1000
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
	// DownstreamKind is what the service's driver says the record is about,
	// component or system. Empty when it does not say.
	DownstreamKind string
	Count          int64
	FirstHeardAt   time.Time
	LastHeardAt    time.Time
	Keys           []string
	// Says is what the service says of the thing, its make and model first,
	// beside the ID: a person cannot tell what it is by the ID alone (#3760).
	Says []RecordField
	// Match is why the driver's match did not link it. Nil when the driver has
	// no match lines for the key, or the pass has not looked yet.
	Match *MatchFinding
	// Values is the latest value of each metric and property it sent, with no
	// history: what a person reads to tell what it is and how it is doing
	// before it links.
	Values []RecordReading
}

// RecordReading is the latest value of one metric or property a record sent,
// as text, with its type's label and, for a metric, its unit.
type RecordReading struct {
	Key   string
	Label string
	// Kind is metric or property.
	Kind  string
	Value string
	Unit  string
	// LastObservedAt is when it was last heard, to within a minute.
	LastObservedAt time.Time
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
		-- In the order the matching pass takes them (#3760).
		order by 1, 2, 3
		on conflict (upstream_component_id, key_id, value) do update set
			heard_count = unmatched_record.heard_count + excluded.heard_count,
			first_heard_at = least(unmatched_record.first_heard_at, excluded.first_heard_at),
			last_heard_at = greatest(unmatched_record.last_heard_at, excluded.last_heard_at),
			carried_type_ids = (select coalesce(array_agg(distinct k), '{}') from unnest(unmatched_record.carried_type_ids || excluded.carried_type_ids) k)`,
		ids, keys, values, counts, firsts, lasts, carried); err != nil {
		return fmt.Errorf("storage: record unmatched records: %w", err)
	}
	// A record let go of for the bound keeps what the match compares, so it is
	// still matched, and lets go of the values kept for a person to read. One
	// not heard for the whole age goes, unless it is linked (#3760).
	if _, err := tx.Exec(ctx, `
		with doomed as (
			select u.upstream_component_id, u.key_id, u.value, u.last_heard_at < now() - $3::interval as aged from unmatched_record u join (
				select upstream_component_id, key_id, value, row_number() over (partition by upstream_component_id order by last_heard_at desc, value) as n
				from unmatched_record where upstream_component_id = any($1::uuid[])) r
			on u.upstream_component_id = r.upstream_component_id and u.key_id = r.key_id and u.value = r.value
			where r.n > $2 or u.last_heard_at < now() - $3::interval
			order by u.upstream_component_id, u.key_id, u.value
			for update of u
		), gone as (
			delete from unmatched_record u using doomed d
			where u.upstream_component_id = d.upstream_component_id and u.key_id = d.key_id and u.value = d.value
			returning u.upstream_component_id, u.key_id, u.value, d.aged
		), unread as (
			delete from service_record_field f using gone g
			where f.service_id = g.upstream_component_id and f.key_id = g.key_id and f.value = g.value and not f.compared and not g.aged
		)
		delete from service_record s using gone g
		where g.aged and s.service_id = g.upstream_component_id and s.key_id = g.key_id and s.value = g.value and not s.has_values
			and not exists (select 1 from manages_relationship r where r.upstream_component_id = s.service_id
				and r.key_id = s.key_id and r.value = s.value and r.ended_at is null)`,
		managers, UnmatchedBound, UnmatchedMaxAge.String()); err != nil {
		return fmt.Errorf("storage: hold the unmatched records to their bound: %w", err)
	}
	// A record past the list is still kept for the match, so it ages out on
	// its own: one not heard for the list's age goes, with its fields, unless
	// it keeps values or a link ever named it (PruneRecords has those), or the
	// list says it was heard. At most ServiceRecordAgeBatch go at once, locked in
	// the order the pass locks them, passing over any the pass holds.
	if _, err := tx.Exec(ctx, `
		with aged as (
			select s.service_id, s.key_id, s.value from service_record s
			where s.service_id = any($1::uuid[]) and s.heard_at < now() - $2::interval and not s.was_linked and not s.has_values
				and not exists (select 1 from manages_relationship r where r.upstream_component_id = s.service_id
					and r.key_id = s.key_id and r.value = s.value and r.ended_at is null)
				-- One this batch or a recent one heard is on the list, and not
				-- yet marked heard: it stays.
				and not exists (select 1 from unmatched_record m where m.upstream_component_id = s.service_id
					and m.key_id = s.key_id and m.value = s.value and m.last_heard_at >= now() - $2::interval)
			order by s.service_id, s.key_id, s.value
			limit $3
			for update of s skip locked
		)
		delete from service_record s using aged a
		where s.service_id = a.service_id and s.key_id = a.key_id and s.value = a.value`,
		managers, UnmatchedMaxAge.String(), ServiceRecordAgeBatch); err != nil {
		return fmt.Errorf("storage: let go of records not heard for a while: %w", err)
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
// ErrComponentNotFound: the list discloses only what that service heard, and
// of what its records matched only the components in read and the systems in
// systemRead. A
// record a live relationship names is left out: a batch already on its way
// when the relationship was made can still have left one.
func (p *PG) ListUnmatchedRecords(ctx context.Context, serviceRef string, read, systemRead scope.Set) ([]UnmatchedRecord, error) {
	c, err := scopedByNameInScope(ctx, p.pool, componentConfig, serviceRef, "component", read)
	if err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, `
		with `+recordKeysSQL+`
		select t.name, u.value, coalesce(t.type, '`+relationship.TypeManages+`'), coalesce(t.kind, ''), u.heard_count, u.first_heard_at, u.last_heard_at,
			array(select coalesce(mt.name, pt.name, et.name) from unnest(u.carried_type_ids) as k(id)
				left join metric_type mt on mt.id = k.id
				left join property_type pt on pt.id = k.id
				left join event_type et on et.id = k.id
				where coalesce(mt.name, pt.name, et.name) is not null
				order by 1),
			array(select array[coalesce(mt.name, pt.name), coalesce(mt.label, pt.label), case when mt.id is null then 'property' else 'metric' end,
					f.said_value, coalesce(mt.unit, ''), to_char(f.said_at at time zone 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"')]
				from service_record_field f
				left join metric_type mt on mt.id = f.metric_type_id
				left join property_type pt on pt.id = f.property_type_id
				where f.service_id = u.upstream_component_id and f.key_id = u.key_id and f.value = u.value
				order by coalesce(mt.name, pt.name), mt.id is null)
		from unmatched_record u join record_key t on t.id = u.key_id
		where u.upstream_component_id = $1 and u.last_heard_at >= now() - $2::interval
			and not exists (select 1 from `+recordRows+` r
				where r.upstream_component_id = u.upstream_component_id and r.key_id = u.key_id and r.value = u.value and r.ended_at is null)
		order by u.last_heard_at desc, t.name, u.value`, c.ID, UnmatchedMaxAge.String())
	if err != nil {
		return nil, fmt.Errorf("storage: list unmatched records: %w", err)
	}
	us, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (UnmatchedRecord, error) {
		var u UnmatchedRecord
		var values [][]string
		err := r.Scan(&u.Key, &u.Value, &u.RelationshipType, &u.DownstreamKind, &u.Count, &u.FirstHeardAt, &u.LastHeardAt, &u.Keys, &values)
		for _, v := range values {
			at, perr := time.Parse(time.RFC3339Nano, v[5])
			if perr != nil {
				return u, fmt.Errorf("storage: read when a value was heard: %w", perr)
			}
			u.Values = append(u.Values, RecordReading{Key: v[0], Label: v[1], Kind: v[2], Value: v[3], Unit: v[4], LastObservedAt: at})
		}
		return u, err
	})
	if err != nil {
		return nil, fmt.Errorf("storage: list unmatched records: %w", err)
	}
	if err := fillUnmatchedFindings(ctx, p.pool, c.ID, us, read, systemRead); err != nil {
		return nil, err
	}
	return us, nil
}

// recordKeysSQL is each key service $1 has unmatched records of, with what the service's
// driver provides for it: the relationship type, and the kind of thing it is for. Both
// are null when the driver names none. The driver is that of the service's product, which
// a pushing service has, or of any of its endpoints, which a polled one has. A service has
// a key or two and up to a thousand records, so a driver is read for a key, not a record.
const recordKeysSQL = `record_key as materialized (
		select t.id, t.name, provides.type, provides.kind
		from (select distinct key_id from unmatched_record where upstream_component_id = $1) k
		join property_type t on t.id = k.key_id
		left join lateral (
			select pv->>'type' as type, pv->>'for' as kind from driver d
			cross join jsonb_array_elements(case when jsonb_typeof(d.spec->'provides') = 'array' then d.spec->'provides' else '[]'::jsonb end) pv
			where (d.id = (select p.driver_id from component c join product p on p.id = c.product_id where c.id = $1)
				or d.id in (select e.driver_id from endpoint e where e.component = $1))
			  and pv->'record_key'->>'key' = t.name
			order by pv->>'type' limit 1) provides on true)`
