package storage

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// Candidate 7 (#3340, #3249): wake-carried, on the owner map (candidate 6),
// #3249's carried wakes and owner skip as one candidate.
//
//   - A landing writes, in its own transaction, a durable due mark per series
//     a component event rule reads (component_event_due, keyed by series,
//     holding the newest sample time landed), and once it commits hands the
//     owner's evaluator the samples themselves (the wake-up): in process, to
//     whichever replica's evaluator holds the component's owner key (the
//     landing replica's owner map resolves it), as a core NATS publish would
//     across replicas.
//   - The owner's tick evaluates the carried samples with no read of the
//     samples, and spends their marks in the evaluation's transaction. A wake
//     that was lost (WakeBus drops a share on purpose) leaves its mark: the
//     owner's tick finds marks older than a tick, reads their series' newest
//     samples from Postgres (the fallback), evaluates them and spends them.
//   - The owner skip only makes sense on carried inputs (its point is to
//     pass over an owner with no database read, and only a wake has the
//     inputs without one), so it is folded in here: a carried sample
//     whose series' value is the one it was last evaluated at, whose last
//     evaluation left no streak pending, and whose key no rule reads as a
//     window, an age or a variable, is passed over and counted a skip. Any
//     rule or binding write (the tick reads their stamp), and any move or
//     variable write (watchEvalMoves), forgets what it remembered.
//
// Candidate 8, due-marks (#3309), is this candidate with no wake-up: every
// evaluation reads its samples from Postgres through the marks.
//
// The due mark table is bench scaffolding: the candidate makes it in a schema
// of its own (eval_candidate) when it starts, and the pipeline that keeps due
// marks adds it by migration (#3304).

// WakeStats are a wake candidate's counts: wakes the landings sent and the
// owners received (Carried), wakes lost on purpose or unroutable (Dropped),
// marked series the owner's tick read from Postgres because no wake came
// (Fallbacks), and the due mark rows the landings wrote (DueMarkRows, the
// durable writes on the hot path).
type WakeStats struct {
	Carried     int64 `json:"carried"`
	Dropped     int64 `json:"dropped"`
	Fallbacks   int64 `json:"fallbacks"`
	DueMarkRows int64 `json:"due_mark_rows"`
}

// WakeBus carries wakes from a landing replica to the owner's evaluator, in
// process: the bench's stand-in for a core NATS publish. It drops dropPct
// percent of the wakes it is handed, on a seeded draw.
type WakeBus struct {
	mu        sync.Mutex
	dropPct   float64
	rng       *rand.Rand
	receivers []*batchEvaluator
}

// NewWakeBus is a bus dropping dropPct percent of wakes, drawn from seed.
func NewWakeBus(dropPct float64, seed uint64) *WakeBus {
	return &WakeBus{dropPct: dropPct, rng: rand.New(rand.NewPCG(seed, seed^0x3340))}
}

func (b *WakeBus) join(e *batchEvaluator) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.receivers = append(b.receivers, e)
}

// drops is whether the next wake is lost.
func (b *WakeBus) drops() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.dropPct > 0 && b.rng.Float64()*100 < b.dropPct
}

// owner is the receiver holding key, nil for none.
func (b *WakeBus) owner(k OwnerKey) *batchEvaluator {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, r := range b.receivers {
		if _, ok := r.p.evaluationOwner().Owns(k); ok {
			return r
		}
	}
	return nil
}

// wake is one series' newest landed sample, carried.
type wake struct {
	mark seriesMark
	s    newestSample
}

// send hands each wake to its owner's evaluator, or loses it.
func (b *WakeBus) send(ctx context.Context, from *batchEvaluator, wakes []wake) {
	for _, w := range wakes {
		if b.drops() {
			from.dropped.Add(1)
			continue
		}
		k, err := from.owners.key(ctx, from.p.pool, w.mark.component)
		r := b.owner(k)
		if err != nil || r == nil {
			from.dropped.Add(1)
			continue
		}
		r.receive(w)
	}
}

