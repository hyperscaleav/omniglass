package evalbench

import (
	"fmt"
	"hash/fnv"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// Statement shapes (#3454): what each pipeline phase's database time is spent
// on, by statement. The tracer books every statement the phase runs to its
// shape, the statement's SQL with its whitespace collapsed (the SQL is
// already parameterized, so no value is ever kept). A shape has a short
// stable hash, so the same statement lines up across steps and runs, and the
// report keeps each phase's ten costliest.

const (
	// topShapes is how many shapes a phase reports.
	topShapes = 10
	// shapeHeadLen is how much of a shape's SQL the report shows; the whole of
	// it is in the run's map by hash.
	shapeHeadLen = 160
	// maxShapes bounds the distinct statements one ledger tells apart, so a
	// query that inlines its values cannot grow the table without end; the
	// rest are booked to one shape of their own.
	maxShapes = 2048
	nPipe     = 4
	otherSQL  = "(other statements)"
)

// shapeCounts are one shape's totals in one pipeline phase.
type shapeCounts struct {
	count, nanos, rows, maxNanos atomic.Int64
}

// shapeInfo is one statement shape: its text and, for each pipeline phase, its
// running totals.
type shapeInfo struct {
	hash, text, head string
	commit           bool
	per              [nPipe]shapeCounts
}

// shapeTable is a ledger's shapes: the table of each distinct SQL string's
// shape, so the work of collapsing and hashing it is done once.
type shapeTable struct {
	mu    sync.RWMutex
	bySQL map[string]*shapeInfo
	other *shapeInfo
}

// pipeIndex is the index of phase name among the pipeline's phases, -1 when
// it is not one.
func pipeIndex(name string) int {
	for i, p := range pipePhases {
		if p == name {
			return i
		}
	}
	return -1
}

// newShape is the shape of sql.
func newShape(sql string) *shapeInfo {
	text := strings.Join(strings.Fields(sql), " ")
	h := fnv.New64a()
	_, _ = h.Write([]byte(text))
	head := text
	if len(head) > shapeHeadLen {
		head = head[:shapeHeadLen]
		for len(head) > 0 && !utf8.ValidString(head) {
			head = head[:len(head)-1]
		}
		head += "..."
	}
	return &shapeInfo{hash: fmt.Sprintf("%012x", h.Sum64()&(1<<48-1)), text: text, head: head, commit: strings.EqualFold(text, "commit")}
}

// shapeOf is the shape of sql, made the first time the ledger sees it.
func (l *ledger) shapeOf(sql string) *shapeInfo {
	t := &l.shapes
	t.mu.RLock()
	sh := t.bySQL[sql]
	t.mu.RUnlock()
	if sh != nil {
		return sh
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if sh = t.bySQL[sql]; sh != nil {
		return sh
	}
	if len(t.bySQL) >= maxShapes {
		if t.other == nil {
			t.other = newShape(otherSQL)
		}
		return t.other
	}
	if t.bySQL == nil {
		t.bySQL = map[string]*shapeInfo{}
	}
	sh = newShape(sql)
	t.bySQL[sql] = sh
	return sh
}

// bookShape books one statement's time and rows to its shape in pipeline
// phase pi.
func (l *ledger) bookShape(pi int, sh *shapeInfo, took time.Duration, rows int64) {
	c := &sh.per[pi]
	c.count.Add(1)
	c.nanos.Add(int64(took))
	c.rows.Add(rows)
	for {
		m := c.maxNanos.Load()
		if int64(took) <= m || c.maxNanos.CompareAndSwap(m, int64(took)) {
			return
		}
	}
}

// all are the ledger's shapes now, the overflow's too.
func (l *ledger) allShapes() []*shapeInfo {
	t := &l.shapes
	t.mu.RLock()
	defer t.mu.RUnlock()
	out := make([]*shapeInfo, 0, len(t.bySQL)+1)
	for _, sh := range t.bySQL {
		out = append(out, sh)
	}
	if t.other != nil {
		out = append(out, t.other)
	}
	return out
}

// shapeVals are one shape's counts in one phase at one moment.
type shapeVals struct{ count, nanos, rows int64 }

// shapeBaseline reads the counts the warm-up left and clears the maxima, so
// a maximum is the window's own.
func (l *ledger) shapeBaseline() map[*shapeInfo][nPipe]shapeVals {
	base := map[*shapeInfo][nPipe]shapeVals{}
	for _, sh := range l.allShapes() {
		var v [nPipe]shapeVals
		for i := range nPipe {
			c := &sh.per[i]
			v[i] = shapeVals{c.count.Load(), c.nanos.Load(), c.rows.Load()}
			c.maxNanos.Store(0)
		}
		base[sh] = v
	}
	return base
}

// shapeSubtract takes base off the shapes' counts.
func (l *ledger) shapeSubtract(base map[*shapeInfo][nPipe]shapeVals) {
	for sh, v := range base {
		for i := range nPipe {
			c := &sh.per[i]
			c.count.Add(-v[i].count)
			c.nanos.Add(-v[i].nanos)
			c.rows.Add(-v[i].rows)
		}
	}
}

// StatementShape is one statement shape's cost in one phase.
type StatementShape struct {
	// Hash is the shape's short stable hash, the key of the run's
	// statement_texts; SQL its first 160 characters, whitespace collapsed.
	Hash string `json:"hash"`
	SQL  string `json:"sql"`
	// Commit is true for the statement that commits a transaction.
	Commit  bool    `json:"commit,omitempty"`
	Count   int64   `json:"count"`
	TotalMs float64 `json:"total_ms"`
	MeanMs  float64 `json:"mean_ms"`
	MaxMs   float64 `json:"max_ms"`
	// Rows are the rows the statements affected or returned, together.
	Rows int64 `json:"rows"`
}

// ShapeRest is what the shapes cut from a phase's ten took together, so the
// shapes and the rest add up to the phase's statements and database time.
type ShapeRest struct {
	Shapes  int     `json:"shapes"`
	Count   int64   `json:"count"`
	TotalMs float64 `json:"total_ms"`
}

// shapeAgg is a shape's totals over the replicas.
type shapeAgg struct {
	sh                    *shapeInfo
	count, nanos, rows, m int64
}

// phaseShapes are phase pi's shapes over the replicas, the topShapes with the
// most time, costliest first (ties by hash, so the order is stable).
func phaseShapes(leds []*ledger, pi int) ([]StatementShape, *ShapeRest) {
	by := map[string]*shapeAgg{}
	for _, l := range leds {
		for _, sh := range l.allShapes() {
			c := &sh.per[pi]
			n := c.count.Load()
			if n <= 0 {
				continue
			}
			a := by[sh.hash]
			if a == nil {
				a = &shapeAgg{sh: sh}
				by[sh.hash] = a
			}
			a.count += n
			a.nanos += c.nanos.Load()
			a.rows += c.rows.Load()
			a.m = max(a.m, c.maxNanos.Load())
		}
	}
	aggs := make([]*shapeAgg, 0, len(by))
	for _, a := range by {
		aggs = append(aggs, a)
	}
	slices.SortFunc(aggs, func(a, b *shapeAgg) int {
		if a.nanos != b.nanos {
			return int(b.nanos - a.nanos)
		}
		return strings.Compare(a.sh.hash, b.sh.hash)
	})
	var rest *ShapeRest
	if len(aggs) > topShapes {
		rest = &ShapeRest{Shapes: len(aggs) - topShapes}
		var nanos int64
		for _, a := range aggs[topShapes:] {
			rest.Count += a.count
			nanos += a.nanos
		}
		rest.TotalMs = millis(time.Duration(nanos))
		aggs = aggs[:topShapes]
	}
	out := make([]StatementShape, 0, len(aggs))
	for _, a := range aggs {
		out = append(out, StatementShape{Hash: a.sh.hash, SQL: a.sh.head, Commit: a.sh.commit, Count: a.count,
			TotalMs: millis(time.Duration(a.nanos)), MeanMs: millis(time.Duration(a.nanos / a.count)),
			MaxMs: millis(time.Duration(a.m)), Rows: a.rows})
	}
	return out, rest
}

// statementTexts are the whole text of each shape the phases report, by hash:
// kept once for the run, not in every step.
func statementTexts(leds []*ledger, phases []PipelinePhase) map[string]string {
	want := map[string]bool{}
	for _, ph := range phases {
		for _, s := range ph.StatementShapes {
			want[s.Hash] = true
		}
	}
	out := map[string]string{}
	for _, l := range leds {
		for _, sh := range l.allShapes() {
			if want[sh.hash] {
				out[sh.hash] = sh.text
			}
		}
	}
	return out
}
