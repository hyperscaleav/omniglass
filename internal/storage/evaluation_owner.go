package storage

import (
	"context"
	"fmt"
	"hash/fnv"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// Evaluation ownership (#3218 decision 26, #3311). Every rule evaluation is
// owned by exactly one owner key, and one replica holds a key: a system's
// rules (its event rules and its calc rules) by the system's key; a
// component's calc rules by its primary system's key, else its location's,
// else the fleet's, so every component has an owner. The evaluators ask the
// one EvaluationOwner of the process whether they hold an owner's key
// (ownsOwner, which resolves the key with ownerKeyOf) or, for a claim made in
// SQL, filter on the keys it holds (heldKeys over ownerKeySQL), never reading
// the key any other way. Today soleOwner holds every key; the placement that
// hands keys to replicas is #3269.

// Owner key kinds.
const (
	OwnerKeySystem   = "system"
	OwnerKeyLocation = "location"
	OwnerKeyFleet    = "fleet"
)

// OwnerKey is what one replica owns the rule evaluation of: a system, a
// location, or the fleet (whose ID is empty).
type OwnerKey struct {
	Kind, ID string
}

// SystemKey is a system's owner key.
func SystemKey(id string) OwnerKey { return OwnerKey{Kind: OwnerKeySystem, ID: id} }

// LocationKey is a location's owner key.
func LocationKey(id string) OwnerKey { return OwnerKey{Kind: OwnerKeyLocation, ID: id} }

// FleetKey is the fleet's owner key.
func FleetKey() OwnerKey { return OwnerKey{Kind: OwnerKeyFleet} }

// String is the key as ownerKeySQL renders it: kind:id, or fleet.
func (k OwnerKey) String() string {
	if k.Kind == OwnerKeyFleet {
		return OwnerKeyFleet
	}
	return k.Kind + ":" + k.ID
}

// parseOwnerKey reads a key ownerKeySQL rendered.
func parseOwnerKey(s string) (OwnerKey, error) {
	if s == OwnerKeyFleet {
		return FleetKey(), nil
	}
	kind, id, ok := strings.Cut(s, ":")
	if !ok || (kind != OwnerKeySystem && kind != OwnerKeyLocation) || id == "" {
		return OwnerKey{}, fmt.Errorf("storage: owner key %q", s)
	}
	return OwnerKey{Kind: kind, ID: id}, nil
}

// EvaluationOwner decides which process evaluates an owner key's rules
// (#3207, #3311). Owns reports whether this process does, and the epoch of
// that ownership: a cache entry is good only within the epoch it was made
// in, so an ownership change makes every entry a miss. Held is the keys this
// process holds now, for a claim that filters in SQL, all true when it holds
// every key; it must agree with Owns. Partitioned ownership across replicas
// is #3269; today one server owns every key for its lifetime.
type EvaluationOwner interface {
	Owns(key OwnerKey) (epoch uint64, ok bool)
	Held() (keys []OwnerKey, all bool)
}

// soleOwner is today's ownership: this process owns every key, its epoch
// fixed when the process started.
type soleOwner struct{ epoch uint64 }

func (o soleOwner) Owns(OwnerKey) (uint64, bool) { return o.epoch, true }

func (o soleOwner) Held() ([]OwnerKey, bool) { return nil, true }

var processEpoch = uint64(time.Now().UnixNano())

func (p *PG) evaluationOwner() EvaluationOwner {
	if p.owner != nil {
		return p.owner
	}
	return soleOwner{epoch: processEpoch}
}

// ownerKeySQL is the owner key of an owner row, rendered as OwnerKey.String
// renders it, given SQL expressions for the row's owner kind, component id,
// system id and location id (qualified: the expression is read inside
// subqueries; null::uuid for a table with no such column). A system and a
// location are their own keys; a component is its primary system's, else its
// location's, else the fleet's (#3218 decision 26); anything else is the
// fleet's. It agrees with ownerKeyOf for every kind. It reads the membership
// and the component unlocked, so a claim filtering on it takes no lock it
// did not take before.
func ownerKeySQL(kind, componentID, systemID, locationID string) string {
	return `(case when ` + kind + ` = 'system' then 'system:' || ` + systemID + `::text
		when ` + kind + ` = 'location' then 'location:' || ` + locationID + `::text else coalesce(
		(select 'system:' || okm.system_id::text from system_member okm where okm.component_id = ` + componentID + ` and okm.is_primary),
		(select 'location:' || okc.location_id::text from component okc where okc.id = ` + componentID + ` and okc.location_id is not null),
		'fleet') end)`
}

// ownerKeyOf is the owner key of an owner (#3218 decision 26): the one
// resolution every evaluator calls. A system and a location are their own
// keys; a component's is ownerKeySQL's; anything else is the fleet's.
func ownerKeyOf(ctx context.Context, q querier, kind, id string) (OwnerKey, error) {
	switch kind {
	case rules.OwnerSystem:
		return SystemKey(id), nil
	case OwnerKeyLocation:
		return LocationKey(id), nil
	case rules.OwnerComponent:
		var s string
		if err := q.QueryRow(ctx, `select `+ownerKeySQL("'component'", "$1::uuid", "null::uuid", "null::uuid"), id).Scan(&s); err != nil {
			return OwnerKey{}, fmt.Errorf("storage: owner key of component %s: %w", id, err)
		}
		return parseOwnerKey(s)
	}
	return FleetKey(), nil
}

// ownsOwner is whether this process holds the owner key of an owner.
func (p *PG) ownsOwner(ctx context.Context, q querier, kind, id string) (bool, error) {
	k, err := ownerKeyOf(ctx, q, kind, id)
	if err != nil {
		return false, err
	}
	_, ok := p.evaluationOwner().Owns(k)
	return ok, nil
}

// heldKeys is what this process holds, as a claim in SQL filters on it.
// keep, when set (an owner-map candidate on a replica holding some keys,
// #3340), filters owners in Go instead: where is then empty, and a reader
// of the rows asks keep of each owner.
type heldKeys struct {
	all  bool
	keys []string
	keep func(kind, id string) bool
}

// kept is whether the owner of kind and id passes the Go filter (every owner
// does when there is none).
func (h heldKeys) kept(kind, id string) bool {
	return h.keep == nil || h.keep(kind, id)
}

// inSQL is h with the filter in SQL, for a path that claims with a lock and
// cannot pass over a row it has taken.
func (h heldKeys) inSQL() heldKeys {
	h.keep = nil
	return h
}

// heldNow is the keys the process's owner holds now.
func (p *PG) heldNow() heldKeys {
	keys, all := p.evaluationOwner().Held()
	h := heldKeys{all: all, keys: make([]string, 0, len(keys))}
	for _, k := range keys {
		h.keys = append(h.keys, k.String())
	}
	return h
}

// where is the predicate, starting " and ", that the owner key keySQL (an
// ownerKeySQL) is held, binding the keys as argument n, and its arguments.
// Holding every key, it is empty: the claim is the statement it was before
// ownership was partitioned.
func (h heldKeys) where(keySQL string, n int) (string, []any) {
	if h.all || h.keep != nil {
		return "", nil
	}
	return fmt.Sprintf(" and %s = any($%d::text[])", keySQL, n), []any{h.keys}
}

// WithEvaluationOwner sets who this process's evaluators hold the owner
// keys of, in place of soleOwner: the evaluation bench's static split
// between two replicas (#3340), until the placement leader (#3269) hands
// keys out.
func WithEvaluationOwner(o EvaluationOwner) Option {
	return func(p *PG) { p.owner = o }
}

// hashOwner holds the owner keys whose hash, mod n, is i: a static split of
// keys among n replicas, fixed for the process's life.
type hashOwner struct {
	i, n  int
	epoch uint64
	held  []OwnerKey
}

// HashOwner is replica i of n holding every key of keys whose FNV-1a hash
// mod n is i (and any other key so hashing, for Owns).
func HashOwner(i, n int, keys []OwnerKey) EvaluationOwner {
	o := hashOwner{i: i, n: n, epoch: processEpoch}
	for _, k := range keys {
		if o.mine(k) {
			o.held = append(o.held, k)
		}
	}
	return o
}

func (o hashOwner) mine(k OwnerKey) bool {
	h := fnv.New32a()
	_, _ = h.Write([]byte(k.String()))
	return int(h.Sum32()%uint32(o.n)) == o.i
}

func (o hashOwner) Owns(k OwnerKey) (uint64, bool) { return o.epoch, o.mine(k) }

func (o hashOwner) Held() ([]OwnerKey, bool) { return o.held, false }

// OwnerKeys are every owner key the fleet has now: each system's, each
// location's, and the fleet's.
func (p *PG) OwnerKeys(ctx context.Context) ([]OwnerKey, error) {
	rows, err := p.pool.Query(ctx, `select 'system', id::text from system union all select 'location', id::text from location order by 1, 2`)
	if err != nil {
		return nil, fmt.Errorf("storage: owner keys: %w", err)
	}
	defer rows.Close()
	out := []OwnerKey{FleetKey()}
	for rows.Next() {
		var k OwnerKey
		if err := rows.Scan(&k.Kind, &k.ID); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}