// receive files a wake for the next tick, the newest per series.
func (e *batchEvaluator) receive(w wake) {
	e.carried.Add(1)
	e.mu.Lock()
	defer e.mu.Unlock()
	if have, ok := e.inbox[w.mark]; !ok || w.s.ts.After(have.ts) {
		e.inbox[w.mark] = w.s
	}
}

// landedSeries is each series of b a component event rule reads (keys),
// with its newest sample in the batch, in a fixed order.
func landedSeries(b IngestBatch, keys map[string]bool) []wake {
	newest := map[seriesMark]newestSample{}
	add := func(lane rules.Lane, kind, owner, ns string, bare bool, key, instance, source string, ts time.Time, v any) {
		if kind != rules.OwnerComponent || (ns != "" && !bare) || !keys[key] {
			return
		}
		m := seriesMark{lane, owner, key, instance, source}
		if have, ok := newest[m]; !ok || !ts.Before(have.ts) {
			newest[m] = newestSample{ts: ts, value: v}
		}
	}
	for _, m := range b.Metrics {
		add(rules.LaneMetric, m.OwnerKind, m.OwnerID, m.Namespace, m.BareInEffect, m.Key, m.Instance, m.Source, m.TS, m.Value)
	}
	for _, p := range b.Properties {
		add(rules.LaneProperty, p.OwnerKind, p.OwnerID, p.Namespace, p.BareInEffect, p.Key, p.Instance, p.Source, p.TS, p.Value)
	}
	out := make([]wake, 0, len(newest))
	for m, s := range newest {
		out = append(out, wake{m, s})
	}
	slices.SortFunc(out, func(a, b wake) int { return compareMarks(a.mark, b.mark) })
	return out
}

func compareMarks(a, b seriesMark) int {
	for _, c := range [][2]string{{a.component, b.component}, {a.key, b.key}, {a.instance, b.instance}, {a.source, b.source}, {string(a.lane), string(b.lane)}} {
		if n := strings.Compare(c[0], c[1]); n != 0 {
			return n
		}
	}
	return 0
}

// sampleText is a sample's value as its series' read gives it as text, the
// form the owner skip compares.
func sampleText(v any) string {
	switch x := v.(type) {
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64)
	case string:
		return x
	}
	return fmt.Sprint(v)
}

// ---- the due marks ----

// ensureDue makes the due mark table once.
func (e *batchEvaluator) ensureDue(ctx context.Context) error {
	e.dueMu.Lock()
	defer e.dueMu.Unlock()
	if e.dueMade {
		return nil
	}
	for _, s := range []string{
		`create schema if not exists eval_candidate`,
		`create table if not exists eval_candidate.component_event_due (
			component_id uuid not null, lane text not null, key text not null, instance text not null, source text not null,
			ts timestamptz not null, marked_at timestamptz not null,
			primary key (component_id, lane, key, instance, source))`,
	} {
		if _, err := e.p.pool.Exec(ctx, s); err != nil {
			return fmt.Errorf("storage: make the due mark table: %w", err)
		}
	}
	e.dueMade = true
	return nil
}

// markColumns are marks as the due table's columns, with each one's time.
func markColumns(marks []seriesMark, ts func(seriesMark) time.Time) (comps, lanes, keys, insts, srcs []string, tss []time.Time) {
	for _, m := range marks {
		comps, lanes, keys = append(comps, m.component), append(lanes, string(m.lane)), append(keys, m.key)
		insts, srcs, tss = append(insts, m.instance), append(srcs, m.source), append(tss, ts(m))
	}
	return
}

