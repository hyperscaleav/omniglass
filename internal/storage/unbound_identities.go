package storage

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/jackc/pgx/v5"
)

// The observing component's inbox of unplaced identities (#1282, ADR-1282 point 7). A
// fanned sample naming an identity its observing component has no binding for lands on
// no owner: the ingest aggregates what it heard per observing component, match key and
// value, and the batch upserts it here in its own transaction, under its
// receipt, so a redelivery counts nothing twice. The inbox is bounded per
// observing component (the least recently heard evicted) and aged out, the shape of the
// unclaimed-source inbox (ADR-1024 decision 10).

// UnboundBound and UnboundMaxAge bound the inbox per observing component.
const (
	UnboundBound  = 1024
	UnboundMaxAge = 7 * 24 * time.Hour
)

// UnboundIdentityWrite is what one batch heard of one identity its observing component
// has no binding for: how many samples named it, first and last, and the
// keys they carried.
type UnboundIdentityWrite struct {
	ObservedByID string
	Key          string
	Value        string
	Count        int64
	FirstAt      time.Time
	LastAt       time.Time
	Keys         []string
}

// UnboundIdentity is one row of an observing component's inbox. Keys are the metric,
// property and event type names its samples carried, each held by its type's
// id and rendered by its current name.
type UnboundIdentity struct {
	Key          string
	Value        string
	Count        int64
	FirstHeardAt time.Time
	LastHeardAt  time.Time
	Keys         []string
}

// writeUnboundIdentities upserts a batch's unplaced identities (one statement
// for every row), then holds each observing component it touched to the bound and lets go
// of its aged rows. A key no property type holds any longer is skipped by the
// join: the inbox names only a key a binding could name.
func writeUnboundIdentities(ctx context.Context, tx pgx.Tx, us []UnboundIdentityWrite) error {
	observers := []string{}
	ids, keys, values, firsts, lasts := make([]string, 0, len(us)), make([]string, 0, len(us)), make([]string, 0, len(us)), make([]time.Time, 0, len(us)), make([]time.Time, 0, len(us))
	counts, carried := make([]int64, 0, len(us)), make([]string, 0, len(us))
	for _, u := range us {
		if !slices.Contains(observers, u.ObservedByID) {
			observers = append(observers, u.ObservedByID)
		}
		ks := slices.Clone(u.Keys)
		slices.Sort(ks)
		ids, keys, values = append(ids, u.ObservedByID), append(keys, u.Key), append(values, u.Value)
		firsts, lasts, counts = append(firsts, u.FirstAt), append(lasts, u.LastAt), append(counts, u.Count)
		carried = append(carried, pgTextArray(slices.Compact(ks)))
	}
	if _, err := tx.Exec(ctx, `
		insert into unbound_identity (observed_by_id, property_type_id, value, heard_count, first_heard_at, last_heard_at, carried_type_ids)
		select u.observed_by::uuid, t.id, u.value, u.n, u.first_at, u.last_at, array(
			select coalesce(mt.id, pt.id, et.id) from unnest(u.keys::text[]) as k(name)
			left join metric_type_in_effect() mt on mt.name = k.name
			left join property_type_in_effect() pt on pt.name = k.name
			left join event_type_in_effect() et on et.name = k.name
			where coalesce(mt.id, pt.id, et.id) is not null)
		from unnest($1::text[], $2::text[], $3::text[], $4::bigint[], $5::timestamptz[], $6::timestamptz[], $7::text[])
			as u(observed_by, key, value, n, first_at, last_at, keys)
		join property_type_in_effect() t on t.name = u.key
		where not exists (select 1 from `+identityRoutesSQL+` b
			where b.observed_by_id = u.observed_by::uuid and b.property_type_id = t.id and b.value = u.value)
		on conflict (observed_by_id, property_type_id, value) do update set
			heard_count = unbound_identity.heard_count + excluded.heard_count,
			first_heard_at = least(unbound_identity.first_heard_at, excluded.first_heard_at),
			last_heard_at = greatest(unbound_identity.last_heard_at, excluded.last_heard_at),
			carried_type_ids = (select coalesce(array_agg(distinct k), '{}') from unnest(unbound_identity.carried_type_ids || excluded.carried_type_ids) k)`,
		ids, keys, values, counts, firsts, lasts, carried); err != nil {
		return fmt.Errorf("storage: record unbound identities: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		delete from unbound_identity u using (
			select observed_by_id, property_type_id, value, row_number() over (partition by observed_by_id order by last_heard_at desc, value) as n
			from unbound_identity where observed_by_id = any($1::uuid[])) r
		where u.observed_by_id = r.observed_by_id and u.property_type_id = r.property_type_id and u.value = r.value
			and (r.n > $2 or u.last_heard_at < now() - $3::interval)`,
		observers, UnboundBound, UnboundMaxAge.String()); err != nil {
		return fmt.Errorf("storage: bound unbound identities: %w", err)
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

// ListUnboundIdentities reads an observing component's inbox, most recently heard first,
// within its age. The observing component resolves inside read (component:read), so one
// outside it is the non-disclosing ErrComponentNotFound: the inbox discloses
// only what that observing component heard.
func (p *PG) ListUnboundIdentities(ctx context.Context, observerRef string, read scope.Set) ([]UnboundIdentity, error) {
	c, err := scopedByNameInScope(ctx, p.pool, componentConfig, observerRef, "component", read)
	if err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, `
		select t.name, u.value, u.heard_count, u.first_heard_at, u.last_heard_at,
			array(select coalesce(mt.name, pt.name, et.name) from unnest(u.carried_type_ids) as k(id)
				left join metric_type mt on mt.id = k.id
				left join property_type pt on pt.id = k.id
				left join event_type et on et.id = k.id
				where coalesce(mt.name, pt.name, et.name) is not null
				order by 1)
		from unbound_identity u join property_type t on t.id = u.property_type_id
		where u.observed_by_id = $1 and u.last_heard_at >= now() - $2::interval
		order by u.last_heard_at desc, t.name, u.value`, c.ID, UnboundMaxAge.String())
	if err != nil {
		return nil, fmt.Errorf("storage: list unbound identities: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (UnboundIdentity, error) {
		var u UnboundIdentity
		err := r.Scan(&u.Key, &u.Value, &u.Count, &u.FirstHeardAt, &u.LastHeardAt, &u.Keys)
		return u, err
	})
}
