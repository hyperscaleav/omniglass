package storage

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// Candidate 6 (#3340, #3249): owner resolution from an in-memory map. Each
// evaluator holds every component's owner key (ownerKeySQL's resolution:
// its primary system's, else its location's, else the fleet's), built in
// one read at startup and kept current from the writes that move it
// (ownersMoved, which every membership, slot staffing and placement write
// calls, through watchEvalMoves). With it a replica holding some of the keys
// claims marks and due streaks and filters them by owner in Go, where the
// SQL path filters by ownerKeySQL's correlated subqueries per row. A
// replica holding every key filters nothing either way, so on one replica
// the map changes no statement. A variable write moves no owner key and is
// not heard. A component the map does not hold (one made since it was
// built) is resolved by the one database read ownerKeyOf makes, and kept.

// Starter is a candidate with work to do once, before it evaluates: the
// owner map's build. The bench calls it on each replica before the run.
type Starter interface {
	Start(ctx context.Context) error
}

// StatsReporter is a candidate that reports what it holds and did beyond
// the evaluation costs: the owner map, the wake-ups, the watermark.
type StatsReporter interface {
	Stats() EvaluatorStats
}

// EvaluatorStats is a candidate's own figures; a section it has none of is
// nil.
type EvaluatorStats struct {
	OwnerMap  *OwnerMapStats  `json:"owner_map,omitempty"`
	Wakes     *WakeStats      `json:"wakes,omitempty"`
	Watermark *WatermarkStats `json:"watermark,omitempty"`
	// Recovery is what the candidate's durable work record for component
	// event rules does after a crash.
	Recovery string `json:"crash_recovery,omitempty"`
}

// OwnerMapStats is an owner map's size and upkeep: its entries, the heap
// its build added (HeapBytes, the live heap after a collection, before and
// after) and per entry, how long the build took, the lookups it could not
// answer (each one database read) and the entries a move dropped.
type OwnerMapStats struct {
	Entries       int     `json:"entries"`
	HeapBytes     int64   `json:"heap_bytes"`
	BytesPerEntry float64 `json:"bytes_per_entry"`
	BuildMs       float64 `json:"build_ms"`
	Misses        int64   `json:"misses"`
	Invalidations int64   `json:"invalidations"`
}

// ownerMap is component id to owner key, in memory.
type ownerMap struct {
	mu    sync.RWMutex
	keys  map[string]OwnerKey
	built bool
	stats OwnerMapStats

	misses, invalidations atomic.Int64
}

func newOwnerMap() *ownerMap { return &ownerMap{keys: map[string]OwnerKey{}} }

// internKey is a parsed owner key whose kind is the package's constant and
// whose id holds its own copy, so an entry keeps no row's text alive.
func internKey(s string) (OwnerKey, error) {
	k, err := parseOwnerKey(s)
	if err != nil {
		return k, err
	}
	switch k.Kind {
	case OwnerKeySystem:
		k.Kind = OwnerKeySystem
	case OwnerKeyLocation:
		k.Kind = OwnerKeyLocation
	default:
		k.Kind = OwnerKeyFleet
	}
	k.ID = strings.Clone(k.ID)
	return k, nil
}

// build reads every component's owner key in one statement, measuring the
// heap it adds and the time it takes.
func (m *ownerMap) build(ctx context.Context, q querier) error {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	start := time.Now()
	rows, err := q.Query(ctx, `select c.id::text, `+ownerKeySQL("'component'", "c.id", "null::uuid", "null::uuid")+` from component c`)
	if err != nil {
		return fmt.Errorf("storage: build the owner map: %w", err)
	}
	keys := map[string]OwnerKey{}
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			rows.Close()
			return err
		}
		k, err := internKey(raw)
		if err != nil {
			rows.Close()
			return err
		}
		keys[strings.Clone(id)] = k
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	took := time.Since(start)
	runtime.GC()
	runtime.ReadMemStats(&after)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.keys, m.built = keys, true
	heap := int64(after.HeapAlloc) - int64(before.HeapAlloc)
	m.stats = OwnerMapStats{Entries: len(keys), HeapBytes: heap, BuildMs: float64(took.Microseconds()) / 1000}
	if len(keys) > 0 {
		m.stats.BytesPerEntry = float64(heap) / float64(len(keys))
	}
	return nil
}

// isBuilt is whether the map was built; a nil map is not.
func (m *ownerMap) isBuilt() bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.built
}

// cached is the key the map holds for a component.
func (m *ownerMap) cached(id string) (OwnerKey, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	k, ok := m.keys[id]
	return k, ok
}

// key is a component's owner key: the map's, or on a miss ownerKeyOf's
// database read, kept.
func (m *ownerMap) key(ctx context.Context, q querier, id string) (OwnerKey, error) {
	if k, ok := m.cached(id); ok {
		return k, nil
	}
	m.misses.Add(1)
	k, err := ownerKeyOf(ctx, q, rules.OwnerComponent, id)
	if err != nil {
		return k, err
	}
	m.mu.Lock()
	m.keys[strings.Clone(id)] = k
	m.mu.Unlock()
	return k, nil
}

// moved drops the entries a move reached: their next lookup reads the key
// again.
func (m *ownerMap) moved(mv evalMove) {
	if len(mv.comps) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range mv.comps {
		if _, ok := m.keys[id]; ok {
			delete(m.keys, id)
			m.invalidations.Add(1)
		}
	}
}

func (m *ownerMap) report() *OwnerMapStats {
	m.mu.RLock()
	s := m.stats
	m.mu.RUnlock()
	s.Misses, s.Invalidations = m.misses.Load(), m.invalidations.Load()
	return &s
}

// mapOwned is the Go-side owner filter of a replica holding some keys: an
// owner kind and id kept when the replica holds its key (a component's from
// the map). A lookup that fails keeps the owner out, logged by the caller's
// next pass, which looks again.
func (e *batchEvaluator) mapOwned(ctx context.Context) func(kind, id string) bool {
	owner := e.p.evaluationOwner()
	return func(kind, id string) bool {
		var k OwnerKey
		switch kind {
		case rules.OwnerComponent:
			var err error
			if k, err = e.owners.key(ctx, e.p.pool, id); err != nil {
				return false
			}
		case rules.OwnerSystem:
			k = SystemKey(id)
		default:
			k = FleetKey()
		}
		_, ok := owner.Owns(k)
		return ok
	}
}

// ownedKeys is the keys this replica holds for a pass: the SQL filter, and,
// on a candidate with the owner map and a replica holding only some keys,
// the Go filter in its place.
func (e *batchEvaluator) ownedKeys(ctx context.Context) heldKeys {
	h := e.p.heldNow()
	if e.owners != nil && !h.all {
		h.keep = e.mapOwned(ctx)
	}
	return h
}