// writeDueMarks upserts a due mark per landed series in the landing's
// transaction, keeping the newest sample time, and returns the rows written.
func writeDueMarks(ctx context.Context, tx pgx.Tx, wakes []wake) (int64, error) {
	if len(wakes) == 0 {
		return 0, nil
	}
	marks := make([]seriesMark, len(wakes))
	at := map[seriesMark]time.Time{}
	for i, w := range wakes {
		marks[i], at[w.mark] = w.mark, w.s.ts
	}
	comps, lanes, keys, insts, srcs, tss := markColumns(marks, func(m seriesMark) time.Time { return at[m] })
	tag, err := tx.Exec(ctx, `insert into eval_candidate.component_event_due (component_id, lane, key, instance, source, ts, marked_at)
		select k.c, k.l, k.k, k.i, k.s, k.t, now() from unnest($1::uuid[], $2::text[], $3::text[], $4::text[], $5::text[], $6::timestamptz[]) as k(c, l, k, i, s, t)
		on conflict (component_id, lane, key, instance, source) do update
			set ts = greatest(eval_candidate.component_event_due.ts, excluded.ts), marked_at = excluded.marked_at`,
		comps, lanes, keys, insts, srcs, tss)
	if err != nil {
		return 0, fmt.Errorf("storage: write due marks: %w", err)
	}
	return tag.RowsAffected(), nil
}

// spendDue deletes the marks of the series given whose newest sample is no
// newer than the one evaluated (a mark a later landing moved stays).
func spendDue(ctx context.Context, q txQuerier, spend map[seriesMark]time.Time) error {
	if len(spend) == 0 {
		return nil
	}
	marks := make([]seriesMark, 0, len(spend))
	for m := range spend {
		marks = append(marks, m)
	}
	slices.SortFunc(marks, compareMarks)
	comps, lanes, keys, insts, srcs, tss := markColumns(marks, func(m seriesMark) time.Time { return spend[m] })
	if _, err := q.Exec(ctx, `delete from eval_candidate.component_event_due d
		using unnest($1::uuid[], $2::text[], $3::text[], $4::text[], $5::text[], $6::timestamptz[]) as k(c, l, k, i, s, t)
		where d.component_id = k.c and d.lane = k.l and d.key = k.k and d.instance = k.i and d.source = k.s and d.ts <= k.t`,
		comps, lanes, keys, insts, srcs, tss); err != nil {
		return fmt.Errorf("storage: spend due marks: %w", err)
	}
	return nil
}

// landDurable lands b with no rule evaluating it, its due marks in its
// transaction, and, on the wake candidate, wakes the owners once it commits.
func (e *batchEvaluator) landDurable(ctx context.Context, b IngestBatch) (LandResult, error) {
	keys, err := e.ruleKeys(ctx, false)
	if err != nil {
		return LandResult{}, err
	}
	if err := e.ensureDue(ctx); err != nil {
		return LandResult{}, err
	}
	wakes := landedSeries(b, keys)
	var rows int64
	hook := func(ctx context.Context, tx pgx.Tx) error {
		n, err := writeDueMarks(ctx, tx, wakes)
		rows = n // an attempt a deadlock retried counts once, as it commits once
		return err
	}
	ctx = context.WithValue(context.WithValue(ctx, evalOffIngestKey{}, true), landHookKey{}, hook)
	res, err := e.p.LandBatch(ctx, b)
	if err != nil {
		return res, err
	}
	e.dueRows.Add(rows)
	if e.mode.carry {
		e.bus.send(ctx, e, wakes)
	}
	return res, nil
}

// ---- the tick ----

// fallbackAge is how old a due mark must be before the wake candidate's tick
// reads it from Postgres: a tick, so a mark whose wake is on its way is not
// read twice.
const fallbackAge = time.Second

// evalDurable is a wake or due-marks candidate's component event pass: the
// carried wakes, then the marks no wake evaluated.
func (e *batchEvaluator) evalDurable(ctx context.Context, view ruleView) error {
	if e.mode.carry {
		if err := e.evalCarried(ctx, view); err != nil {
			return err
		}
	}
	return e.evalFallback(ctx)
}

