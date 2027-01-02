package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// The pipeline's set-based evaluation (#3340, #3249, ADR-3359).
//
//   - Component event rules move off the ingest transaction to the tick: a
//     landing evaluates nothing (eventsDue) and leaves a durable due mark per
//     series a rule reads; the tick evaluates the carried samples, or reads the
//     marked series' newest sample in one statement per lane, by the same
//     per-sample decision and step as ingest (ruleEvaluator.evaluate), in one
//     transaction per batch.
//   - Calc rules (both tiers): the tick claims a batch of marks (SKIP
//     LOCKED), and per rule reads every marked owner's members and inputs,
//     and its output's current value, in one statement each (calcPrefetch),
//     reduces each owner in Go by the pure rules package (reduceWith over
//     the prefetched rows), and writes the batch's state rows in one
//     statement per table, its outputs in one call per rule, and spends its
//     marks in one statement, one commit a batch. A rule the set path does
//     not cover (a fold, a windowed input, a property output) computes each
//     owner by today's path inside the same batch.
//   - The sweep acts on a batch of due streaks, and evaluates a batch of
//     due systems, in one transaction each batch (sweepStreakIn,
//     evaluateSystemRulesIn).
//
// A batch that fails is rolled back whole and its work done again by
// today's per-mark path, so one bad mark costs a batch its batching, never
// its outcome. The fingerprint skip passes over an owner (a calc rule's, or
// a system whose rules hold no streak) whose inputs hash as they did when it
// was last evaluated, and counts it.

// ingestEvents is what a landing does about the component event rules
// reading its samples (#3309): by default it writes their series' due marks in
// its own transaction and evaluates nothing, the pipeline evaluating them on the
// tick (eventsDue). eventsEvaluated is the bench's per-mark-serial reference,
// which evaluates each sample in the landing's transaction, holding the rule rows
// FOR SHARE (observe).
type ingestEvents int

const (
	eventsDue ingestEvents = iota
	eventsEvaluated
)

type ingestEventsKey struct{}

// withIngestEvents is ctx with its landings doing what mode says.
func withIngestEvents(ctx context.Context, mode ingestEvents) context.Context {
	return context.WithValue(ctx, ingestEventsKey{}, mode)
}

func ingestEventsOf(ctx context.Context) ingestEvents {
	m, _ := ctx.Value(ingestEventsKey{}).(ingestEvents)
	return m
}

// ingestRuleEvaluator is the evaluator a landing evaluates its samples with: nil
// unless the landing is the reference that evaluates at ingest, so a landing
// takes no rule row and evaluates nothing.
func (p *PG) ingestRuleEvaluator(ctx context.Context, tx pgx.Tx, keys []string) (*ruleEvaluator, error) {
	if ingestEventsOf(ctx) != eventsEvaluated {
		return nil, nil
	}
	return p.newRuleEvaluator(ctx, tx, keys)
}

// seriesMark is one series a component event rule reads, marked by a
// landing for the tick to evaluate.
type seriesMark struct {
	lane                             rules.Lane
	component, key, instance, source string
}

type batchEvaluator struct {
	p    *PG
	opts EvaluatorOptions

	mu        sync.Mutex
	evaluated map[seriesMark]time.Time // each series' newest sample evaluated
	prints    map[string]remembered    // owner fingerprints, by kind|rule|owner
	now       func() time.Time         // the clock fingerprints age by

	keyMap *evalKeyMap                 // the in-memory evaluation key map
	inbox  map[seriesMark]newestSample // wakes received, for the next tick
	oprint *ownerPrints                // the owner skip's memory
	wakeCounters
}

func newBatchEvaluator(p *PG, o EvaluatorOptions) *batchEvaluator {
	e := &batchEvaluator{p: p, opts: o, evaluated: map[seriesMark]time.Time{}, prints: map[string]remembered{}, now: o.Now,
		keyMap: newEvalKeyMap(), inbox: map[seriesMark]newestSample{}, oprint: newOwnerPrints()}
	if e.now == nil {
		e.now = time.Now
	}
	p.watchEvalMoves(func(mv evalMove) {
		e.keyMap.moved(mv)
		e.oprint.moved(mv)
	})
	return e
}

// Start builds the eval-key map.
func (e *batchEvaluator) Start(ctx context.Context) error {
	return e.keyMap.build(ctx, e.p.pool)
}

// Stats is the eval-key map's and the wakes' figures.
func (e *batchEvaluator) Stats() EvaluatorStats {
	w := e.wakeCounters.report()
	w.DueMarkRows = e.p.dueRows.Load()
	return EvaluatorStats{EvalKeyMap: e.keyMap.report(), Wakes: w, Recovery: wakeRecovery}
}

// ---- component event rules, at the tick ----

// newestSample is a marked series' newest stored sample.
//
// prior is the samples of the series before it that one landing batch carried
// (a port down then up in one batch), oldest first, for the tick to evaluate in
// order before it (#3309); empty for a sample read from Postgres. unparked is
// whether the landing found the series' mark parked (Wake.Unparked), which the
// owner skip never passes over.
type newestSample struct {
	ts       time.Time
	value    any
	prior    []newestSample
	unparked bool
	// managedBy is the managing component (its id) that reported the
	// series' newest sample, "" for the owner's own; read from the database
	// with the sample (#3633), never carried by a wake.
	managedBy string
}

// all is the series' carried samples in timestamp order, the newest last.
func (n newestSample) all() []newestSample {
	out := make([]newestSample, 0, len(n.prior)+1)
	out = append(out, n.prior...)
	return append(out, newestSample{ts: n.ts, value: n.value})
}

// mergeSamples is two sets of one series' carried samples as one: in timestamp
// order, arrival order within a timestamp, the newest last.
func mergeSamples(a, b newestSample) newestSample {
	all := append(a.all(), b.all()...)
	slices.SortStableFunc(all, func(x, y newestSample) int { return x.ts.Compare(y.ts) })
	last := all[len(all)-1]
	last.prior = all[:len(all)-1]
	last.unparked = a.unparked || b.unparked
	return last
}

// evaluateAll evaluates marks a batch a transaction (evaluateBatch); a batch that
// fails is evaluated again one series a transaction. A series whose own
// evaluation fails keeps its mark, moved to the back of the backstop's queue
// (requeueDue), so marks that keep failing never hold the head of its read.
func (e *batchEvaluator) evaluateAll(ctx context.Context, marks []seriesMark, o evaluateOpts) error {
	for batch := range slices.Chunk(marks, e.opts.BatchSize) {
		if err := e.evaluateBatch(ctx, batch, o); err != nil {
			if ctx.Err() != nil {
				return err
			}
			slog.Warn("a batch of event rule evaluations failed; evaluated one series a transaction", "facility", "rules", "error", err.Error())
			var failed []seriesMark
			for _, m := range batch {
				if err := e.evaluateOne(ctx, m, o); err != nil {
					e.p.evaluateFailed.Add(1)
					failed = append(failed, m)
					slog.Warn("event rule evaluation failed; the series is evaluated again on a later tick", "facility", "rules",
						"component", m.component, "key", m.key, "error", err.Error())
				}
			}
			if err := requeueDue(ctx, e.p.pool, failed); err != nil {
				slog.Warn("failed event rule evaluations could not be requeued; their marks stay where they were", "facility", "rules", "error", err.Error())
			}
		}
	}
	return nil
}

