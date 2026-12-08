package storage

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// Candidate 9 (#3340, #3309): the durable work record of component event
// rules as a watermark rather than due marks, on the owner map (candidate
// 6). A landing writes nothing but its samples. The evaluator keeps, per lane
// (the metric and property rows' own ids, the sequence a landing assigns),
// how far it has evaluated each owner key it holds: one position every key
// shares (base), and an earlier one for a key whose evaluation failed
// (behind), so only that key's rows are read again. Each tick reads, in one
// statement per lane, the newest row of every series a component event rule
// reads that landed past the lowest position (the metric rows' block range
// index on id, the property rows' primary key), keeps in Go the series whose
// owner key this replica holds and which landed past that key's position,
// and evaluates them on the rows read, with no further read of the samples.
//
// Ids are taken at insert and commit in another order, so a row can commit
// after a later id was read. The scan therefore starts from the positions
// of the tick before (one tick of overlap), and a series read twice is
// evaluated once (a evaluation acts only on a sample newer than the last it
// evaluated). A landing that commits more than a tick after a later row was
// read is missed until its series lands again.
//
// The due-marks candidate is the comparison: the same pass on the durable
// due marks a landing writes per series (eval_wake.go), read through
// Postgres every time.

// WatermarkStats are a watermark candidate's counts: the scans it made, the
// series rows they returned, those it evaluated (its own, past their key's
// position), and the keys held back behind the shared position now.
type WatermarkStats struct {
	Scans          int64 `json:"scans"`
	SeriesRead     int64 `json:"series_read"`
	SeriesAdmitted int64 `json:"series_admitted"`
	KeysBehind     int   `json:"keys_behind"`
}

// lanePosition is how far one lane's rows are evaluated: through base for
// every key but those behind, each through its own earlier position.
type lanePosition struct {
	base   int64
	behind map[OwnerKey]int64
}

// through is how far key's rows are evaluated.
func (p lanePosition) through(k OwnerKey) int64 {
	if at, ok := p.behind[k]; ok {
		return at
	}
	return p.base
}

// floor is the lowest position any key holds: where a scan starts.
func (p lanePosition) floor() int64 {
	f := p.base
	for _, at := range p.behind {
		f = min(f, at)
	}
	return f
}

// advanced is p once a tick has read every row through top and evaluated them,
// but for the keys in failed, which stay where they were.
func (p lanePosition) advanced(top int64, failed map[OwnerKey]bool) lanePosition {
	next := lanePosition{base: max(p.base, top), behind: map[OwnerKey]int64{}}
	for k := range failed {
		next.behind[k] = p.through(k)
	}
	return next
}

// watermark is a replica's positions: now, and the tick before's, which a
// scan reads from.
type watermark struct {
	mu       sync.Mutex
	cur, lag map[rules.Lane]lanePosition

	scans, read, admitted atomic.Int64
}

func newWatermark(metric, property int64) *watermark {
	at := func() map[rules.Lane]lanePosition {
		return map[rules.Lane]lanePosition{rules.LaneMetric: {base: metric}, rules.LaneProperty: {base: property}}
	}
	return &watermark{cur: at(), lag: at()}
}

// from is a lane's position a tick ago.
func (w *watermark) from(lane rules.Lane) lanePosition {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.lag[lane]
}

// advance moves a lane on: the tick before's becomes the current, and the
// current moves through top.
func (w *watermark) advance(lane rules.Lane, top int64, failed map[OwnerKey]bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.lag[lane] = w.cur[lane]
	w.cur[lane] = w.cur[lane].advanced(top, failed)
}

func (w *watermark) report() *WatermarkStats {
	w.mu.Lock()
	behind := 0
	for _, p := range w.cur {
		behind += len(p.behind)
	}
	w.mu.Unlock()
	return &WatermarkStats{Scans: w.scans.Load(), SeriesRead: w.read.Load(), SeriesAdmitted: w.admitted.Load(), KeysBehind: behind}
}

// startWatermark starts the positions at the newest rows: what landed
// before the evaluator started is not its to evaluate.
func (e *batchEvaluator) startWatermark(ctx context.Context) error {
	var metric, property int64
	if err := e.p.pool.QueryRow(ctx, `select (select coalesce(max(id), 0) from metric), (select coalesce(max(id), 0) from property)`).
		Scan(&metric, &property); err != nil {
		return fmt.Errorf("storage: start the watermark: %w", err)
	}
	e.wm = newWatermark(metric, property)
	return nil
}

// scannedRow is a series' newest row past a scan's floor, and the highest
// id it holds there.
type scannedRow struct {
	mark seriesMark
	s    newestSample
	top  int64
}