// evalCarried evaluates the wakes received since the last tick: a property
// value the landing's transition guard held back (the one last evaluated) and
// a sample the owner skip passes over are spent unevaluated, the rest evaluated on
// their carried samples.
func (e *batchEvaluator) evalCarried(ctx context.Context, view ruleView) error {
	e.mu.Lock()
	inbox := e.inbox
	e.inbox = map[seriesMark]newestSample{}
	e.mu.Unlock()
	if len(inbox) == 0 {
		return nil
	}
	e.oprint.at(view.epoch)
	marks := make([]seriesMark, 0, len(inbox))
	for m := range inbox {
		marks = append(marks, m)
	}
	slices.SortFunc(marks, compareMarks)
	spend := map[seriesMark]time.Time{}
	passed := map[seriesMark]time.Time{}
	var todo []seriesMark
	skips := 0
	for _, m := range marks {
		s := inbox[m]
		spend[m] = s.ts
		v := sampleText(s.value)
		last, seen := e.oprint.last(m)
		switch {
		case m.lane == rules.LaneProperty && seen && last.value == v:
			passed[m] = s.ts // never stored: the guard held an unchanged value back
		case view.safe[m.key] && e.oprint.unchanged(m, v):
			passed[m] = s.ts
			skips++
		default:
			todo = append(todo, m)
		}
	}
	if len(passed) > 0 {
		sctx, done := beginEval(ctx, EvalComponentEvent)
		for range skips {
			evalSkipped(sctx)
		}
		err := spendDue(sctx, e.p.pool, passed)
		done()
		if err != nil {
			return err
		}
	}
	return e.evalAll(ctx, todo, evalOpts{carried: inbox, spend: spend, prints: true})
}

// evalFallback evaluates the due marks this replica owns that no wake evaluated:
// older than a tick on the wake candidate, every one on the due-marks
// candidate, their samples read from Postgres.
func (e *batchEvaluator) evalFallback(ctx context.Context) error {
	age := time.Duration(0)
	if e.mode.carry {
		age = fallbackAge
	}
	// The read is the drain's, on the component event rules' account, as the
	// watermark's scan is.
	rctx, done := beginEval(ctx, EvalComponentEvent)
	rows, err := e.p.pool.Query(rctx, `select component_id::text, lane, key, instance, source, ts from eval_candidate.component_event_due
		where marked_at <= now() - $1::interval`, age)
	if err != nil {
		done()
		return fmt.Errorf("storage: read due marks: %w", err)
	}
	owned := e.ownedKeys(ctx)
	spend := map[seriesMark]time.Time{}
	var marks []seriesMark
	for rows.Next() {
		var m seriesMark
		var lane string
		var ts time.Time
		if err := rows.Scan(&m.component, &lane, &m.key, &m.instance, &m.source, &ts); err != nil {
			rows.Close()
			done()
			return err
		}
		m.lane = rules.Lane(lane)
		marks, spend[m] = append(marks, m), ts
	}
	rows.Close()
	done()
	if err := rows.Err(); err != nil {
		return err
	}
	var mine []seriesMark
	for _, m := range marks {
		if owned.kept(rules.OwnerComponent, m.component) {
			mine = append(mine, m)
		}
	}
	if len(mine) == 0 {
		return nil
	}
	slices.SortFunc(mine, compareMarks)
	e.fallbacks.Add(int64(len(mine)))
	return e.evalAll(ctx, mine, evalOpts{spend: spend, prints: e.mode.carry})
}

// ---- the owner skip ----

// seriesPrint is what a series was last evaluated at: its value, and whether
// the evaluation left every rule on it with no streak pending.
type seriesPrint struct {
	value   string
	settled bool
}

// ownerPrints is the owner skip's memory, by owner (component), under the
// rule epoch it was taken in.
type ownerPrints struct {
	mu    sync.Mutex
	epoch string
	by    map[string]map[seriesMark]seriesPrint
}

func newOwnerPrints() *ownerPrints {
	return &ownerPrints{by: map[string]map[seriesMark]seriesPrint{}}
}

// at moves the memory to epoch: a new epoch (a rule or binding written)
// forgets everything.
func (o *ownerPrints) at(epoch string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if epoch != o.epoch {
		o.epoch, o.by = epoch, map[string]map[seriesMark]seriesPrint{}
	}
}

func (o *ownerPrints) last(m seriesMark) (seriesPrint, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	p, ok := o.by[m.component][m]
	return p, ok
}

