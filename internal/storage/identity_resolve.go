package storage

import (
	"context"
	"fmt"
)

// The fan-out's read (#1282, ADR-1282 point 5): every identity one batch
// names, resolved against its observing component's bindings in one statement. It runs
// in the ingest's system mode, as the rest of ingest does: the binding is
// the fence, checked when it was written (both ends' update), and the
// gateway re-reads it as the fan-out writer lands each row.

// IdentityKey is one identity a sample names: its match key and value.
type IdentityKey struct {
	Key   string
	Value string
}

// IdentityOwner is the owner a route names, by kind and id.
type IdentityOwner struct {
	Kind string
	ID   string
	// RelationshipID is the observation relationship that routes the
	// identity (#3632), the row the batch's last-reported stamp lands on;
	// empty when an identity binding routes it.
	RelationshipID string
}

// identityRoutesSQL is every live route an identity an observing component reports takes
// to its owner, from both stores in one relation (#3632): the identity
// bindings, and the observation relationships not ended, whose upstream is
// the observing component, whose key and value are the identity and whose downstream is
// the owner. Every read that routes a value or fences a fanned row reads this
// in its one statement, never one store alone. Columns: observed_by_id,
// property_type_id, value, owner_kind, component_id, system_id and
// relationship_id (null for a binding). An identity is in one store or the
// other, never both: each store's write refuses an identity the other holds,
// under the same identity lock.
const identityRoutesSQL = `(select observed_by_id, property_type_id, value, owner_kind, component_id, system_id, null::uuid as relationship_id
		from identity_binding
	union all
	select upstream_component_id, key_id, value,
		case when downstream_system_id is not null then 'system' else 'component' end,
		downstream_component_id, downstream_system_id, id
		from observation_relationship where ended_at is null)`

// IdentityResolution is one batch's identities resolved on one observing component:
// the observing component's name (a fanned sample names it in source) and the owner of
// each identity bound; an identity absent from Owners is unbound.
type IdentityResolution struct {
	ObservedByName string
	Owners         map[IdentityKey]IdentityOwner
}

// ResolveIdentityBindings resolves, in one read, the identities named on each
// observing component (by its id) against that observing component's routes alone (its identity
// bindings and its live observation relationships, #3632): an outpost's tick
// names an observing component per task group (#1582), a push names one. The result holds
// a resolution per observing component that exists; an observing component that is no uuid, or no
// longer exists, is absent and binds nothing.
func (p *PG) ResolveIdentityBindings(ctx context.Context, ids map[string][]IdentityKey) (map[string]*IdentityResolution, error) {
	var observers, on, keys, values []string
	for c, cids := range ids {
		if !isUUID(c) || len(cids) == 0 {
			continue
		}
		observers = append(observers, c)
		for _, id := range cids {
			on, keys, values = append(on, c), append(keys, id.Key), append(values, id.Value)
		}
	}
	if len(observers) == 0 {
		return nil, nil
	}
	rows, err := p.pool.Query(ctx, `
		select c.id::text, c.name, b.k, b.v, b.owner_kind, b.owner, b.rel
		from component c
		left join lateral (
			select t.name as k, ib.value as v, ib.owner_kind, coalesce(ib.component_id, ib.system_id)::text as owner,
				ib.relationship_id::text as rel
			from `+identityRoutesSQL+` ib
			join property_type t on t.id = ib.property_type_id
			join unnest($2::uuid[], $3::text[], $4::text[]) as u(c, k, v) on u.c = c.id and u.k = t.name and u.v = ib.value
			where ib.observed_by_id = c.id) b on true
		where c.id = any($1::uuid[])`, observers, on, keys, values)
	if err != nil {
		return nil, fmt.Errorf("storage: resolve identity bindings: %w", err)
	}
	defer rows.Close()
	out := make(map[string]*IdentityResolution, len(observers))
	for rows.Next() {
		var id, name string
		var k, v, kind, owner, rel *string
		if err := rows.Scan(&id, &name, &k, &v, &kind, &owner, &rel); err != nil {
			return nil, fmt.Errorf("storage: resolve identity bindings: %w", err)
		}
		res := out[id]
		if res == nil {
			res = &IdentityResolution{ObservedByName: name, Owners: map[IdentityKey]IdentityOwner{}}
			out[id] = res
		}
		if k != nil {
			o := IdentityOwner{Kind: *kind, ID: *owner}
			if rel != nil {
				o.RelationshipID = *rel
			}
			res.Owners[IdentityKey{Key: *k, Value: *v}] = o
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: resolve identity bindings: %w", err)
	}
	rows.Close()
	// Each observation relationship whose record the batch named is stamped
	// as last reported now (absorbing #3607's last-named stamp), by the
	// coalesced stamp an endpoint's last-seen time uses: one statement per
	// batch, a write per relationship at most every few seconds.
	var reported []string
	for _, res := range out {
		for _, o := range res.Owners {
			if o.RelationshipID != "" {
				reported = append(reported, o.RelationshipID)
			}
		}
	}
	if err := observationLive.stamp(ctx, p.pool, reported, liveStampEvery); err != nil {
		return nil, fmt.Errorf("storage: stamp the records reported: %w", err)
	}
	return out, nil
}

// observationLive is an observation relationship's coalesced last-reported
// stamp. A relationship can be purged while the batch that named its record
// is in flight, so first sight checks the relationship row still exists.
var observationLive = liveStamp{table: "observation_relationship_live", key: "relationship_id", at: "last_reported_at", owner: "observation_relationship"}
