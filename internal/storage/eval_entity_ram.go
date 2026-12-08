package storage

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// EntityRAM is the heap one held entity of the production evaluator
// occupies, measured by building n of them in this process: the live heap
// after a collection, before and after, over n (#3353).
type EntityRAM struct {
	// Entity names the structure's entry: evaluation_key_map_entry,
	// fingerprint, owner_skip_entry or series_entry.
	Entity string `json:"entity"`
	// Structure says what the entry is, in the code's own words.
	Structure     string  `json:"structure"`
	Entries       int     `json:"entries"`
	HeapBytes     int64   `json:"heap_bytes"`
	BytesPerEntry float64 `json:"bytes_per_entry"`
}

// MeasureEntityRAM builds each structure the production evaluator holds per
// entity (the evaluation key map, the owner fingerprints, the owner skip's
// prints and the evaluated-series map) at n entries each, with ids shaped
// like the fleet's (uuid text), and returns each one's heap per entry. n is
// the entity count of the fleet it stands for: the bench passes the fleet's
// own counts.
func MeasureEntityRAM(n int) []EntityRAM {
	if n < 1 {
		return nil
	}
	return []EntityRAM{
		measureHeap("evaluation_key_map_entry", "evalKeyMap: component id to evaluation key", n, buildKeyMap),
		measureHeap("fingerprint", "batchEvaluator.prints: kind|rule|owner to fingerprint and time", n, buildPrints),
		measureHeap("owner_skip_entry", "ownerPrints: series mark to its last value and whether it settled", n, buildOwnerPrints),
		measureHeap("series_entry", "batchEvaluator.evaluated: series mark to its newest evaluated sample time", n, buildEvaluated),
	}
}

// measureHeap is the heap build adds when it makes n entries.
func measureHeap(entity, structure string, n int, build func(n int) any) EntityRAM {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&before)
	held := build(n)
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&after)
	runtime.KeepAlive(held)
	heap := int64(after.HeapAlloc) - int64(before.HeapAlloc)
	return EntityRAM{Entity: entity, Structure: structure, Entries: n, HeapBytes: heap, BytesPerEntry: float64(heap) / float64(n)}
}

// uuidText is the n-th id, in the shape of a uuid's text.
func uuidText(n int) string {
	return fmt.Sprintf("%08x-0000-4000-8000-%012x", uint32(n)*2654435761, n)
}

func buildKeyMap(n int) any {
	keys := map[string]EvalKey{}
	for i := range n {
		k, _ := internKey(EvalKeySystem + ":" + uuidText(i/4))
		keys[strings.Clone(uuidText(i))] = k
	}
	return keys
}

func buildPrints(n int) any {
	prints := map[string]remembered{}
	now := time.Now()
	for i := range n {
		sum := sha256.Sum256([]byte(uuidText(i)))
		prints[string(EvalComponentCalc)+"|"+uuidText(i%64)+"|"+uuidText(i)] = remembered{hex.EncodeToString(sum[:]), now}
	}
	return prints
}

// seriesMarkOf is the i-th series mark: four series to a component.
func seriesMarkOf(i int) seriesMark {
	return seriesMark{lane: rules.LaneMetric, component: uuidText(i / 4), key: fmt.Sprintf("metric-key-%d", i%4), instance: "", source: ""}
}

func buildOwnerPrints(n int) any {
	o := newOwnerPrints()
	for i := range n {
		o.remember(seriesMarkOf(i), "0.5", i%2 == 0)
	}
	return o
}

func buildEvaluated(n int) any {
	m := map[seriesMark]time.Time{}
	now := time.Now()
	for i := range n {
		m[seriesMarkOf(i)] = now
	}
	return m
}