// unchanged is whether a series' value is the one it was last evaluated at and
// that evaluation settled it.
func (o *ownerPrints) unchanged(m seriesMark, value string) bool {
	p, ok := o.last(m)
	return ok && p.settled && p.value == value
}

func (o *ownerPrints) remember(m seriesMark, value string, settled bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.by[m.component] == nil {
		o.by[m.component] = map[seriesMark]seriesPrint{}
	}
	o.by[m.component][m] = seriesPrint{value, settled}
}

// moved forgets what a move reached: the components it names, or every
// owner when a variable was written.
func (o *ownerPrints) moved(mv evalMove) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if mv.variables {
		o.by = map[string]map[seriesMark]seriesPrint{}
		return
	}
	for _, c := range mv.comps {
		delete(o.by, c)
	}
}

// stepRecorderKey carries, on a evaluation's context, what each rule's step
// left its streak at (stepRule), for the owner skip.
type stepRecorderKey struct{}

func stepRecorded(ctx context.Context, next rules.Streak) {
	if rec, ok := ctx.Value(stepRecorderKey{}).(func(rules.Streak)); ok {
		rec(next)
	}
}

// ruleView is the tick's read of the component event rules: the keys they
// read, the keys the owner skip may pass over (no rule on them reads a
// window, an age or a variable, or is bound with criteria of its own), and
// the epoch, which moves with any rule or binding write.
type ruleView struct {
	keys, safe map[string]bool
	epoch      string
}

// loadRuleView reads the view in one statement, and holds its keys for the
// landings.
func (e *batchEvaluator) loadRuleView(ctx context.Context) (ruleView, error) {
	rows, err := e.p.pool.Query(ctx, `select (select count(*)::text || ':' || coalesce(max(updated_at)::text, '') from component_event_rule_binding),
			exists (select 1 from component_event_rule_binding b where b.rule_id = r.id and (b.fire_criteria is not null or b.clear_criteria is not null)),
			`+ruleCols("r.")+`
		from component_event_rule r where r.enabled order by r.id`)
	if err != nil {
		return ruleView{}, fmt.Errorf("storage: event rule view: %w", err)
	}
	v := ruleView{keys: map[string]bool{}, safe: map[string]bool{}}
	unsafe := map[string]bool{}
	var b strings.Builder
	for rows.Next() {
		var stamp string
		var overridden bool
		r, err := scanEventRuleAfter(rows, &stamp, &overridden)
		if err != nil {
			rows.Close()
			return ruleView{}, err
		}
		if b.Len() == 0 {
			b.WriteString(stamp)
		}
		fmt.Fprintf(&b, "|%s:%d:%s", r.ID, r.Version, r.UpdatedAt.UTC().Format(time.RFC3339Nano))
		v.keys[r.SampleKey] = true
		if !e.skippable(r, overridden) {
			unsafe[r.SampleKey] = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return ruleView{}, err
	}
	for k := range v.keys {
		v.safe[k] = !unsafe[k]
	}
	v.epoch = b.String()
	e.mu.Lock()
	e.keys = v.keys
	e.mu.Unlock()
	return v, nil
}

// skippable is whether the owner skip may pass over a rule's unchanged
// sample: its criteria compile, read no variable, no age and no window, and
// no binding gives it criteria of its own.
func (e *batchEvaluator) skippable(r EventRule, overridden bool) bool {
	if overridden {
		return false
	}
	j, err := e.p.judges.judge(r)
	if err != nil {
		return false
	}
	return !j.ReadsVariables() && !j.ReadsAge() && !(r.SampleWindow > 0 && j.ReadsWindow())
}

// counters for Stats.
type wakeCounters struct {
	carried, dropped, fallbacks, dueRows atomic.Int64
}

func (c *wakeCounters) report() *WakeStats {
	return &WakeStats{Carried: c.carried.Load(), Dropped: c.dropped.Load(), Fallbacks: c.fallbacks.Load(), DueMarkRows: c.dueRows.Load()}
}
