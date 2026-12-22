package storage

import (
	"context"
	"fmt"
	"hash/fnv"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// Evaluation placement (#3218 decision 26, #3311). Every rule evaluation
// belongs to exactly one evaluation key, and one replica holds a key: a system's
// rules (its event rules and its calc rules) by the system's key; a
// component's calc rules by its primary system's key, else its location's,
// else the fleet's, so every component has an evaluation key. The evaluators ask the
// one EvaluationHolder of the process whether they hold an owner's evaluation key
// (holdsKey, which resolves the key with evalKeyOf) or, for a claim made in
// SQL, filter on the keys it holds (heldKeys over evalKeySQL), never reading
// the key any other way. Today soleHolder holds every key; the placement that
// hands keys to replicas is #3269.

// Evaluation key kinds.
const (
	EvalKeySystem   = "system"
	EvalKeyLocation = "location"
	EvalKeyFleet    = "fleet"
)

// EvalKey is what one holder evaluates the rules of: a system, a
// location, or the fleet (whose ID is empty).
type EvalKey struct {
	Kind, ID string
}

// SystemKey is a system's evaluation key.
func SystemKey(id string) EvalKey { return EvalKey{Kind: EvalKeySystem, ID: id} }

// LocationKey is a location's evaluation key.
func LocationKey(id string) EvalKey { return EvalKey{Kind: EvalKeyLocation, ID: id} }

// FleetKey is the fleet's evaluation key.
func FleetKey() EvalKey { return EvalKey{Kind: EvalKeyFleet} }

// String is the key as evalKeySQL renders it: kind:id, or fleet.
func (k EvalKey) String() string {
	if k.Kind == EvalKeyFleet {
		return EvalKeyFleet
	}
	return k.Kind + ":" + k.ID
}

// parseEvalKey reads a key evalKeySQL rendered.
func parseEvalKey(s string) (EvalKey, error) {
	if s == EvalKeyFleet {
		return FleetKey(), nil
	}
	kind, id, ok := strings.Cut(s, ":")
	if !ok || (kind != EvalKeySystem && kind != EvalKeyLocation) || id == "" {
		return EvalKey{}, fmt.Errorf("storage: evaluation key %q", s)
	}
	return EvalKey{Kind: kind, ID: id}, nil
}

// EvaluationHolder decides which process evaluates an evaluation key's rules
// (#3207, #3311). Holds reports whether this process does, and the epoch of
// that holding: a cache entry is good only within the epoch it was made
// in, so a change of holder makes every entry a miss. Held is the keys this
// process holds now, for a claim that filters in SQL, all true when it holds
// every key; it must agree with Holds. Partitioned holding across replicas
// is #3269; today one server holds every key for its lifetime.
type EvaluationHolder interface {
	Holds(key EvalKey) (epoch uint64, ok bool)
	Held() (keys []EvalKey, all bool)
}

// soleHolder is today's holding: this process holds every key, its epoch
// fixed when the process started.
type soleHolder struct{ epoch uint64 }

func (o soleHolder) Holds(EvalKey) (uint64, bool) { return o.epoch, true }

func (o soleHolder) Held() ([]EvalKey, bool) { return nil, true }

var processEpoch = uint64(time.Now().UnixNano())

func (p *PG) evaluationHolder() EvaluationHolder {
	if p.holder != nil {
		return p.holder
	}
	return soleHolder{epoch: processEpoch}
}

// evalKeySQL is the evaluation key of an owner row, rendered as EvalKey.String
// renders it, given SQL expressions for the row's owner kind, component id,
// system id and location id (qualified: the expression is read inside
// subqueries; null::uuid for a table with no such column). A system and a
// location are their own keys; a component is its primary system's, else its
// location's, else the fleet's (#3218 decision 26); anything else is the
// fleet's. It agrees with evalKeyOf for every kind. It reads the membership
// and the component unlocked, so a claim filtering on it takes no lock it
// did not take before.
func evalKeySQL(kind, componentID, systemID, locationID string) string {
	return `(case when ` + kind + ` = 'system' then 'system:' || ` + systemID + `::text
		when ` + kind + ` = 'location' then 'location:' || ` + locationID + `::text else coalesce(
		(select 'system:' || okm.downstream_system_id::text from membership_relationship okm where okm.upstream_component_id = ` + componentID + ` and okm.is_primary),
		(select 'location:' || okc.location_id::text from component okc where okc.id = ` + componentID + ` and okc.location_id is not null),
		'fleet') end)`
}

// evalKeyOf is the evaluation key of an owner (#3218 decision 26): the one
// resolution every evaluator calls. A system and a location are their own
// keys; a component's is evalKeySQL's; anything else is the fleet's.
func evalKeyOf(ctx context.Context, q querier, kind, id string) (EvalKey, error) {
	switch kind {
	case rules.OwnerSystem:
		return SystemKey(id), nil
	case EvalKeyLocation:
		return LocationKey(id), nil
	case rules.OwnerComponent:
		var s string
		if err := q.QueryRow(ctx, `select `+evalKeySQL("'component'", "$1::uuid", "null::uuid", "null::uuid"), id).Scan(&s); err != nil {
			return EvalKey{}, fmt.Errorf("storage: evaluation key of component %s: %w", id, err)
		}
		return parseEvalKey(s)
	}
	return FleetKey(), nil
}

// holdsKey is whether this process holds the evaluation key of an owner.
func (p *PG) holdsKey(ctx context.Context, q querier, kind, id string) (bool, error) {
	k, err := evalKeyOf(ctx, q, kind, id)
	if err != nil {
		return false, err
	}
	_, ok := p.evaluationHolder().Holds(k)
	return ok, nil
}

// heldKeys is what this process holds, as a claim in SQL filters on it.
// keep, when set (the pipeline on a replica holding some keys,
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

// heldNow is the keys the process's holder holds now.
func (p *PG) heldNow() heldKeys {
	keys, all := p.evaluationHolder().Held()
	h := heldKeys{all: all, keys: make([]string, 0, len(keys))}
	for _, k := range keys {
		h.keys = append(h.keys, k.String())
	}
	return h
}

// where is the predicate, starting " and ", that the evaluation key keySQL (an
// evalKeySQL) is held, binding the keys as argument n, and its arguments.
// Holding every key, it is empty: the claim is the statement it was before
// holding was partitioned.
func (h heldKeys) where(keySQL string, n int) (string, []any) {
	if h.all || h.keep != nil {
		return "", nil
	}
	return fmt.Sprintf(" and %s = any($%d::text[])", keySQL, n), []any{h.keys}
}

// WithEvaluationHolder sets who this process's evaluators hold the evaluation
// keys of, in place of soleHolder: the evaluation bench's static split
// between two replicas (#3340), until the placement leader (#3269) hands
// keys out.
func WithEvaluationHolder(o EvaluationHolder) Option {
	return func(p *PG) { p.holder = o }
}

// hashHolder holds the evaluation keys whose hash, mod n, is i: a static split of
// keys among n replicas, fixed for the process's life.
type hashHolder struct {
	i, n  int
	epoch uint64
	held  []EvalKey
}

// HashEvalKey is replica i of n holding every key of keys whose FNV-1a hash
// mod n is i (and any other key so hashing, for Holds).
func HashEvalKey(i, n int, keys []EvalKey) EvaluationHolder {
	o := hashHolder{i: i, n: n, epoch: processEpoch}
	for _, k := range keys {
		if o.mine(k) {
			o.held = append(o.held, k)
		}
	}
	return o
}

func (o hashHolder) mine(k EvalKey) bool {
	h := fnv.New32a()
	_, _ = h.Write([]byte(k.String()))
	return int(h.Sum32()%uint32(o.n)) == o.i
}

func (o hashHolder) Holds(k EvalKey) (uint64, bool) { return o.epoch, o.mine(k) }

func (o hashHolder) Held() ([]EvalKey, bool) { return o.held, false }

// EvalKeys are every evaluation key the fleet has now: each system's, each
// location's, and the fleet's.
func (p *PG) EvalKeys(ctx context.Context) ([]EvalKey, error) {
	rows, err := p.pool.Query(ctx, `select 'system', id::text from system union all select 'location', id::text from location order by 1, 2`)
	if err != nil {
		return nil, fmt.Errorf("storage: evaluation keys: %w", err)
	}
	defer rows.Close()
	out := []EvalKey{FleetKey()}
	for rows.Next() {
		var k EvalKey
		if err := rows.Scan(&k.Kind, &k.ID); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}
