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

// Candidate 6 (#3340, #3249): evaluation-key resolution from an in-memory map. Each
// evaluator holds every component's evaluation key (evalKeySQL's resolution:
// its primary system's, else its location's, else the fleet's), built in
// one read at startup and kept current from the writes that move it
// (ownersMoved, which every membership, slot staffing and placement write
// calls, through watchEvalMoves). With it a replica holding some of the keys
// claims marks and due streaks and filters them by owner in Go, where the
// SQL path filters by evalKeySQL's correlated subqueries per row. A
// replica holding every key filters nothing either way, so on one replica
// the map changes no statement. A variable write moves no evaluation key and is
// not heard. A component the map does not hold (one made since it was
// built) is resolved by the one database read evalKeyOf makes, and kept.

// Starter is a candidate with work to do once, before it evaluates: the
// eval-key map's build. The bench calls it on each replica before the run.
type Starter interface {
	Start(ctx context.Context) error
}

// StatsReporter is a candidate that reports what it holds and did beyond
// the evaluation costs: the eval-key map, the wake-ups, the watermark.
type StatsReporter interface {
	Stats() EvaluatorStats
}

// EvaluatorStats is a candidate's own figures; a section it has none of is
// nil.
type EvaluatorStats struct {
	EvalKeyMap *EvalKeyMapStats `json:"eval_key_map,omitempty"`
	Wakes      *WakeStats       `json:"wakes,omitempty"`
	Watermark  *WatermarkStats  `json:"watermark,omitempty"`
	// Recovery is what the candidate's durable work record for component
	// event rules does after a crash.
	Recovery string `json:"crash_recovery,omitempty"`
}

// EvalKeyMapStats is an eval-key map's size and upkeep: its entries, the heap
// its build added (HeapBytes, the live heap after a collection, before and
// after) and per entry, how long the build took, the lookups it could not
// answer (each one database read) and the entries a move dropped.
type EvalKeyMapStats struct {
	Entries       int     `json:"entries"`
	HeapBytes     int64   `json:"heap_bytes"`
	BytesPerEntry float64 `json:"bytes_per_entry"`
	BuildMs       float64 `json:"build_ms"`
	Misses        int64   `json:"misses"`
	Invalidations int64   `json:"invalidations"`
}

// evalKeyMap is component id to evaluation key, in memory.
type evalKeyMap struct {
	mu    sync.RWMutex
	keys  map[string]EvalKey
	built bool
	stats EvalKeyMapStats

	misses, invalidations atomic.Int64
}

func newEvalKeyMap() *evalKeyMap { return &evalKeyMap{keys: map[string]EvalKey{}} }

// internKey is a parsed evaluation key whose kind is the package's constant and
// whose id holds its own copy, so an entry keeps no row's text alive.
func internKey(s string) (EvalKey, error) {
	k, err := parseEvalKey(s)
	if err != nil {
		return k, err
	}
	switch k.Kind {
	case EvalKeySystem:
		k.Kind = EvalKeySystem
	case EvalKeyLocation:
		k.Kind = EvalKeyLocation
	default:
		k.Kind = EvalKeyFleet
	}
	k.ID = strings.Clone(k.ID)
	return k, nil
}

// build reads every component's evaluation key in one statement, measuring the
// heap it adds and the time it takes.
func (m *evalKeyMap) build(ctx context.Context, q querier) error {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	start := time.Now()
	rows, err := q.Query(ctx, `select c.id::text, `+evalKeySQL("'component'", "c.id", "null::uuid", "null::uuid")+` from component c`)
	if err != nil {
		return fmt.Errorf("storage: build the eval-key map: %w", err)
	}
	keys := map[string]EvalKey{}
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
	m.stats = EvalKeyMapStats{Entries: len(keys), HeapBytes: heap, BuildMs: float64(took.Microseconds()) / 1000}
	if len(keys) > 0 {
		m.stats.BytesPerEntry = float64(heap) / float64(len(keys))
	}
	return nil
}

// isBuilt is whether the map was built; a nil map is not.
func (m *evalKeyMap) isBuilt() bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.built
}

// cached is the key the map holds for a component.
func (m *evalKeyMap) cached(id string) (EvalKey, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	k, ok := m.keys[id]
	return k, ok
}

// key is a component's evaluation key: the map's, or on a miss evalKeyOf's
// database read, kept.
func (m *evalKeyMap) key(ctx context.Context, q querier, id string) (EvalKey, error) {
	if k, ok := m.cached(id); ok {
		return k, nil
	}
	m.misses.Add(1)
	k, err := evalKeyOf(ctx, q, rules.OwnerComponent, id)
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
func (m *evalKeyMap) moved(mv evalMove) {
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

func (m *evalKeyMap) report() *EvalKeyMapStats {
	m.mu.RLock()
	s := m.stats
	m.mu.RUnlock()
	s.Misses, s.Invalidations = m.misses.Load(), m.invalidations.Load()
	return &s
}

// mapHeld is the Go-side filter of a replica holding some keys: an owner
// kind and id kept when the replica holds its evaluation key (a component's
// from the map). A lookup that fails keeps the owner out, logged by the
// caller's next pass, which looks again.
func (e *batchEvaluator) mapHeld(ctx context.Context) func(kind, id string) bool {
	holder := e.p.evaluationHolder()
	return func(kind, id string) bool {
		var k EvalKey
		switch kind {
		case rules.OwnerComponent:
			var err error
			if k, err = e.keyMap.key(ctx, e.p.pool, id); err != nil {
				return false
			}
		case rules.OwnerSystem:
			k = SystemKey(id)
		default:
			k = FleetKey()
		}
		_, ok := holder.Holds(k)
		return ok
	}
}

// heldForPass is the keys this replica holds for a pass: the SQL filter, and,
// on a candidate with the eval-key map and a replica holding only some keys,
// the Go filter in its place.
func (e *batchEvaluator) heldForPass(ctx context.Context) heldKeys {
	h := e.p.heldNow()
	if e.keyMap != nil && !h.all {
		h.keep = e.mapHeld(ctx)
	}
	return h
}