// watermarkScanSQL is a lane's scan: each series a rule reads, newest row
// past $1 among its observed rows, with its highest id past it.
func watermarkScanSQL(lane rules.Lane) string {
	if lane == rules.LaneMetric {
		return `select x.owner_id::text, x.key, x.instance, x.source, x.ts, x.value::text, x.top from (
				select distinct on (m.series_id) s.owner_id, t.name as key, s.instance, s.source, m.ts, m.value,
					max(m.id) over (partition by m.series_id) as top
				from metric m join metric_series s on s.id = m.series_id
				join metric_type_in_effect() t on t.id = s.metric_type_id
				where m.id > $1 and s.owner_kind = 'component' and s.provenance = 'observed' and t.name = any($2::text[])
				order by m.series_id, m.ts desc, m.id desc) x`
	}
	return `select x.component_id::text, x.key, x.instance, x.source, x.ts, x.v, x.top from (
			select distinct on (p.component_id, p.property_type_id, p.instance, p.source) p.component_id, t.name as key, p.instance, p.source,
				p.ts, p.value #>> '{}' as v, max(p.id) over (partition by p.component_id, p.property_type_id, p.instance, p.source) as top
			from property p join property_type_in_effect() t on t.id = p.property_type_id
			where p.id > $1 and p.component_id is not null and p.provenance = 'observed' and t.name = any($2::text[])
			order by p.component_id, p.property_type_id, p.instance, p.source, p.ts desc, p.id desc) x`
}

// scanLane reads a lane's rows past floor of the keys rules read.
func (e *batchEvaluator) scanLane(ctx context.Context, lane rules.Lane, floor int64, keys []string) ([]scannedRow, error) {
	ctx, done := beginEval(ctx, EvalComponentEvent)
	defer done()
	e.wm.scans.Add(1)
	rows, err := e.p.pool.Query(ctx, watermarkScanSQL(lane), floor, keys)
	if err != nil {
		return nil, fmt.Errorf("storage: watermark scan: %w", err)
	}
	defer rows.Close()
	var out []scannedRow
	for rows.Next() {
		r := scannedRow{mark: seriesMark{lane: lane}}
		var raw string
		if err := rows.Scan(&r.mark.component, &r.mark.key, &r.mark.instance, &r.mark.source, &r.s.ts, &raw, &r.top); err != nil {
			return nil, err
		}
		r.s.value = raw
		if lane == rules.LaneMetric {
			var f float64
			if _, err := fmt.Sscan(raw, &f); err != nil {
				return nil, fmt.Errorf("storage: watermark scan %s: %w", r.mark.key, err)
			}
			r.s.value = f
		}
		out = append(out, r)
	}
	e.wm.read.Add(int64(len(out)))
	return out, rows.Err()
}

// evalWatermark is the watermark candidate's component event pass: each
// lane scanned from the tick before's floor, its own series past their
// key's position evaluated on the rows read, and the positions moved on but
// for a key a evaluation failed on.
func (e *batchEvaluator) evalWatermark(ctx context.Context, keys map[string]bool) error {
	names := make([]string, 0, len(keys))
	for k := range keys {
		names = append(names, k)
	}
	owned := e.ownedKeys(ctx)
	carried := map[seriesMark]newestSample{}
	keyOf := map[seriesMark]OwnerKey{}
	var marks []seriesMark
	tops := map[rules.Lane]int64{}
	for _, lane := range []rules.Lane{rules.LaneMetric, rules.LaneProperty} {
		from := e.wm.from(lane)
		tops[lane] = from.floor()
		if len(names) == 0 {
			continue
		}
		rows, err := e.scanLane(ctx, lane, from.floor(), names)
		if err != nil {
			return err
		}
		for _, r := range rows {
			tops[lane] = max(tops[lane], r.top)
			if !owned.kept(rules.OwnerComponent, r.mark.component) {
				continue
			}
			k, err := e.owners.key(ctx, e.p.pool, r.mark.component)
			if err != nil {
				return err
			}
			if r.top <= from.through(k) {
				continue
			}
			carried[r.mark], keyOf[r.mark] = r.s, k
			marks = append(marks, r.mark)
		}
	}
	e.wm.admitted.Add(int64(len(marks)))
	slices.SortFunc(marks, compareMarks)
	failed := map[rules.Lane]map[OwnerKey]bool{rules.LaneMetric: {}, rules.LaneProperty: {}}
	err := e.evalAll(ctx, marks, evalOpts{carried: carried, failed: func(m seriesMark) { failed[m.lane][keyOf[m]] = true }})
	if err != nil {
		return err
	}
	for lane, top := range tops {
		e.wm.advance(lane, top, failed[lane])
	}
	return nil
}

// watermarkRecovery and dueMarkRecovery are what each durable work record
// does after a crash, as the report names it.
const (
	dueMarkRecovery = "due marks commit with the samples: a restarted owner drains every mark left, so a crash loses no evaluation; a lost wake-up costs a tick, then the mark is read from Postgres"
	wakeRecovery    = "the wakes are memory only, the due marks under them durable: a crash loses the wakes in flight and the restarted owner evaluates their marks from Postgres a tick later"
	wmRecovery      = "the watermark is memory only: a restarted owner starts from the newest rows and never evaluates a sample that landed before it started and was not yet evaluated, until its series lands again; a pipeline would persist each key's position on every drain (a write per drain, not per landing) or rescan a margin as the standard rules' reconcile does"
)