// newestOf reads the newest stored sample of every series in marks: one
// statement per lane. A sample a service reported counts only while the link it
// came through stands (linkStandsSQL). Of what was reported it reads the
// provenances a landing marks (observed, and a calc rule's calculated output),
// and a series that exists only by hand reads the value set on the empty instance
// (ADR-4549); where a series is reported too, the evaluation puts that value
// over the reading (handSet). An intended value is never read, even when it is
// the newest row under the series' source.
func (e *batchEvaluator) newestOf(ctx context.Context, tx pgx.Tx, marks []seriesMark) (map[seriesMark]newestSample, error) {
	out := map[seriesMark]newestSample{}
	for _, lane := range []rules.Lane{rules.LaneMetric, rules.LaneProperty} {
		var comps, keys, insts, srcs []string
		for _, m := range marks {
			if m.lane == lane {
				comps, keys, insts, srcs = append(comps, m.component), append(keys, m.key), append(insts, m.instance), append(srcs, m.source)
			}
		}
		if len(comps) == 0 {
			continue
		}
		var sql string
		if lane == rules.LaneMetric {
			days, err := e.p.metricLane(ctx, tx)
			if err != nil {
				return nil, err
			}
			sql = `select distinct on (s.owner_id, t.name, s.instance, s.source) s.owner_id::text, t.name, s.instance, s.source, n.ts, n.value::text, coalesce(s.upstream_component_id::text, '')
				from unnest($1::uuid[], $2::text[], $3::text[], $4::text[]) as k(c, key, inst, src)
				join metric_type_in_effect() t on t.name = k.key
				join metric_series s on s.owner_id = k.c and s.owner_kind = 'component' and s.metric_type_id = t.id and s.instance = k.inst and s.source = k.src
					and s.provenance in ('observed', 'calculated')
				cross join lateral (` + metricNewestSQL("s.id", days) + `) n
				where ` + seriesStandsSQL("s", "n.ts") + `
				order by s.owner_id, t.name, s.instance, s.source, n.ts desc`
		} else {
			sql = `select k.c::text, t.name, k.inst, k.src, s.ts, s.value #>> '{}', coalesce(s.upstream_component_id::text, '')
				from unnest($1::uuid[], $2::text[], $3::text[], $4::text[]) as k(c, key, inst, src)
				join property_type_in_effect() t on t.name = k.key
				cross join lateral ((select p.ts, p.value, p.upstream_component_id from property p
					where p.component_id = k.c and p.property_type_id = t.id and p.instance = k.inst and p.source = k.src
						and p.provenance in ('observed', 'calculated') and ` + rowStandsSQL("p", rules.OwnerComponent) + `
					order by p.ts desc, p.id desc limit 1)
					union all
					-- A series that exists only by hand (handSeriesSQL).
					(select h.ts, h.value, h.upstream_component_id from (` + handSetSQL("component_id", "k.c", "t.id") + `) h
					where k.inst = '' and h.source = k.src)
					limit 1) s`
		}
		rows, err := tx.Query(ctx, sql, comps, keys, insts, srcs)
		if err != nil {
			return nil, fmt.Errorf("storage: newest marked samples: %w", err)
		}
		for rows.Next() {
			var m seriesMark
			var n newestSample
			var raw string
			if err := rows.Scan(&m.component, &m.key, &m.instance, &m.source, &n.ts, &raw, &n.managedBy); err != nil {
				rows.Close()
				return nil, err
			}
			m.lane = lane
			n.value = raw
			if lane == rules.LaneMetric {
				var f float64
				if _, err := fmt.Sscan(raw, &f); err != nil {
					rows.Close()
					return nil, fmt.Errorf("storage: newest marked sample %s: %w", m.key, err)
				}
				n.value = f
			}
			out[m] = n
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// due is the marks whose newest sample is newer than the last one evaluated, or
// was woken to be evaluated whatever was before (Wake.Unparked).
func (e *batchEvaluator) due(marks []seriesMark, newest map[seriesMark]newestSample) []seriesMark {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []seriesMark
	for _, m := range marks {
		n, ok := newest[m]
		if ok && (n.unparked || n.ts.After(e.evaluated[m])) {
			out = append(out, m)
		}
	}
	return out
}

func (e *batchEvaluator) noteEvaluated(m seriesMark, ts time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if ts.After(e.evaluated[m]) {
		e.evaluated[m] = ts
	}
}

func markKeys(marks []seriesMark) []string {
	var keys []string
	for _, m := range marks {
		keys = append(keys, m.key)
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

// evaluateOpts are what a batch's evaluation is given beyond its marks: the
// newest samples it need not read (carried: a wake's), the durable marks it
// spends in its transaction, and whether it records what each series was
// evaluated at for the owner skip.
type evaluateOpts struct {
	carried map[seriesMark]newestSample
	spend   map[seriesMark]time.Time
	prints  bool
	// anyway is the marks that ask to be evaluated whatever was before.
	anyway map[seriesMark]bool
	// suffix is what a series' print holds beyond its value: the variables a
	// rule on it reads, resolved (variableSuffixes).
	suffix map[seriesMark]string
}

// evaluateBatch evaluates a batch of marked series in one transaction.
func (e *batchEvaluator) evaluateBatch(ctx context.Context, marks []seriesMark, o evaluateOpts) error {
	ctx, done := beginEval(ctx, EvalComponentEvent)
	evalVisited(ctx, len(marks))
	defer done()
	tx, err := e.p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if h := e.p.batchHook; h != nil {
		if err := h("series"); err != nil {
			return err
		}
	}
	newest := map[seriesMark]newestSample{}
	var read []seriesMark
	for _, m := range marks {
		if s, ok := o.carried[m]; ok {
			newest[m] = s
		} else {
			read = append(read, m)
		}
	}
	if len(read) > 0 {
		got, err := e.newestOf(ctx, tx, read)
		if err != nil {
			return err
		}
		maps.Copy(newest, got)
	}
	for m := range o.anyway {
		if s, ok := newest[m]; ok {
			s.unparked = true
			newest[m] = s
		}
	}
	if h := e.p.batchHook; h != nil {
		if err := h("read"); err != nil {
			return err
		}
	}
	todo := e.due(marks, newest)
	passed, waited := map[seriesMark]bool{}, map[seriesMark]bool{}
	spend := map[seriesMark]time.Time{}
	for _, m := range marks {
		if ts, ok := o.spend[m]; ok {
			spend[m] = ts
		}
	}
	settled := map[seriesMark]bool{}
	var lost map[seriesMark][]string
	var unruled []seriesMark
	// evaluated is the series whose marks were locked and then evaluated.
	evaluated := map[seriesMark]bool{}
	if len(todo) > 0 {
		ev, err := e.p.newRuleEvaluator(ctx, tx, markKeys(todo))
		if err != nil {
			return err
		}
		if ev == nil {
			unruled = todo
		}
		if ev != nil {
			// The marks after the rule rows, before any health lock (lockDue).
			locked, err := lockDue(ctx, tx, spend)
			if err != nil {
				return err
			}
			ev.newestKnown = true
			if ev.lost, err = readLostPorts(ctx, tx, todo, newest); err != nil {
				return err
			}
			// Every transition's recompute waits for the one below, so the
			// batch takes its health locks once, in their order (#3489).
			hctx, deferred := deferHealth(ctx)
			writes := &streakWrites{}
			jctx := context.WithValue(hctx, streakWritesKey{}, writes)
			jctx, tb := withTransitions(jctx)
			if err := ev.prepare(jctx, tx, todo, writes); err != nil {
				return err
			}
			gone, err := e.checkNewest(ctx, tx, todo, o.carried, newest, passed)
			if err != nil {
				return err
			}
			for _, m := range todo {
				if gone[m] {
					unruled = append(unruled, m)
					continue
				}
				ev.waited = false
				n := newest[m]
				// Each sample the landing carried for the series is evaluated in
				// order, against the streak the one before it left, as an
				// ingest evaluated them; the newest is the last. A series a later
				// landing passed is evaluated on that newest alone.
				var prior []newestSample
				if !passed[m] {
					prior = o.carried[m].prior
				}
				for _, smp := range append(slices.Clone(prior), newestSample{ts: n.ts, value: n.value}) {
					mctx := jctx
					steps, pending := 0, false
					if o.prints {
						mctx = context.WithValue(jctx, stepRecorderKey{}, func(next rules.Streak) {
							steps++
							pending = pending || next.Pending != rules.Hold
						})
					}
					writes.inputAt = smp.ts
					evaluated, err := ev.judge(mctx, tx, m.lane, m.component, m.key, m.instance, m.source, n.managedBy, smp.ts, smp.value)
					if err != nil {
						return err
					}
					for _, id := range evaluated {
						ev.judged[id] = true
					}
					settled[m] = steps > 0 && !pending
				}
				waited[m] = ev.waited
				evaluated[m] = locked[m] && !ev.waited
			}
			lost = ev.lost
			if err := e.p.flushComponentTransitions(hctx, tx, tb); err != nil {
				return err
			}
			if err := deferred.flush(ctx, e.p, tx); err != nil {
				return err
			}
			if err := writes.flushStreaks(jctx, tx); err != nil {
				return err
			}
			if err := ev.stampJudged(jctx, tx); err != nil {
				return err
			}
		}
	}
	// A series with a sample was looked at, evaluated or not: a mark a write of
	// a link left stays until it is evaluated. One with no sample, or no rule
	// left to read it, is spent.
	saw := map[seriesMark]passRead{}
	for _, m := range marks {
		if _, ok := newest[m]; ok {
			saw[m] = passRead{evaluated: evaluated[m], ports: lost[m]}
		}
	}
	for _, m := range unruled {
		delete(saw, m)
	}
	if err := spendDue(ctx, tx, spend, saw); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	for _, m := range todo {
		// One a rule waits on is evaluated again on the same sample.
		if waited[m] {
			e.oprint.forget(m)
			continue
		}
		e.noteEvaluated(m, newest[m].ts)
		if o.prints && e.oprint != nil {
			e.oprint.remember(m, sampleText(newest[m].value)+o.suffix[m], settled[m])
		}
	}
	return nil
}

// checkNewest reads again, under the series' locks, the newest sample of each
// series to evaluate that a wake carried or a service reported.
//
// A carried sample a later landing has passed is history and decides nothing:
// the series is evaluated on its newest stored sample in its place (passed).
// The newer sample cannot be left to a mark of its own: a landing whose value
// did not change writes no mark and sends no wake (dueMarkOnChangeSQL), so this
// evaluation may be the only one the series gets (#3476).
//
// A sample a service reported counts only while its link stands (newestOf).
// One with no newest now lost its link after it was read, and is not evaluated:
// what it raised would stand on a record that is no longer about the component
// (#3820). Under the locks this read sees every end that has let go of what the
// record held (heldByLeft).
func (e *batchEvaluator) checkNewest(ctx context.Context, tx pgx.Tx, todo []seriesMark, carried, newest map[seriesMark]newestSample, passed map[seriesMark]bool) (gone map[seriesMark]bool, err error) {
	var ask []seriesMark
	for _, m := range todo {
		if _, ok := carried[m]; ok || newest[m].managedBy != "" {
			ask = append(ask, m)
		}
	}
	if len(ask) == 0 {
		return nil, nil
	}
	got, err := e.newestOf(ctx, tx, ask)
	if err != nil {
		return nil, err
	}
	gone = map[seriesMark]bool{}
	for _, m := range ask {
		g, ok := got[m]
		switch {
		case !ok:
			gone[m] = true
		case g.ts.After(newest[m].ts), g.ts.Before(newest[m].ts.Add(-time.Millisecond)):
			// A later landing passed it, or its link ended and another record
			// still says something older. The database keeps a time to the
			// microsecond.
			newest[m], passed[m] = g, true
		default:
			// The sample stands; its observer is the series'.
			c := newest[m]
			c.managedBy = g.managedBy
			newest[m] = c
		}
	}
	return gone, nil
}

// evaluateOne evaluates one marked series in a transaction of its own, the
// sample's failure its own (ruleEvaluator.observe): the fallback of a
// failed batch.
func (e *batchEvaluator) evaluateOne(ctx context.Context, m seriesMark, o evaluateOpts) error {
	// Evaluated on its own, the series moves on past what an earlier batch
	// remembered of it for the owner skip.
	e.oprint.forget(m)
	tx, err := e.p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	newest, err := e.newestOf(ctx, tx, []seriesMark{m})
	if err != nil {
		return err
	}
	// The mark is spent in the evaluation's own transaction, and only by it: a
	// failure leaves it (#3341).
	var saw map[seriesMark]passRead
	spend := func() error {
		if ts, ok := o.spend[m]; ok {
			return spendDue(ctx, tx, map[seriesMark]time.Time{m: ts}, saw)
		}
		return nil
	}
	if s, ok := newest[m]; ok && (o.anyway[m] || o.carried[m].unparked) {
		s.unparked = true
		newest[m] = s
	}
	if len(e.due([]seriesMark{m}, newest)) == 0 {
		if _, ok := newest[m]; ok {
			saw = map[seriesMark]passRead{m: {}}
		}
		if err := spend(); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	ev, err := e.p.newRuleEvaluator(ctx, tx, []string{m.key})
	if err != nil {
		return err
	}
	if ev == nil {
		if err := spend(); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	// The mark after the rule rows, before any health lock (lockDue).
	var locked map[seriesMark]bool
	if ts, ok := o.spend[m]; ok {
		if locked, err = lockDue(ctx, tx, map[seriesMark]time.Time{m: ts}); err != nil {
			return err
		}
	}
	if newest[m].managedBy != "" {
		if err := ev.lockMarkSeries(ctx, tx, []seriesMark{m}); err != nil {
			return err
		}
		if gone, err := e.checkNewest(ctx, tx, []seriesMark{m}, nil, newest, map[seriesMark]bool{}); err != nil {
			return err
		} else if gone[m] {
			saw = nil
			if err := spend(); err != nil {
				return err
			}
			return tx.Commit(ctx)
		}
	}
	n := newest[m]
	// The series is decided on the newest sample read above, as a batch decides
	// its series, with no second look for a newer one: a sample landing since
	// with the same value wrote no mark and sent no wake, so passing the series
	// over here would leave it unevaluated (#3476); one with another value has
	// its own mark.
	ev.newestKnown = true
	if ev.lost, err = readLostPorts(ctx, tx, []seriesMark{m}, newest); err != nil {
		return err
	}
	// evaluate, not observe: observe swallows a rule's failure (an ingest is
	// never refused for a rule's sake), which here would note the series
	// evaluated and lose the evaluation of a sample that may never land again (a
	// property value the transition guard then holds unchanged). A failure
	// is the caller's to retry.
	ctx, done := beginEval(ctx, EvalComponentEvent)
	defer done()
	evalVisited(ctx, 1)
	judged, err := ev.judge(ctx, tx, m.lane, m.component, m.key, m.instance, m.source, n.managedBy, n.ts, n.value)
	if err != nil {
		return err
	}
	for _, id := range judged {
		ev.judged[id] = true
	}
	if err := ev.stampJudged(ctx, tx); err != nil {
		return err
	}
	saw = map[seriesMark]passRead{m: {evaluated: locked[m] && !ev.waited, ports: ev.lost[m]}}
	if err := spend(); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	if !ev.waited {
		e.noteEvaluated(m, n.ts)
	}
	return nil
}

// evaluateSystems evaluates the due systems a batch a transaction, in id
// order, so two batches take the systems' locks in one order.
func (e *batchEvaluator) evaluateSystems(ctx context.Context, ids []string, now time.Time) {
	ids = slices.Clone(ids)
	slices.Sort(ids)
	for batch := range slices.Chunk(ids, e.opts.BatchSize) {
		if err := e.evaluateSystemBatch(ctx, batch, now); err != nil {
			if ctx.Err() != nil {
				return
			}
			// The serial pass moves each system on (it may clear what the last
			// batch left standing), so what the batch remembered of them is no
			// longer what they were last evaluated at.
			forget := make(map[string]string, len(batch))
			for _, id := range batch {
				forget[id] = ""
			}
			e.remember("system", "", forget)
			e.p.evaluateSystemsSerially(ctx, batch, now)
		}
	}
}

func (e *batchEvaluator) evaluateSystemBatch(ctx context.Context, ids []string, now time.Time) error {
	ctx, done := beginEval(ctx, EvalSystemEvent)
	defer done()
	evalVisited(ctx, len(ids))
	tx, err := e.p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	prints, err := systemPrints(ctx, tx, e.p, ids, now, e.p.standardKeys.variables())
	if err != nil {
		return err
	}
	writes := &streakWrites{}
	ctx = context.WithValue(ctx, streakWritesKey{}, writes)
	evaluated := map[string]string{}
	var todo []string
	for _, id := range ids {
		fp, printed := prints[id]
		if printed && e.unchanged("system", "", id, fp) {
			evalSkipped(ctx)
			continue
		}
		todo = append(todo, id)
		// Evaluated with no fingerprint (a firing, a mark, a streak that has
		// come due): what it was last evaluated at is no longer known, so
		// none is kept.
		evaluated[id] = fp
	}
	// The batch's systems are read, evaluated and written as one: a read of
	// each kind once, not once a system (evaluateSystemRulesBatchIn).
	if err := e.p.evaluateSystemRulesBatchIn(ctx, tx, todo, now); err != nil {
		return err
	}
	if err := writes.flushStreaks(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	e.remember("system", "", evaluated)
	return nil
}

// systemPrintSQL is the statement systemPrints runs ($1 the systems, $2 now):
// each eligible system's raw fingerprint. Its members are every component in
// the system, each with the slot and route it has or with none, because a rule
// reads them all through members and the ones in no slot through unslotted
// (#3696). The newest observed or calculated value of a member's key is read
// one series at a time through property_series_idx (the key's instances walked
// by a skip scan, then the newest row of each), so what it reads grows with
// the series a system has, never with their history (#3591).
// Sorting the history of every series for its newest row cost more as history
// grew, and the print skipped almost nothing.
const systemPrintSQL = `select s.id::text, coalesce(s.standard_id::text, '') || '|' ||
		(select coalesce(string_agg(r.id::text || ':' || r.version || ':' || r.updated_at::text, ',' order by r.id), '') from system_event_rule r) || '|' ||
		(select coalesce(string_agg(b.id::text || ':' || b.updated_at::text, ',' order by b.id), '') from system_event_rule_binding b
			where b.platform or b.system_id = s.id or b.standard_id = s.standard_id) || '|' ||
		coalesce((select string_agg(m.upstream_component_id::text || '/' || c.name || '/' || coalesce(sa.slot_id::text, '') || '/' || coalesce(sa.route_instance, ''), ','
				order by m.upstream_component_id, sa.slot_id)
			from membership_relationship m join component c on c.id = m.upstream_component_id
			left join slot_fill sa on sa.membership_relationship_id = m.id
			where m.downstream_system_id = s.id and m.upstream_component_id is not null), '') || '|' ||
		coalesce((select string_agg(a.upstream_component_id::text || '/' || k.name || '/' || i.instance || '=' || coalesce(x.v, ''), ','
				order by a.upstream_component_id, k.name, i.instance)
			from membership_relationship a
			cross join (select t.id, t.name from property_type_in_effect() t where t.name in (select key from system_event_rule_read)) k
			cross join lateral (
				with recursive i(instance) as (
					(select p.instance from property p where p.component_id = a.upstream_component_id and p.property_type_id = k.id order by p.instance limit 1)
					union all
					select (select p.instance from property p where p.component_id = a.upstream_component_id and p.property_type_id = k.id and p.instance > i.instance order by p.instance limit 1)
					from i where i.instance is not null)
				select instance from i where instance is not null) i
			cross join lateral (
				select p.value #>> '{}' as v from property p
				where p.component_id = a.upstream_component_id and p.property_type_id = k.id and p.instance = i.instance
				  and p.provenance in ('observed', 'calculated')
				order by p.ts desc, p.id desc limit 1) x
			where a.downstream_system_id = s.id and a.upstream_component_id is not null), '')
	from system s
	where s.id = any($1::uuid[])
	  and not exists (select 1 from system_event_rule_state st where st.system_id = s.id and (st.due_at is null or st.due_at <= $2))
	  and not exists (select 1 from system_event_rule_firing f where f.system_id = s.id)
	  and not exists (select 1 from system_event_rule_due d where d.system_id = s.id)`

// systemPrints fingerprints each system the skip may pass over: what its
// rules read (its members and their slots, and each member's newest value of
// every key a system event rule reads, by member, key and instance), its
// standard, and the rules' versions. What else a rule reads (the system's own
// values, a child system's, its members' alarms, a quorum, an override, the
// choice in use) leaves a durable mark when it changes, so it needs no place
// here. A system holding a firing, a durable mark or a streak that has
// come due (or has no due time yet) is not fingerprinted: its evaluation
// turns on time or on a write the skip cannot see. A pending streak that has
// not come due is: with what its rules read unchanged, evaluating it again
// would only hold the streak, so it is passed over until its due time (#3356).
// What the rules read of the variables, resolved down each system's cascade, is
// in the fingerprint, one statement for the batch and none while no rule reads
// a variable. A value set by hand is not in it: setting or clearing one leaves
// a durable mark (rerunHandSystems).
func systemPrints(ctx context.Context, tx pgx.Tx, p *PG, ids []string, now time.Time, variables []string) (map[string]string, error) {
	// Postgres prices the skip scan far above what it costs and, with its
	// default on, compiles the statement to match: more time than the read
	// itself. The batch's statements are short reads, so none is compiled.
	if _, err := tx.Exec(ctx, `set local jit = off`); err != nil {
		return nil, fmt.Errorf("storage: system fingerprints: %w", err)
	}
	rows, err := tx.Query(ctx, systemPrintSQL, ids, now)
	if err != nil {
		return nil, fmt.Errorf("storage: system fingerprints: %w", err)
	}
	defer rows.Close()
	raws := map[string]string{}
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		raws[id] = raw
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var vars map[string]string
	if len(raws) > 0 {
		var err error
		if vars, err = variablePrints(ctx, tx, nil, slices.Collect(maps.Keys(raws)), variables); err != nil {
			return nil, err
		}
	}
	mets, err := metricPrints(ctx, tx, p, slices.Collect(maps.Keys(raws)), slices.Collect(maps.Keys(p.standardKeys.reads())))
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(raws))
	for id, raw := range raws {
		out[id] = ownerPrint(raw + "|" + vars[id] + "|" + mets[id])
	}
	return out, nil
}

// metricPrints is, for each system, its members' newest value of each key a
// rule reads that is a live metric, by member, key and instance, for a
// fingerprint to hold: a metric crossing a threshold moves no property, and
// its mark must not be passed over (#3608). Read the way the evaluation reads
// metrics (addMetricMemberValues), one statement for the batch; a key that
// is no metric reads nothing.
func metricPrints(ctx context.Context, tx pgx.Tx, p *PG, systems, keys []string) (map[string]string, error) {
	out := map[string]string{}
	if len(systems) == 0 || len(keys) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `select downstream_system_id::text, upstream_component_id::text from membership_relationship
		where downstream_system_id = any($1::uuid[]) and upstream_component_id is not null`, systems)
	if err != nil {
		return nil, fmt.Errorf("storage: system fingerprint members: %w", err)
	}
	members := map[string][]string{}
	var comps []string
	for rows.Next() {
		var sys, comp string
		if err := rows.Scan(&sys, &comp); err != nil {
			rows.Close()
			return nil, err
		}
		members[sys] = append(members[sys], comp)
		comps = append(comps, comp)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	values := map[string]map[string]map[string]string{}
	if err := p.addMetricMemberValues(ctx, tx, values, comps, keys); err != nil {
		return nil, err
	}
	for sys, cs := range members {
		slices.Sort(cs)
		var b strings.Builder
		for _, c := range slices.Compact(cs) {
			for _, k := range slices.Sorted(maps.Keys(values[c])) {
				for _, inst := range slices.Sorted(maps.Keys(values[c][k])) {
					b.WriteString(c + "/" + k + "/" + inst + "=" + values[c][k][inst] + ",")
				}
			}
		}
		out[sys] = b.String()
	}
	return out, nil
}

func ownerPrint(raw string) string {
	h := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(h[:])
}

// remembered is a fingerprint and when it was taken.
type remembered struct {
	fp string
	at time.Time
}

// fingerprintTTL is about how long a remembered fingerprint stands: an owner
// is evaluated at least about this often whatever its inputs do, so the
// calc output refresh (calcOutputRefresh) still reaches an owner the skip
// would otherwise leave alone. Each owner's is spread over +-25% of it by
// its key, so a fleet whose fingerprints were taken together does not expire
// together.
const fingerprintTTL = time.Hour

// calcPrintTTL is fingerprintTTL for a calc rule's owner, at its longest under
// calcMarkRecheck, so a landing that marks a steady owner to be worked out
// again is never passed over by the skip (#4268).
const calcPrintTTL = 16 * time.Minute

// printTTL is the key's span: its kind's TTL scaled to between three
// quarters and five quarters by a hash of the key.
func printTTL(kind, key string) time.Duration {
	ttl := fingerprintTTL
	if kind == "calc" {
		ttl = calcPrintTTL
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	return ttl*3/4 + time.Duration(h.Sum64()%uint64(ttl/2))
}

// unchanged is whether an owner's fingerprint is the one it was last
// evaluated at, still within its span.
func (e *batchEvaluator) unchanged(kind, rule, owner, fp string) bool {
	key := kind + "|" + rule + "|" + owner
	e.mu.Lock()
	defer e.mu.Unlock()
	p, ok := e.prints[key]
	if !ok || p.fp != fp {
		return false
	}
	if e.now().Sub(p.at) >= printTTL(kind, key) {
		delete(e.prints, key)
		return false
	}
	return true
}

// remember records the fingerprints owners were evaluated at, once their
// batch committed; an empty one forgets the owner's (it was evaluated at
// inputs no fingerprint named).
func (e *batchEvaluator) remember(kind, rule string, prints map[string]string) {
	at := e.now()
	e.mu.Lock()
	defer e.mu.Unlock()
	for owner, fp := range prints {
		if fp == "" {
			delete(e.prints, kind+"|"+rule+"|"+owner)
			continue
		}
		e.prints[kind+"|"+rule+"|"+owner] = remembered{fp, at}
	}
}

// ---- calc rules ----

// serveBatches serves the due marks of holding, a batch a transaction, in
// rounds of a batch of the component tier's then one of the system tier's,
// until neither has one due or until has passed (#3419). The first round
// always runs and computes at least one claim of each tier (neither tier
// waits a tick on the other); every batch stops between claims once until
// has passed, leaving the rest pending, so a pass runs past until by at most
// one claim (one of each tier in the first round).
func (e *batchEvaluator) serveBatches(ctx context.Context, holding heldKeys, until time.Time) (served, deferred int, err error) {
	held := map[calcTier][]string{}
	for first := true; first || time.Now().Before(until); first = false {
		moved := false
		for _, t := range []calcTier{componentCalc, systemCalc} {
			if !first && pastBudget(until) {
				break
			}
			s, d, h, err := e.serveTierBatch(ctx, t, holding, held[t], e.opts.BatchSize, until)
			if err != nil {
				return served, deferred, err
			}
			held[t] = append(held[t], h...)
			served, deferred = served+s, deferred+d
			moved = moved || s+d > 0 || len(h) > 0
		}
		if !moved {
			break
		}
	}
	return served, deferred, nil
}

type calcClaim struct{ rule, owner string }

// serveTierBatch claims up to n due marks of one tier and serves them in one
// transaction, rule by rule. It returns what it served and deferred, and the
// rules a rule write holds (their marks are passed over for the pass).
func (e *batchEvaluator) serveTierBatch(ctx context.Context, t calcTier, holding heldKeys, held []string, n int, until time.Time) (served, deferred int, heldNow []string, err error) {
	kind := EvalComponentCalc
	if t.kind == systemCalc.kind {
		kind = EvalSystemCalc
	}
	ctx, done := beginEval(ctx, kind)
	defer done()
	tx, err := e.p.pool.BeginTx(ctx, trendTxOptions)
	if err != nil {
		return 0, 0, nil, fmt.Errorf("storage: begin calc batch: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if held == nil {
		held = []string{} // an empty array: a nil one is NULL, which passes over every mark
	}
	var claims []calcClaim
	if holding.keep != nil {
		claims, err = claimHeldMarks(ctx, tx, t, holding, held, n)
	} else {
		sql, args := batchClaimSQL(t, holding, held, n)
		claims, err = scanClaims(tx.Query(ctx, sql, args...))
	}
	if err != nil {
		return 0, 0, nil, err
	}
	claims, rekeyed, err := dropStaleKeyed(ctx, tx, t, holding, claims)
	if err != nil {
		return 0, 0, nil, err
	}
	evalVisited(ctx, len(claims))
	if len(claims) == 0 {
		if rekeyed > 0 {
			if err := tx.Commit(ctx); err != nil {
				return 0, 0, nil, fmt.Errorf("storage: commit re-keyed calc marks: %w", err)
			}
		}
		return 0, 0, nil, nil
	}
	var order []string
	byRule := map[string][]string{}
	for _, c := range claims {
		if byRule[c.rule] == nil {
			order = append(order, c.rule)
		}
		byRule[c.rule] = append(byRule[c.rule], c.owner)
	}
	if h := e.p.batchHook; h != nil {
		if err := h("calc"); err != nil {
			return e.fallback(ctx, tx, holding, claims, err)
		}
	}
	spent := 0
	failed := map[calcClaim]error{}
	var prints []func()
	// The batch stops at its pass's budget between claims (#3419): a claim not
	// reached stays pending, unspent, for the next pass, so a pass runs over
	// its budget by at most one claim. The first is always computed.
	computed := 0
	for _, ruleID := range order {
		if pastBudget(until) && computed > 0 {
			break
		}
		r, err := readCalcRuleSQL(ctx, tx, calcRuleSelect(t)+` where c.id::text = $1 for share of c skip locked`, ruleID)
		if errors.Is(err, ErrCalcRuleNotFound) {
			heldNow = append(heldNow, ruleID)
			continue
		}
		if err != nil {
			return e.fallback(ctx, tx, holding, claims, err)
		}
		done, fails, remember, err := e.computeRule(ctx, tx, t, r, byRule[ruleID], until, &computed)
		if err != nil {
			return e.fallback(ctx, tx, holding, claims, err)
		}
		// The rule's marks are spent before the next rule computes: an output a
		// later rule of the batch writes may mark this one again, and a mark
		// still standing would take that in and be spent with it (#4268).
		if len(done) > 0 {
			if _, err := tx.Exec(ctx, `delete from `+t.pending+` where rule_id = $1::uuid and `+t.ownerCol+` = any($2::uuid[])`, ruleID, done); err != nil {
				return e.fallback(ctx, tx, holding, claims, fmt.Errorf("storage: spend calc marks: %w", err))
			}
			spent += len(done)
		}
		for o, ferr := range fails {
			failed[calcClaim{ruleID, o}] = ferr
		}
		if remember != nil {
			prints = append(prints, remember)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return e.fallback(ctx, tx, holding, claims, err)
	}
	for _, remember := range prints {
		remember()
	}
	// A mark whose computation failed is pushed back, as today's are.
	for c, ferr := range failed {
		r, err := e.p.GetCalcRule(ctx, t.kind, c.rule)
		if err != nil {
			return spent, len(failed), heldNow, err
		}
		if err := e.p.deferCalcMark(ctx, *r, calcOwner{kind: t.kind, id: c.owner}, ferr); err != nil {
			return spent, len(failed), heldNow, err
		}
	}
	return spent, len(failed), heldNow, nil
}

// scanClaims reads a claim's rows.
func scanClaims(rows pgx.Rows, err error) ([]calcClaim, error) {
	if err != nil {
		return nil, fmt.Errorf("storage: claim calc marks: %w", err)
	}
	defer rows.Close()
	var claims []calcClaim
	for rows.Next() {
		var c calcClaim
		if err := rows.Scan(&c.rule, &c.owner); err != nil {
			return nil, err
		}
		claims = append(claims, c)
	}
	return claims, rows.Err()
}

// staleKeySQL re-keys, among the claimed marks ($1 rules, $2 components, the
// rows' pairs), those whose carried key is not the one their owner resolves
// to now, and returns them. It probes the claimed pairs only.
func staleKeySQL(t calcTier) string {
	key := evalKeySQL("'"+t.kind+"'", "p.component_id", "null::uuid", "null::uuid")
	return `update component_calc_rule_pending m set eval_key = k.eval_key
		from (select p.rule_id, p.component_id, ` + key + ` as eval_key
			from component_calc_rule_pending p join unnest($1::uuid[], $2::uuid[]) c(r, o) on p.rule_id = c.r and p.component_id = c.o) k
		where m.rule_id = k.rule_id and m.component_id = k.component_id and m.eval_key is distinct from k.eval_key
		returning m.rule_id::text, m.component_id::text`
}

// dropStaleKeyed is claims less the marks whose carried evaluation key is not the
// one their owner resolves to now (#3322), and how many that was. A mark
// written while a move was in flight can carry the key from before it (the
// move's re-key did not see the mark), so a claim of the old key reaches a
// component its replica no longer holds. The check is over the claimed rows
// alone, which the claim holds locked: the stale ones are re-keyed in the
// claiming transaction and left pending for the new holder. It reads nothing
// for a tier whose marks carry no key, nor for a replica holding every key
// (whom no key excludes).
func dropStaleKeyed(ctx context.Context, tx pgx.Tx, t calcTier, holding heldKeys, claims []calcClaim) ([]calcClaim, int, error) {
	if !t.keyedMarks() || holding.all || len(claims) == 0 {
		return claims, 0, nil
	}
	rules, comps := make([]string, len(claims)), make([]string, len(claims))
	for i, c := range claims {
		rules[i], comps[i] = c.rule, c.owner
	}
	rows, err := tx.Query(ctx, staleKeySQL(t), rules, comps)
	if err != nil {
		return nil, 0, fmt.Errorf("storage: check claimed calc marks' evaluation keys: %w", err)
	}
	stale, err := scanClaims(rows, nil)
	if err != nil {
		return nil, 0, err
	}
	if len(stale) == 0 {
		return claims, 0, nil
	}
	gone := make(map[calcClaim]bool, len(stale))
	for _, c := range stale {
		gone[c] = true
	}
	kept := claims[:0:0]
	for _, c := range claims {
		if !gone[c] {
			kept = append(kept, c)
		}
	}
	return kept, len(stale), nil
}

// batchClaimSQL is the claim of up to n due marks of a tier's pending table,
// the oldest whose rule is not in held and whose evaluation key this replica
// holds, locked SKIP LOCKED, with its arguments. On the component tier the
// key is the mark's own indexed column (#3322).
func batchClaimSQL(t calcTier, holding heldKeys, held []string, n int) (string, []any) {
	mine, args := holding.where(pendingKeySQL(t, t.pending), 3)
	return `select rule_id::text, coalesce(component_id, system_id)::text from ` + t.pending + `
		where marked_at <= now() and not (rule_id = any($1::uuid[]))` + mine + `
		order by marked_at, rule_id for update skip locked limit $2`, append([]any{held, n}, args...)
}

// heldWindow is how many due marks, per mark a batch takes, an eval-key-map
// claim reads unlocked to find its own among: another replica's marks ahead
// of this one's in the queue fill the rest.
const heldWindow = 8

// heldWindowSQL is the unlocked read of the oldest limit due marks the
// eval-key-map claim filters in Go, with its arguments. On the component tier,
// whose marks carry their evaluation key in an indexed column (#3322), it reads
// only the marks of the keys this replica holds, so a peer's marks at the head
// of the queue are not in the window at all; the Go filter then passes every
// one. The system tier's window is the queue's head, as it was.
func heldWindowSQL(t calcTier, holding heldKeys, held []string, limit int) (string, []any) {
	mine, args := "", []any{held, limit}
	if t.keyedMarks() && !holding.all {
		mine = " and " + pendingKeySQL(t, t.pending) + " = any($3::text[])"
		args = append(args, holding.keys)
	}
	return `select rule_id::text, coalesce(component_id, system_id)::text from ` + t.pending + `
		where marked_at <= now() and not (rule_id = any($1::uuid[]))` + mine + `
		order by marked_at, rule_id limit $2`, args
}

// claimHeldMarks is the eval-key-map claim: the oldest
// due marks read unlocked, with no evaluation key in SQL, filtered by it in Go
// (pickHeld), and the first n of this replica's locked by their keys (SKIP
// LOCKED, so a mark this replica's other pass holds is passed over). Two
// statements where the SQL claim is one, neither with a correlated key
// lookup per row. Another replica's marks ahead of this one's by more than
// the window delay this one's to a later pass.
func claimHeldMarks(ctx context.Context, tx pgx.Tx, t calcTier, holding heldKeys, held []string, n int) ([]calcClaim, error) {
	sql, args := heldWindowSQL(t, holding, held, n*heldWindow)
	window, err := scanClaims(tx.Query(ctx, sql, args...))
	if err != nil {
		return nil, err
	}
	mine := pickHeld(window, func(c calcClaim) bool { return holding.kept(t.kind, c.owner) }, n)
	if len(mine) == 0 {
		return nil, nil
	}
	rules, owners := make([]string, len(mine)), make([]string, len(mine))
	for i, c := range mine {
		rules[i], owners[i] = c.rule, c.owner
	}
	return scanClaims(tx.Query(ctx, `select p.rule_id::text, coalesce(p.component_id, p.system_id)::text from `+t.pending+` p
		join unnest($1::uuid[], $2::uuid[]) as k(r, o) on p.rule_id = k.r and p.`+t.ownerCol+` = k.o
		where p.marked_at <= now() order by p.marked_at, p.rule_id for update of p skip locked`, rules, owners))
}

// pickHeld is the first n claims keep keeps, in order.
func pickHeld(claims []calcClaim, keep func(calcClaim) bool, n int) []calcClaim {
	var out []calcClaim
	for _, c := range claims {
		if len(out) == n {
			break
		}
		if keep(c) {
			out = append(out, c)
		}
	}
	return out
}

// fallback serves a failed batch's claims by today's per-mark path, its
// owner filter in SQL (the per-mark claim locks the row it reads).
func (e *batchEvaluator) fallback(ctx context.Context, tx pgx.Tx, holding heldKeys, claims []calcClaim, cause error) (int, int, []string, error) {
	n := len(claims)
	// The per-mark path moves each owner on, so what an earlier batch
	// remembered of them is no longer what they were last evaluated at.
	for _, c := range claims {
		e.remember("calc", c.rule, map[string]string{c.owner: ""})
	}
	// Release the failed batch's mark locks first: the per-mark path claims
	// with skip locked and would pass over every one of them.
	_ = tx.Rollback(ctx)
	if ctx.Err() != nil {
		return 0, 0, nil, cause
	}
	slog.Warn("a calc batch failed; served one mark a transaction", "facility", "rules", "error", cause.Error())
	s, d, err := e.p.serveMarksSerially(ctx, holding.inSQL(), n)
	return s, d, nil, err
}

// setReduce is a reduce the set path's prefetch covers: no fold, a metric
// output. A windowed input's samples are prefetched for the batch too (#3419).
func setReduce(r CalcRule, typed []rules.TypedInput) bool {
	if r.OutputLane != rules.LaneMetric {
		return false
	}
	for _, in := range typed {
		if in.Folded() {
			return false
		}
	}
	return true
}

// calcState is one owner's outcome, for the batch's state statement.
type calcState struct {
	owner string
	e     CalcRule
	out   calcOutcome
}

// computeRule computes one rule on the owners of its claimed marks, in the
// batch's transaction. It returns the owners done (their marks to spend),
// those whose computation failed (their marks to push back), and, on the
// skip candidate, what records the fingerprints once the batch commits.
func (e *batchEvaluator) computeRule(ctx context.Context, tx pgx.Tx, t calcTier, r CalcRule, owners []string, until time.Time, computed *int) (done []string, failed map[string]error, remember func(), err error) {
	failed = map[string]error{}
	if !r.Enabled || r.OwnerKind != t.kind {
		for range owners {
			evalRuleCounted(ctx, r.ID)
		}
		return owners, failed, nil, nil
	}
	plan, fault, err := e.p.calcPlan(ctx, tx, r)
	if err != nil {
		return nil, nil, nil, err
	}
	plan.keep = true
	effective := map[string]CalcRule{}
	var live []string
	levelsOf, err := calcLevelsOnAll(ctx, tx, r, owners)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, o := range owners {
		evalRuleCounted(ctx, r.ID)
		er, on := effectiveCalc(r, levelsOf[o])
		if !on {
			if err := dropCalcWorkOn(ctx, tx, r.OwnerKind, o, r.ID); err != nil {
				return nil, nil, nil, err
			}
			done = append(done, o)
			continue
		}
		effective[o] = er
		live = append(live, o)
	}
	if fault != "" || !setReduce(r, plan.typed) {
		// Not the set path's: today's computation, owner by owner, in the
		// batch's transaction.
		forget := map[string]string{}
		for _, o := range live {
			if pastBudget(until) && *computed > 0 {
				break
			}
			if err := e.p.claimHook(); err != nil {
				return nil, nil, nil, err
			}
			*computed++
			if err := e.p.computeCalc(ctx, tx, effective[o], calcOwner{kind: t.kind, id: o}); err != nil {
				return nil, nil, nil, err
			}
			done = append(done, o)
			forget[o] = ""
		}
		remember = func() { e.remember("calc", r.ID, forget) }
		return done, failed, remember, nil
	}
	pf, err := e.p.prefetchCalc(ctx, tx, t, live, plan, r)
	if err != nil {
		return nil, nil, nil, err
	}
	pctx := context.WithValue(ctx, calcPrefetchKey{}, pf)
	var states []calcState
	prints := map[string]string{}
	var varPrint map[string]string
	varsRead := false
	for _, o := range live {
		if pastBudget(until) && *computed > 0 {
			break
		}
		if err := e.p.claimHook(); err != nil {
			return nil, nil, nil, err
		}
		*computed++
		er := effective[o]
		p := plan
		if er.Reduce.Expr != r.Reduce.Expr {
			var f string
			if p, f, err = e.p.calcPlan(ctx, tx, er); err != nil {
				return nil, nil, nil, err
			}
			p.keep = true
			if f != "" {
				states = append(states, calcState{owner: o, e: er, out: calcOutcome{err: f}})
				done = append(done, o)
				continue
			}
		}
		prints[o] = "" // computed with no fingerprint unless one is taken below
		// A reduce reading variables is fingerprinted with their values resolved
		// down the owner's cascade, read once for the batch; one an override gave
		// other variables than the rule's is not skipped.
		names := p.prog.Variables()
		if len(names) == 0 || slices.Equal(names, plan.prog.Variables()) {
			if len(names) > 0 && !varsRead {
				var comps, systems []string
				if t.kind == rules.OwnerSystem {
					systems = live
				} else {
					comps = live
				}
				if varPrint, err = variablePrints(ctx, tx, comps, systems, names); err != nil {
					return nil, nil, nil, err
				}
				varsRead = true
			}
			fp := pf.print(t, o, er) + "|" + varPrint[o]
			fp = ownerPrint(fp)
			if pf.stated[o] && e.unchanged("calc", r.ID, o, fp) {
				evalSkipped(ctx)
				done = append(done, o)
				delete(prints, o)
				continue
			}
			prints[o] = fp
		}
		out, err := e.p.reduceWith(pctx, tx, er, calcOwner{kind: t.kind, id: o}, p)
		if err != nil {
			return nil, nil, nil, err
		}
		if out.value != nil && out.err == "" && len(out.missing) == 0 {
			if _, ok := out.value.(float64); !ok {
				failed[o] = fmt.Errorf("storage: calc rule %s produced %T for metric output %s", er.Name, out.value, er.OutputKey)
				prints[o] = ""
				continue
			}
		}
		if len(out.stale) > 0 && out.recheck > 0 {
			// It is due again before a print would expire (calcStaleRecheck),
			// and a mark passed over leaves it due, so it is not passed over.
			prints[o] = ""
		}
		states = append(states, calcState{owner: o, e: er, out: out})
		done = append(done, o)
	}
	reached, err := recordCalcStates(ctx, tx, t, r, states)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, s := range states {
		if !reached[s.owner] {
			prints[s.owner] = "" // nothing was written, so it is computed again
		}
	}
	if err := e.p.writeCalcOutputs(pctx, tx, t, states, reached, plan.days); err != nil {
		return nil, nil, nil, err
	}
	if len(prints) > 0 {
		remember = func() { e.remember("calc", r.ID, prints) }
	}
	return done, failed, remember, nil
}

// recordCalcStates is recordCalcState for a rule's batch of owners, in one
// statement: each owner's state upserted where a binding of the rule still
// reaches it, and the owners it wrote.
func recordCalcStates(ctx context.Context, tx pgx.Tx, t calcTier, r CalcRule, states []calcState) (map[string]bool, error) {
	if len(states) == 0 {
		return nil, nil
	}
	jsonList := func(v any, n int) string {
		if n == 0 {
			return "[]"
		}
		b, _ := json.Marshal(v)
		return string(b)
	}
	n := len(states)
	owners, versions, errs := make([]string, n), make([]int, n), make([]string, n)
	values := make([]*string, n)
	missing, stale, skipped := make([]string, n), make([]string, n), make([]string, n)
	noMembers := make([]bool, n)
	windowDue, start, end, from, through := make([]*time.Time, n), make([]*time.Time, n), make([]*time.Time, n), make([]*time.Time, n), make([]*time.Time, n)
	captured, prints := make([]*time.Time, n), make([]string, n)
	recheck, removed := make([]time.Duration, n), make([]*string, n)
	fedBy := make([]*string, n)
	for i, s := range states {
		out := s.out
		captured[i], prints[i] = zeroNil(out.capturedAt), out.inputsPrint
		recheck[i] = out.recheck
		fedBy[i] = fedByJSON(out.fedBy)
		if out.removed != nil {
			removed[i] = new(jsonList(out.removed, len(out.removed)))
		}
		owners[i], versions[i], errs[i], noMembers[i], windowDue[i] = s.owner, s.e.Version, out.err, out.noMembers, out.windowDue
		if out.value != nil {
			b, _ := json.Marshal(out.value)
			v := string(b)
			values[i] = &v
		}
		missing[i], stale[i], skipped[i] = jsonList(out.missing, len(out.missing)), jsonList(out.stale, len(out.stale)), jsonList(out.skipped, len(out.skipped))
		if sp := out.span; sp != nil {
			start[i], end[i] = &sp.Window.Start, &sp.Window.End
			if !sp.CoveredFrom.IsZero() {
				from[i], through[i] = &sp.CoveredFrom, &sp.CoveredThrough
			}
		}
	}
	rows, err := tx.Query(ctx, `insert into `+t.state+` (rule_id, `+t.ownerCol+`, computed_at, rule_version, value, missing, stale, skipped, error,
			no_members_since, window_due_at, window_start, window_end, covered_from, covered_through, inputs_captured_at, inputs_changed_at, inputs_print, removed, fed_by)
		select $1::uuid, k.o, now(), k.ver, k.v::jsonb, k.m::jsonb, k.st::jsonb, k.sk::jsonb, k.e, case when k.nm then now() end, least(k.wd, now() + nullif(k.rc, interval '0')),
			k.ws, k.we, k.cf, k.ct, k.ic, k.ic, nullif(k.ip, ''), k.rm::jsonb, k.fb::jsonb
		from unnest($2::uuid[], $3::int[], $4::text[], $5::text[], $6::text[], $7::text[], $8::text[], $9::bool[],
			$10::timestamptz[], $11::timestamptz[], $12::timestamptz[], $13::timestamptz[], $14::timestamptz[], $15::timestamptz[], $16::text[], $17::interval[], $18::text[], $19::text[])
			as k(o, ver, v, m, st, sk, e, nm, wd, ws, we, cf, ct, ic, ip, rc, rm, fb)
		join `+string(t.ownerTable)+` o on o.id = k.o
		where `+t.boundSQL("$1::uuid", "o")+calcMayLookBackSQL(r)+`
		on conflict on constraint `+t.state+`_key do update set computed_at = excluded.computed_at, rule_version = excluded.rule_version,
			value = excluded.value, missing = excluded.missing, stale = excluded.stale, skipped = excluded.skipped, error = excluded.error,
			no_members_since = case when excluded.no_members_since is not null then coalesce(`+t.state+`.no_members_since, excluded.no_members_since) end,
			window_due_at = excluded.window_due_at, window_start = excluded.window_start, window_end = excluded.window_end,
			covered_from = excluded.covered_from, covered_through = excluded.covered_through,
			inputs_captured_at = excluded.inputs_captured_at,
			inputs_changed_at = `+calcInputsChangedSQL(t.state)+`,
			inputs_print = excluded.inputs_print, removed = excluded.removed,
			fed_by = coalesce(excluded.fed_by, `+t.state+`.fed_by)
		returning `+t.ownerCol+`::text`,
		r.ID, owners, versions, values, missing, stale, skipped, errs, noMembers, windowDue, start, end, from, through, captured, prints, recheck, removed, fedBy)
	if err != nil {
		return nil, fmt.Errorf("storage: record calc states: %w", err)
	}
	ids, err := scanNames(rows, "calc states")
	if err != nil {
		return nil, err
	}
	reached := map[string]bool{}
	for _, id := range ids {
		reached[id] = true
	}
	return reached, nil
}

// writeCalcOutputs is writeCalcOutput for a rule's batch: each reached
// owner's value written unless it equals the current output (and that is
// fresh), in one metric write per rule version.
func (p *PG) writeCalcOutputs(ctx context.Context, tx pgx.Tx, t calcTier, states []calcState, reached map[string]bool, days string) error {
	type lineage struct {
		id, name string
		version  int
	}
	writes := map[lineage][]MetricSampleWrite{}
	var order []lineage
	var rule CalcRule
	var lost []string
	for _, s := range states {
		out := s.out
		if reached[s.owner] && out.over {
			rule, lost = s.e, append(lost, s.owner)
		}
		if !reached[s.owner] || out.value == nil || out.err != "" || len(out.missing) > 0 {
			continue
		}
		owner := calcOwner{kind: t.kind, id: s.owner}
		current, mine, err := currentOutput(ctx, tx, s.e, owner, days)
		if err != nil {
			return err
		}
		if current != nil && current == out.value && mine {
			fresh, err := metricOutputFresh(ctx, tx, s.e, owner, days)
			if err != nil {
				return err
			}
			if fresh {
				continue
			}
		} else if current != out.value {
			evalTransitioned(ctx)
		}
		l := lineage{s.e.ID, s.e.Name, s.e.Version}
		if writes[l] == nil {
			order = append(order, l)
		}
		writes[l] = append(writes[l], MetricSampleWrite{OwnerKind: owner.kind, OwnerID: owner.id, Key: s.e.OutputKey,
			Value: out.value.(float64), Source: calcSource, TS: time.Now().UTC()})
	}
	var owners, keys []string
	for _, l := range order {
		w := calcWriter(&sampleLineage{ruleID: l.id, ruleName: l.name, version: l.version})
		if err := p.writeMetricSamples(ctx, tx, w, writes[l]); err != nil {
			return err
		}
		for _, x := range writes[l] {
			owners, keys = append(owners, x.OwnerID), append(keys, x.Key)
		}
	}
	if t.kind == rules.OwnerSystem {
		if err := p.markSystemValueReaders(ctx, tx, owners, keys); err != nil {
			return err
		}
	}
	return p.endCalcValues(ctx, tx, rule, lost, days)
}

// markSystemValueReaders marks due, durably, each system given whose bound
// rules read the key written beside it on the system itself (#3655): a value
// a system calc rule just wrote, or a sample pushed or fanned onto the
// system. The skip's fingerprint reads no system value, so the mark is
// durable. A value written on a child in a slot that holds systems marks
// its parent too, when the parent's rules read the key on that slot's
// members (#3657).
func (p *PG) markSystemValueReaders(ctx context.Context, tx txQuerier, systems, keys []string) error {
	if len(systems) == 0 {
		return nil
	}
	tag, err := tx.Exec(ctx, `insert into system_event_rule_due (system_id)
		select id from (
			select s.id from unnest($1::uuid[], $2::text[]) as w(system_id, key)
			join system s on s.id = w.system_id
			join system_event_rule_read rr on rr.reach = 'system' and rr.key = w.key
			join system_event_rule_binding b on b.rule_id = rr.rule_id and `+bindingReachesSQL("b", "s")+`
				and (rr.binding_id is null or rr.binding_id = b.id)
			union
			select s.id from unnest($1::uuid[], $2::text[]) as w(system_id, key)
			join membership_relationship am on am.upstream_system_id = w.system_id
			join slot_fill a on a.membership_relationship_id = am.id
			join system s on s.id = a.system_id
			join system_slot sl on sl.id = a.slot_id and `+slotOfSystemSQL("sl", "s")+`
			join system_event_rule_read rr on rr.key = w.key and rr.slot_name in (sl.name, '') and rr.reach <> 'system'
			join system_event_rule_binding b on b.rule_id = rr.rule_id and `+bindingReachesSQL("b", "s")+`
				and (rr.binding_id is null or rr.binding_id = b.id)
		) m`, systems, keys)
	if err != nil {
		return fmt.Errorf("storage: mark the systems whose rules read a value written on them: %w", err)
	}
	standardRuleMarks.Add(tag.RowsAffected())
	return nil
}

// ---- the calc prefetch ----

type calcPrefetchKey struct{}

// calcInputRow is one instance's newest sample of a calc input, as
// readCalcInput reads it: ts is the sample's own time, seen when its value was
// last seen (propertySeenSQL, metricSeenSQL), which staleness goes by. A
// windowed input's samples carry no seen.
type calcInputRow struct {
	instance, raw string
	ts, seen      time.Time
	// writer is the calc rule that wrote it, "" for a collected one.
	writer string
	// hand is a value set by hand. It is part of an input's print: cleared, it
	// may leave a reading of the same text that a loss has since taken (#4549).
	hand bool
}

// calcInputKey names one readCalcInput read: an owner's key, all its
// instances or one.
type calcInputKey struct {
	owner, keyID, instance string
	one                    bool
	left                   bool // what a component that lost a value of the key has left
}

// calcPrefetch is a batch's set-based reads: each system's members and
// each owner's input rows, which systemMembers and readCalcInput answer
// from rather than reading again.
type calcPrefetch struct {
	removed removedValues // the members' inputs that were removed, by key id
	// stated is the owners the rule has a state on: one without (its binding
	// was taken away and given back) is computed whatever its fingerprint.
	stated map[string]bool
	// before is what the rule's last computation on each stated owner knew.
	before  map[string]calcBefore
	members map[string][]calcMember
	inputs  map[calcInputKey][]calcInputRow
	// windows are each owner's windowed input's samples, newest first, as
	// readCalcWindow reads them.
	windows map[calcInputKey][]calcInputRow
}

func calcPrefetchFrom(ctx context.Context) *calcPrefetch {
	pf, _ := ctx.Value(calcPrefetchKey{}).(*calcPrefetch)
	return pf
}

func (pf *calcPrefetch) input(k calcInputKey) ([]calcInputRow, bool) {
	if pf == nil {
		return nil, false
	}
	rows, ok := pf.inputs[k]
	return rows, ok
}

func (pf *calcPrefetch) window(k calcInputKey) ([]calcInputRow, bool) {
	if pf == nil {
		return nil, false
	}
	rows, ok := pf.windows[k]
	return rows, ok
}

func (pf *calcPrefetch) systemMembers(id string) ([]calcMember, bool) {
	if pf == nil {
		return nil, false
	}
	ms, ok := pf.members[id]
	return ms, ok
}

// print is an owner's fingerprint under e: the rule's version and reduce,
// its members, and each input's rows (instance, value, and whether stale).
func (pf *calcPrefetch) print(t calcTier, owner string, e CalcRule) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s|%d|%s|", e.ID, e.Version, e.Reduce.Expr)
	comps := []string{owner}
	if t.kind == rules.OwnerSystem {
		comps = nil
		for _, m := range pf.members[owner] {
			comps = append(comps, m.id)
			fmt.Fprintf(&b, "m:%s;", m.id)
		}
	}
	cutoff := time.Now().Add(-CalcStaleAfter)
	for _, in := range typedInputs(e) {
		for _, c := range comps {
			for _, i := range pf.removed.lost(c, in) {
				fmt.Fprintf(&b, "%s/%s/%s removed;", c, in.KeyID, i)
			}
		}
		if in.Window > 0 {
			// A window's samples, each by its time: one aging out, or one
			// arriving, moves the print.
			for _, row := range pf.windows[calcInputKey{owner: owner, keyID: in.KeyID, instance: in.Instance, one: in.Instance != ""}] {
				fmt.Fprintf(&b, "w:%s/%s/%s=%s@%s;", owner, in.KeyID, row.instance, row.raw, row.ts.UTC().Format(time.RFC3339Nano))
			}
			continue
		}
		for _, c := range comps {
			for _, row := range pf.inputs[calcInputKey{owner: c, keyID: in.KeyID, instance: in.Instance, one: in.Instance != ""}] {
				fmt.Fprintf(&b, "%s/%s/%s=%s:%v:%v:%v;", c, in.KeyID, row.instance, row.raw, row.seen.Before(cutoff), row.writer != "", row.hand)
			}
		}
	}
	return ownerPrint(b.String())
}

// prefetchCalc reads, for a rule's owners, in one statement each: the
// systems' members, each input's rows on every owner or member, and the
// output's current value on every owner.
func (p *PG) prefetchCalc(ctx context.Context, tx pgx.Tx, t calcTier, owners []string, plan calcPlan, r CalcRule) (*calcPrefetch, error) {
	pf := &calcPrefetch{stated: map[string]bool{}, before: map[string]calcBefore{}, members: map[string][]calcMember{}, inputs: map[calcInputKey][]calcInputRow{}, windows: map[calcInputKey][]calcInputRow{}}
	var err error
	if pf.before, err = calcStatesBefore(ctx, tx, t, r.ID, owners); err != nil {
		return nil, err
	}
	for o := range pf.before {
		pf.stated[o] = true
	}
	comps := owners
	if t.kind == rules.OwnerSystem {
		rows, err := tx.Query(ctx, `select distinct s.id::text, c.id::text, c.name from system s
			join slot_fill ra on ra.system_id = s.id
			join membership_relationship ram on ram.id = ra.membership_relationship_id
			join system_slot r on r.id = ra.slot_id and `+slotOfSystemSQL("r", "s")+`
			join component c on c.id = ram.upstream_component_id
			where s.id = any($1::uuid[]) order by 1, 2`, owners)
		if err != nil {
			return nil, fmt.Errorf("storage: prefetch members: %w", err)
		}
		seen := map[string]bool{}
		comps = nil
		for _, o := range owners {
			pf.members[o] = nil
		}
		for rows.Next() {
			var sys string
			var m calcMember
			if err := rows.Scan(&sys, &m.id, &m.name); err != nil {
				rows.Close()
				return nil, err
			}
			pf.members[sys] = append(pf.members[sys], m)
			if !seen[m.id] {
				seen[m.id] = true
				comps = append(comps, m.id)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	if pf.removed, err = removedInputs(ctx, tx, comps, plan.typed); err != nil {
		return nil, err
	}
	for _, in := range plan.typed {
		var lost []string
		for _, c := range comps {
			if !in.Folded() && len(pf.removed.lost(c, in)) > 0 {
				lost = append(lost, c)
			}
		}
		if len(lost) > 0 {
			left, err := readCalcLeft(ctx, tx, lost, in, plan.days)
			if err != nil {
				return nil, err
			}
			for o, rows := range left {
				pf.inputs[calcInputKey{owner: o, keyID: in.KeyID, instance: in.Instance, one: in.Instance != "", left: true}] = rows
			}
		}
		if in.Window > 0 {
			// A windowed input is a component rule's (rules.checkWindow): the
			// owners' own samples over the window.
			got, err := readCalcWindows(ctx, tx, t.ownerCol, owners, in, plan.days)
			if err != nil {
				return nil, err
			}
			for o, rows := range got {
				pf.windows[calcInputKey{owner: o, keyID: in.KeyID, instance: in.Instance, one: in.Instance != ""}] = rows
			}
			continue
		}
		if err := prefetchInput(ctx, tx, pf, componentCalc, comps, in.Lane, in.KeyID, in.Instance, in.Instance != "", false, plan.days); err != nil {
			return nil, err
		}
	}
	// The output's current value on each owner (currentOutput's read).
	if err := prefetchInput(ctx, tx, pf, t, owners, r.OutputLane, r.outputID, "", true, true, plan.days); err != nil {
		return nil, err
	}
	return pf, nil
}

// prefetchInput reads the newest sample of each instance (or of the one
// instance) of a key on every owner in one statement, as readCalcInput
// reads it on one, and files each owner's rows, none included.
func prefetchInput(ctx context.Context, tx pgx.Tx, pf *calcPrefetch, t calcTier, owners []string, lane rules.Lane, keyID, instance string, one, output bool, days string) error {
	if len(owners) == 0 {
		return nil
	}
	args := []any{owners, keyID}
	only := ""
	if one {
		args = append(args, instance)
	}
	var sql string
	if lane == rules.LaneMetric {
		if one {
			only = `and s.instance = $3`
		}
		sql = `select x.owner, x.instance, x.v, x.ts, x.seen, x.writer, false from (
				select distinct on (s.owner_id, s.instance) s.owner_id::text as owner, s.instance, n.value::text as v, n.ts, ` + metricSeenSQL(t) + ` as seen, ` + calcMetricWriterSQL + ` as writer
				from metric_series s cross join lateral (` + metricNewestSQL("s.id", days) + `) n
				where s.owner_id = any($1::uuid[]) and s.metric_type_id = $2::uuid and s.provenance in ('observed', 'calculated') ` + only + `
					and ` + seriesStandsSQL("s", "n.ts") + `
				order by s.owner_id, s.instance, n.ts desc, n.id desc) x
			order by x.owner, x.instance`
	} else {
		col := t.ownerCol
		if one {
			only = `and p.instance = $3`
		}
		// The newest row of each instance that stands first, then when its value was
		// last seen, so the stamp is read once an instance and not once a row.
		standing, among := handFirstSQL, handPropertySQL
		if output {
			standing, among = newestStandingSQL, `p.provenance in ('observed', 'calculated')`
		}
		sql = `select n.owner_id::text, n.instance, n.value #>> '{}', n.ts, ` + propertySeenSQL(t, "n", "n.owner_id") + `, ` + calcWriterSQL("n") + `, n.provenance = 'declared' from (` + standing(t.kind, `
			select distinct on (p.`+col+`, p.instance) p.`+col+` as owner_id, `+propertyColumns+` from property p
			where p.`+col+` = any($1::uuid[]) and p.property_type_id = $2::uuid and `+among+` `+only+`
			order by p.`+col+`, p.instance, p.ts desc, p.id desc`) + `) n
			order by n.owner_id, n.instance`
	}
	for _, o := range owners {
		pf.inputs[calcInputKey{owner: o, keyID: keyID, instance: instance, one: one}] = nil
	}
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return fmt.Errorf("storage: prefetch calc input: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var o string
		var x calcInputRow
		if err := rows.Scan(&o, &x.instance, &x.raw, &x.ts, &x.seen, &x.writer, &x.hand); err != nil {
			return err
		}
		k := calcInputKey{owner: o, keyID: keyID, instance: instance, one: one}
		pf.inputs[k] = append(pf.inputs[k], x)
	}
	return rows.Err()
}

// ---- the batched streak writes ----

// streakTable is which streak table a write is for.
type streakTable int

const (
	streakComponent streakTable = iota // component_event_rule_state: rule, component, instance
	streakSystem                       // system_event_rule_state: rule, system, identity
)

type streakWritesKey struct{}

type streakWriteKey struct {
	table            streakTable
	rule, owner, key string
}

// streakWrites holds a batch's streak writes until it flushes them, one
// upsert and one delete per table: a batch evaluates each streak once, and a
// read of one it wrote reads the held write (read), so holding them changes
// nothing a later statement of the batch reads.
//
// The tick's batch also reads its series' streaks, firings and locks once,
// before it evaluates (prepare, #3355): scanned is the streaks it read (an absent
// one reads as none), firing the firing state it read, and locked the series
// locks it holds, so evaluating each series asks the database for none of them.
type streakWrites struct {
	rows  map[streakWriteKey]rules.Streak
	order []streakWriteKey

	scanned map[streakWriteKey]rules.Streak
	firing  map[streakWriteKey]firingState
	// dues is when each system streak read or held comes due (system_event_rule_state.due_at).
	dues   map[streakWriteKey]time.Time
	locked map[string]bool
	// complete is the systems whose streaks were all read (readSystemStreaks):
	// one of theirs not in scanned has none.
	complete map[string]bool

	// inputAt is the time of the input the streak being stepped was evaluated on
	// (a component rule's sample, a system rule's newest member sample), and
	// captured holds it by streak for the flush (#3363). memberAt is each
	// member component's newest read sample time, filled as the batch reads
	// its values.
	inputAt  time.Time
	captured map[streakWriteKey]time.Time
	memberAt map[string]time.Time
}

// noteMember records a read value's sample time on its component.
func (w *streakWrites) noteMember(component string, ts time.Time) {
	if w == nil {
		return
	}
	if w.memberAt == nil {
		w.memberAt = map[string]time.Time{}
	}
	if ts.After(w.memberAt[component]) {
		w.memberAt[component] = ts
	}
}

// newestOf is the newest read sample time of the components.
func (w *streakWrites) newestOf(components []string) time.Time {
	var t time.Time
	for _, c := range components {
		if at := w.memberAt[c]; at.After(t) {
			t = at
		}
	}
	return t
}

func streakWritesFrom(ctx context.Context) *streakWrites {
	w, _ := ctx.Value(streakWritesKey{}).(*streakWrites)
	return w
}

// put holds a streak's write (a Hold pending is its delete).
func (w *streakWrites) put(t streakTable, rule, owner, key string, s rules.Streak) {
	if w.rows == nil {
		w.rows = map[streakWriteKey]rules.Streak{}
	}
	k := streakWriteKey{t, rule, owner, key}
	if _, ok := w.rows[k]; !ok {
		w.order = append(w.order, k)
	}
	w.rows[k] = s
	if !w.inputAt.IsZero() {
		if w.captured == nil {
			w.captured = map[streakWriteKey]time.Time{}
		}
		w.captured[k] = w.inputAt
	}
}

// putDue holds a system streak's write with the time its sustain runs out.
func (w *streakWrites) putDue(t streakTable, rule, owner, key string, s rules.Streak, due time.Time) {
	w.put(t, rule, owner, key, s)
	if w.dues == nil {
		w.dues = map[streakWriteKey]time.Time{}
	}
	w.dues[streakWriteKey{t, rule, owner, key}] = due
}

// dueOf is when a held or read system streak comes due.
func (w *streakWrites) dueOf(t streakTable, rule, owner, key string) (time.Time, bool) {
	if w == nil {
		return time.Time{}, false
	}
	d, ok := w.dues[streakWriteKey{t, rule, owner, key}]
	return d, ok
}

// read is a held write of a streak, a deleted one reading as none.
func (w *streakWrites) read(t streakTable, rule, owner, key string) (rules.Streak, bool) {
	if w == nil {
		return rules.Streak{}, false
	}
	k := streakWriteKey{t, rule, owner, key}
	s, ok := w.rows[k]
	if ok && s.Pending == rules.Hold {
		return rules.Streak{}, true
	}
	if !ok {
		s, ok = w.scanned[k]
	}
	if !ok && t == streakSystem && w.complete[owner] {
		return rules.Streak{}, true
	}
	return s, ok
}

// flushStreaks writes the held streaks: per table, one upsert and one delete.
func (w *streakWrites) flushStreaks(ctx context.Context, tx pgx.Tx) error {
	type cols struct {
		rules, owners, keys, pending []string
		since, due                   []time.Time
		captured                     []*time.Time
	}
	var up, del [2]cols
	for _, k := range w.order {
		s := w.rows[k]
		if s.Pending == rules.Hold {
			c := &del[k.table]
			c.rules, c.owners, c.keys = append(c.rules, k.rule), append(c.owners, k.owner), append(c.keys, k.key)
			continue
		}
		c := &up[k.table]
		c.rules, c.owners, c.keys = append(c.rules, k.rule), append(c.owners, k.owner), append(c.keys, k.key)
		c.pending, c.since = append(c.pending, pendingWord(s.Pending)), append(c.since, s.Since)
		c.due = append(c.due, w.dues[k])
		c.captured = append(c.captured, zeroNil(w.captured[k]))
	}
	tables := [2]struct{ name, owner, key string }{
		{"component_event_rule_state", "component_id", "instance"},
		{"system_event_rule_state", "system_id", "identity"},
	}
	for i, t := range tables {
		if d := del[i]; len(d.rules) > 0 {
			if _, err := tx.Exec(ctx, `delete from `+t.name+` s using unnest($1::uuid[], $2::uuid[], $3::text[]) as k(r, o, i)
				where s.rule_id = k.r and s.`+t.owner+` = k.o and s.`+t.key+` = k.i`, d.rules, d.owners, d.keys); err != nil {
				return fmt.Errorf("storage: end streaks: %w", err)
			}
		}
		if u := up[i]; len(u.rules) > 0 && streakTable(i) == streakSystem {
			// A system streak is written with the time its sustain runs out.
			if _, err := tx.Exec(ctx, `insert into `+t.name+` (rule_id, `+t.owner+`, `+t.key+`, pending, since, due_at, inputs_captured_at, inputs_changed_at)
				select k.r, k.o, k.i, k.p, k.s, k.d, k.c, k.c from unnest($1::uuid[], $2::uuid[], $3::text[], $4::text[], $5::timestamptz[], $6::timestamptz[], $7::timestamptz[]) as k(r, o, i, p, s, d, c)
				on conflict (rule_id, `+t.owner+`, `+t.key+`) do update set pending = excluded.pending, since = excluded.since, due_at = excluded.due_at,
					inputs_captured_at = excluded.inputs_captured_at,
					inputs_changed_at = `+inputsChangedSQL(t.name)+``,
				u.rules, u.owners, u.keys, u.pending, u.since, u.due, u.captured); err != nil {
				return fmt.Errorf("storage: save streaks: %w", err)
			}
		} else if u := up[i]; len(u.rules) > 0 {
			if _, err := tx.Exec(ctx, `insert into `+t.name+` (rule_id, `+t.owner+`, `+t.key+`, pending, since, inputs_captured_at, inputs_changed_at)
				select k.r, k.o, k.i, k.p, k.s, k.c, k.c from unnest($1::uuid[], $2::uuid[], $3::text[], $4::text[], $5::timestamptz[], $6::timestamptz[]) as k(r, o, i, p, s, c)
				on conflict (rule_id, `+t.owner+`, `+t.key+`) do update set pending = excluded.pending, since = excluded.since,
					inputs_captured_at = excluded.inputs_captured_at,
					inputs_changed_at = `+inputsChangedSQL(t.name)+``,
				u.rules, u.owners, u.keys, u.pending, u.since, u.captured); err != nil {
				return fmt.Errorf("storage: save streaks: %w", err)
			}
		}
	}
	return nil
}

// forgetFiring drops what the batch read of one series' firing.
func (w *streakWrites) setFiring(rule, component, instance string, firing firingState) {
	if w != nil && w.firing != nil {
		w.firing[streakWriteKey{streakComponent, rule, component, instance}] = firing
	}
}

// forgetFiring drops what the batch read of one series' firing.
func (w *streakWrites) forgetFiring(rule, component, instance string) {
	if w != nil {
		delete(w.firing, streakWriteKey{streakComponent, rule, component, instance})
	}
}

// pastBudget reports whether a drain's budget, until, has run out (never for
// a zero until).
func pastBudget(until time.Time) bool { return !until.IsZero() && time.Now().After(until) }

// claimHook runs the test hook as a batch takes up one claim's computation.
func (p *PG) claimHook() error {
	if p.calcHook != nil {
		return p.calcHook("claim")
	}
	return nil
}
