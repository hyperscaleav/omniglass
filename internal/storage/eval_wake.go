package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/jackc/pgx/v5"
)

// The pipeline's component event rules (#3309, #3249, ADR-3359): carried
// wakes with the owner skip, on the eval-key map.
//
//   - A landing writes, in its own transaction, a durable due mark per series
//     a component event rule reads (component_event_due, keyed by series,
//     holding the newest sample time landed; event_due.go), and once it
//     commits hands the holder's evaluator the samples themselves (the
//     wake-up): through the gateway's Waker, in process or as a core NATS
//     publish to whichever replica holds the component's evaluation key.
//   - The holder's tick evaluates the carried samples with no read of the
//     samples, and spends their marks in the evaluation's transaction. A wake
//     that was lost leaves its mark: the holder's tick finds marks older than
//     a tick, reads their series' newest samples from Postgres (the
//     fallback), evaluates them and spends them.
//   - The owner skip passes over a carried sample whose series' value is the
//     one it was last evaluated at, whose last evaluation left no streak pending,
//     and whose key no rule reads as a window, an age or a variable, and
//     counts a skip. Any rule or binding write (the tick reads their stamp),
//     and any move or variable write (watchEvalMoves), forgets what it
//     remembered.
//
// The due marks are the component_event_due table, by migration (#3309).

// WakeStats are the pipeline's wake counts: wakes the owners received
// (Carried), wakes for a key this replica does not hold (Dropped),
// marked series the holder's tick read from Postgres because no wake came
// (Fallbacks), and the due mark rows the landings wrote (DueMarkRows, the
// durable writes on the hot path).
type WakeStats struct {
	Carried     int64 `json:"carried"`
	Dropped     int64 `json:"dropped"`
	Fallbacks   int64 `json:"fallbacks"`
	DueMarkRows int64 `json:"due_mark_rows"`
}

// wake is one series' newest landed sample, carried.
type wake struct {
	mark seriesMark
	s    newestSample
}

// receive files a wake for the next tick, the newest per series.
func (e *batchEvaluator) receive(w wake) {
	e.carried.Add(1)
	e.mu.Lock()
	defer e.mu.Unlock()
	have, ok := e.inbox[w.mark]
	if !ok {
		e.inbox[w.mark] = w.s
		return
	}
	// Every sample a series landed is evaluated, in order.
	e.inbox[w.mark] = mergeSamples(have, w.s)
}

// compareMarks orders marks as the due table's primary key does, byte by byte
// (dueMarkOrderSQL): every statement that takes due marks (a landing's upsert,
// an evaluation's spend, a move's re-key) takes them in this one order, so two
// of them never wait on each other in a cycle.
func compareMarks(a, b seriesMark) int {
	for _, c := range [][2]string{{a.component, b.component}, {string(a.lane), string(b.lane)}, {a.key, b.key}, {a.instance, b.instance}, {a.source, b.source}} {
		if n := strings.Compare(c[0], c[1]); n != 0 {
			return n
		}
	}
	return 0
}

// allText is whether every sample reads as text v: a batch's earlier samples
// of a series may be passed over with its newest only when none of them changed
// it.
func allText(ss []newestSample, v string) bool {
	for _, s := range ss {
		if sampleText(s.value) != v {
			return false
		}
	}
	return true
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

// markColumns are marks as the due table's columns, with each one's time.
func markColumns(marks []seriesMark, ts func(seriesMark) time.Time) (comps, lanes, keys, insts, srcs []string, tss []time.Time) {
	for _, m := range marks {
		comps, lanes, keys = append(comps, m.component), append(lanes, string(m.lane)), append(keys, m.key)
		insts, srcs, tss = append(insts, m.instance), append(srcs, m.source), append(tss, ts(m))
	}
	return
}

// dueMarkInsertSQL upserts due marks ($1 components, $2 lanes, $3 keys, $4
// instances, $5 sources, $6 the newest sample time landed), keeping the newest
// time and the evaluation key the component resolves to now. A mark already
// there keeps its marked_at, so a series landing faster than a tick while its
// wakes are lost still ages into the backstop (and a mark a failed evaluation
// pushed back stays back), unless it was parked (parkReleasedSQL): a landing
// on a parked series makes it an ordinary mark, marked now. A component
// deleted since the landing resolved it has no mark.
var dueMarkInsertSQL = `insert into component_event_due (component_id, lane, key, instance, source, ts, marked_at, eval_key)
		select k.c, k.l, k.k, k.i, k.s, k.t, now(), ` + evalKeySQL("'component'", "k.c", "null::uuid", "null::uuid") + `
		from unnest($1::uuid[], $2::text[], $3::text[], $4::text[], $5::text[], $6::timestamptz[]) as k(c, l, k, i, s, t)
		where exists (select 1 from component x where x.id = k.c)
		on conflict (component_id, lane, key, instance, source) do update
			set ts = greatest(component_event_due.ts, excluded.ts), eval_key = excluded.eval_key,
				marked_at = ` + unparkedAtSQL

// dueMarkAnywaySQL is dueMarkInsertSQL for marks to evaluate whatever was
// evaluated before (wakeComponents): what a rule reads changed and no sample
// did, so the mark says it, for the backstop to read if the wake is lost.
var dueMarkAnywaySQL = strings.NewReplacer(
	"marked_at, eval_key)", "marked_at, evaluate_anyway, eval_key)",
	"k.t, now(), ", "k.t, now(), true, ",
	"on conflict (component_id, lane, key, instance, source) do update\n\t\t\tset ", "on conflict (component_id, lane, key, instance, source) do update\n\t\t\tset evaluate_anyway = true, ",
).Replace(dueMarkInsertSQL)

// unparkedAtSQL is the marked_at a landing leaves on a due mark already there:
// its own, unless the mark was parked, which the landing makes due now.
const unparkedAtSQL = `case when component_event_due.marked_at = 'infinity' then now() else component_event_due.marked_at end`

// parkReleasedSQL parks a due mark on every stored metric series of a rule's
// key on a component's instance ($1 component, $2 instance, $3 key): a firing
// that ended outside an evaluation (its instance ended, its endpoint went) left
// the series' stored value standing, so a landing that brings the same value
// back would read as unchanged (dueMarkOnChangeSQL) and evaluate nothing,
// though nothing the rule holds stands on it any more. A parked mark has
// marked_at infinity, so the backstop never reads it and no evaluation spends
// it (spendDue, lockDue); the next landing on the series finds it, marks the
// series whatever its value, and makes the mark an ordinary one. Its ts is
// -infinity, so any sample that lands spends it. A property series needs none:
// a property sample is always marked. Two records of one service on the
// component are two series of one source, and one mark.
var parkReleasedSQL = `insert into component_event_due (component_id, lane, key, instance, source, ts, marked_at, eval_key)
		select distinct on (ms.source collate "C") ms.owner_id, '` + string(rules.LaneMetric) + `', $3, ms.instance, ms.source, '-infinity'::timestamptz, 'infinity'::timestamptz, ` +
	evalKeySQL("'component'", "ms.owner_id", "null::uuid", "null::uuid") + `
		from metric_series ms
		where ms.owner_kind = 'component' and ms.owner_id = $1::uuid and ms.instance = $2
			and ms.metric_type_id = (select mt.id from metric_type_in_effect() mt where mt.name = $3)
		order by ms.source collate "C"
		on conflict (component_id, lane, key, instance, source) do update
			set ts = '-infinity', marked_at = 'infinity', eval_key = excluded.eval_key`

// passRead is what a pass did with a series whose marks it spends.
type passRead struct {
	// evaluated: it locked the series' mark, then evaluated the series.
	evaluated bool
	// ports are the ones it read as having lost a link.
	ports []string
}

// spendDue deletes the marks of the series given whose newest sample is no
// newer than the one evaluated (a mark a later landing moved stays).
//
// A write of a link leaves marks only an evaluation may spend. read holds, for
// each series a pass looked at, what it did with it: a mark asking to be
// evaluated anyway stays unless the pass evaluated it, and one naming ports that
// lost a link (lost_ports) stays unless the pass read them. A series read does
// not hold is spent whatever its mark says: nothing is left to evaluate.
func spendDue(ctx context.Context, q txQuerier, spend map[seriesMark]time.Time, read map[seriesMark]passRead) error {
	if len(spend) == 0 {
		return nil
	}
	marks := make([]seriesMark, 0, len(spend))
	for m := range spend {
		marks = append(marks, m)
	}
	slices.SortFunc(marks, compareMarks)
	comps, lanes, keys, insts, srcs, tss := markColumns(marks, func(m seriesMark) time.Time { return spend[m] })
	saw, evaluated := make([]*string, len(marks)), make([]bool, len(marks))
	for i, m := range marks {
		if r, ok := read[m]; ok {
			list, _ := json.Marshal(append([]string{}, r.ports...)) // strings always marshal
			saw[i], evaluated[i] = new(string(list)), r.evaluated
		}
	}
	// The marks are locked in compareMarks' order before the delete, which would
	// otherwise take them in whatever order its join reads them.
	if _, err := q.Exec(ctx, `delete from component_event_due d
		using (select p.component_id, p.lane, p.key, p.instance, p.source from component_event_due p
			join unnest($1::uuid[], $2::text[], $3::text[], $4::text[], $5::text[], $6::timestamptz[], $7::text[], $8::boolean[]) as k(c, l, k, i, s, t, saw, evaluated)
				on p.component_id = k.c and p.lane = k.l and p.key = k.k and p.instance = k.i and p.source = k.s and p.ts <= k.t and p.marked_at < 'infinity'
				and (k.saw is null or ((k.evaluated or not p.evaluate_anyway)
					and (p.lost_ports is null or p.lost_ports <@ array(select jsonb_array_elements_text(k.saw::jsonb)))))
			order by `+dueMarkOrderSQL("p")+` for update of p) x
		where d.component_id = x.component_id and d.lane = x.lane and d.key = x.key and d.instance = x.instance and d.source = x.source`,
		comps, lanes, keys, insts, srcs, tss, saw, evaluated); err != nil {
		return fmt.Errorf("storage: spend due marks: %w", err)
	}
	return nil
}

// lockDue takes the marks spendDue would spend, FOR UPDATE in compareMarks'
// order, without spending them. An evaluation takes them after its rules' rows
// and before any transition reaches a component's health lock, the order a
// move takes them in (the rule rows, then the marks, then health: ownersMoved
// and recomputeOrDefer), so the two never wait on each other in a cycle. The
// marks are spent at the evaluation's end, still under these locks.
//
// It returns the marks it locked. What an evaluation reads after this covers
// what those marks were written for, and no other: one written later may ask
// about a link the evaluation never saw.
func lockDue(ctx context.Context, q txQuerier, spend map[seriesMark]time.Time) (map[seriesMark]bool, error) {
	if len(spend) == 0 {
		return nil, nil
	}
	marks := make([]seriesMark, 0, len(spend))
	for m := range spend {
		marks = append(marks, m)
	}
	slices.SortFunc(marks, compareMarks)
	comps, lanes, keys, insts, srcs, tss := markColumns(marks, func(m seriesMark) time.Time { return spend[m] })
	rows, err := q.Query(ctx, `select p.component_id::text, p.lane, p.key, p.instance, p.source from component_event_due p
		join unnest($1::uuid[], $2::text[], $3::text[], $4::text[], $5::text[], $6::timestamptz[]) as k(c, l, k, i, s, t)
			on p.component_id = k.c and p.lane = k.l and p.key = k.k and p.instance = k.i and p.source = k.s and p.ts <= k.t and p.marked_at < 'infinity'
		order by `+dueMarkOrderSQL("p")+` for update of p`,
		comps, lanes, keys, insts, srcs, tss)
	if err != nil {
		return nil, fmt.Errorf("storage: lock due marks: %w", err)
	}
	locked := map[seriesMark]bool{}
	var m seriesMark
	var lane string
	if _, err := pgx.ForEachRow(rows, []any{&m.component, &lane, &m.key, &m.instance, &m.source}, func() error {
		m.lane = rules.Lane(lane)
		locked[m] = true
		return nil
	}); err != nil {
		return nil, fmt.Errorf("storage: lock due marks: %w", err)
	}
	return locked, nil
}

// lockReleaseDue takes, FOR UPDATE in lockDue's order, every due mark on the
// metric series of the rules given on a component (rs[i] at instances[i]),
// parked or not: the marks a release parks (parkReleasedSQL). A release takes
// them after the rules' rows and before the series locks, the order an
// evaluation takes its marks and its series locks in (lockDue, then prepare),
// so a release that parks a mark and an evaluation spending it never wait on
// each other in a cycle. A property rule parks nothing, and takes none.
func lockReleaseDue(ctx context.Context, q txQuerier, component string, rs []EventRule, instances [][]string) error {
	var keys, insts []string
	for i, r := range rs {
		if r.SampleLane != rules.LaneMetric {
			continue
		}
		for _, in := range instances[i] {
			keys, insts = append(keys, r.SampleKey), append(insts, in)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	if _, err := q.Exec(ctx, `select 1 from component_event_due p
		join unnest($2::text[], $3::text[]) as k(k, i) on p.key = k.k and p.instance = k.i
		where p.component_id = $1::uuid and p.lane = '`+string(rules.LaneMetric)+`'
		order by `+dueMarkOrderSQL("p")+` for update of p`, component, keys, insts); err != nil {
		return fmt.Errorf("storage: lock the released series' due marks: %w", err)
	}
	return nil
}

// requeueDue moves the marks of series whose evaluation failed to the back of
// the backstop's queue: their marked_at becomes now, so they are evaluated again
// after a tick, behind every mark already waiting. A landing that marks the
// series again keeps that time (dueMarkInsertSQL), and a wake still evaluates it
// at once.
func requeueDue(ctx context.Context, q txQuerier, marks []seriesMark) error {
	if len(marks) == 0 {
		return nil
	}
	marks = slices.Clone(marks)
	slices.SortFunc(marks, compareMarks)
	comps, lanes, keys, insts, srcs, _ := markColumns(marks, func(seriesMark) time.Time { return time.Time{} })
	if _, err := q.Exec(ctx, `update component_event_due d set marked_at = greatest(d.marked_at, now())
		from (select p.component_id, p.lane, p.key, p.instance, p.source from component_event_due p
			join unnest($1::uuid[], $2::text[], $3::text[], $4::text[], $5::text[]) as k(c, l, k, i, s)
				on p.component_id = k.c and p.lane = k.l and p.key = k.k and p.instance = k.i and p.source = k.s
			order by `+dueMarkOrderSQL("p")+` for update of p) x
		where d.component_id = x.component_id and d.lane = x.lane and d.key = x.key and d.instance = x.instance and d.source = x.source`,
		comps, lanes, keys, insts, srcs); err != nil {
		return fmt.Errorf("storage: requeue due marks: %w", err)
	}
	return nil
}

// ---- the tick ----

// fallbackAge is how old a due mark must be before the tick
// reads it from Postgres: a tick, so a mark whose wake is on its way is not
// read twice.
const fallbackAge = time.Second

// wakeRecovery is what the pipeline's durable work record does after a crash.
const wakeRecovery = "the wakes are memory only, the due marks under them durable: a crash loses the wakes in flight and the restarted holder evaluates their marks from Postgres a tick later"

// evaluateCarried evaluates the wakes received since the last tick: a property
// value the landing's transition guard held back (the one last evaluated) and
// a sample the owner skip passes over are spent unevaluated, the rest evaluated on
// their carried samples. The skip never passes over a sample whose landing
// unparked its mark: a release may have run on another replica, whose memory
// of the series is not this one's.
func (e *batchEvaluator) evaluateCarried(ctx context.Context, view ruleView) error {
	e.mu.Lock()
	inbox := e.inbox
	e.inbox = map[seriesMark]newestSample{}
	e.mu.Unlock()
	if len(inbox) == 0 {
		return nil
	}
	e.oprint.at(view.epoch)
	// A wake for a component whose key this replica does not hold (it moved,
	// or was never this replica's) is dropped, its mark left for the replica
	// that holds it: nothing is evaluated or spent for a key not held.
	holding := e.heldForPass(ctx)
	marks := make([]seriesMark, 0, len(inbox))
	for m := range inbox {
		if !holding.kept(rules.OwnerComponent, m.component) {
			e.dropped.Add(1)
			delete(inbox, m)
			continue
		}
		marks = append(marks, m)
	}
	slices.SortFunc(marks, compareMarks)
	spend := map[seriesMark]time.Time{}
	passed := map[seriesMark]time.Time{}
	var todo []seriesMark
	skips := 0
	// A series a rule reading variables is on is printed with the values they
	// resolve to on its component, read once for the pass.
	suffix, err := e.variableSuffixes(ctx, marks, view)
	if err != nil {
		return err
	}
	for _, m := range marks {
		s := inbox[m]
		spend[m] = s.ts
		v := sampleText(s.value)
		switch {
		case view.safe[m.key] && !s.unparked && e.oprint.unchanged(m, v+suffix[m]) && allText(s.prior, v):
			passed[m] = s.ts
			skips++
		default:
			todo = append(todo, m)
		}
	}
	if len(passed) > 0 {
		sctx, done := beginEval(ctx, EvalComponentEvent)
		evalVisited(sctx, skips)
		for range skips {
			evalSkipped(sctx)
		}
		// Passed over unevaluated, so a mark a write of a link left stays.
		unread := make(map[seriesMark]passRead, len(passed))
		for m := range passed {
			unread[m] = passRead{}
		}
		err := spendDue(sctx, e.p.pool, passed, unread)
		done()
		if err != nil {
			return err
		}
	}
	return e.evaluateAll(ctx, todo, evaluateOpts{carried: inbox, spend: spend, prints: true, suffix: suffix})
}

// variableSuffixes is, for each mark on a key a rule reading variables is on,
// what its print holds of them: the values they resolve to down its
// component's cascade. One statement for the pass, none when no rule reads a
// variable.
func (e *batchEvaluator) variableSuffixes(ctx context.Context, marks []seriesMark, view ruleView) (map[seriesMark]string, error) {
	if len(view.varNames) == 0 {
		return nil, nil
	}
	var comps []string
	for _, m := range marks {
		if view.varKeys[m.key] {
			comps = append(comps, m.component)
		}
	}
	vp, err := variablePrints(ctx, e.p.pool, comps, nil, view.varNames)
	if err != nil {
		return nil, err
	}
	out := map[seriesMark]string{}
	for _, m := range marks {
		if view.varKeys[m.key] {
			out[m] = "|" + vp[m.component]
		}
	}
	return out, nil
}

// evaluateEvents is the pipeline's component event pass: the wakes received,
// evaluated on their carried samples (the rule view is read only when there are
// some), then the due marks no wake served.
func (e *batchEvaluator) evaluateEvents(ctx context.Context) error {
	e.mu.Lock()
	waiting := len(e.inbox)
	e.mu.Unlock()
	if waiting > 0 {
		view, err := e.loadRuleView(ctx)
		if err != nil {
			return err
		}
		if err := e.evaluateCarried(ctx, view); err != nil {
			return err
		}
	}
	return e.evaluateFallback(ctx)
}

// backstopBatch is the most due marks one backstop read takes: a backlog
// after an outage drains over passes, oldest first.
const backstopBatch = 2000

// evaluateFallback evaluates the due marks this replica holds that no wake evaluated:
// older than a tick, their samples read from Postgres. The marks of the keys this
// replica holds are an index search on the mark's evaluation key; a mark whose key
// a move left behind is re-keyed to the owner that now holds it, and left.
func (e *batchEvaluator) evaluateFallback(ctx context.Context) error {
	holding := e.heldForPass(ctx)
	mine, args := holding.inSQL().where("d.eval_key", 2)
	// The read is the drain's, on the component event rules' account.
	rctx, done := beginEval(ctx, EvalComponentEvent)
	rows, err := e.p.pool.Query(rctx, `select d.component_id::text, d.lane, d.key, d.instance, d.source, d.ts, d.evaluate_anyway from component_event_due d
		where d.marked_at <= now() - $1::interval`+mine+` order by d.marked_at limit `+fmt.Sprint(backstopBatch),
		append([]any{fallbackAge}, args...)...)
	if err != nil {
		done()
		return fmt.Errorf("storage: read due marks: %w", err)
	}
	spend := map[seriesMark]time.Time{}
	var marks []seriesMark
	anyway := map[seriesMark]bool{}
	for rows.Next() {
		var m seriesMark
		var lane string
		var ts time.Time
		var forced bool
		if err := rows.Scan(&m.component, &lane, &m.key, &m.instance, &m.source, &ts, &forced); err != nil {
			rows.Close()
			done()
			return err
		}
		m.lane = rules.Lane(lane)
		marks, spend[m] = append(marks, m), ts
		if forced {
			anyway[m] = true
		}
	}
	rows.Close()
	done()
	if err := rows.Err(); err != nil {
		return err
	}
	var mine2 []seriesMark
	var moved []string
	for _, m := range marks {
		if holding.kept(rules.OwnerComponent, m.component) {
			mine2 = append(mine2, m)
		} else {
			moved = append(moved, m.component)
		}
	}
	if len(moved) > 0 {
		if err := rekeyDueMarks(ctx, e.p.pool, moved); err != nil {
			return err
		}
	}
	if len(mine2) == 0 {
		return nil
	}
	slices.SortFunc(mine2, compareMarks)
	e.fallbacks.Add(int64(len(mine2)))
	return e.evaluateAll(ctx, mine2, evaluateOpts{spend: spend, anyway: anyway, prints: true})
}

// dueMarkOrderSQL is compareMarks' order over the due table aliased t: its
// primary key, the text columns compared byte by byte as Go compares them.
func dueMarkOrderSQL(t string) string {
	return t + `.component_id, ` + t + `.lane collate "C", ` + t + `.key collate "C", ` + t + `.instance collate "C", ` + t + `.source collate "C"`
}

// rekeyDueMarks sets the evaluation key of the due marks of comps to the one their
// components resolve to now, in compareMarks' order (#3322's pattern
// for a calc mark): a move changes the key, and the move's transaction re-keys
// the marks it knows of.
func rekeyDueMarks(ctx context.Context, q txQuerier, comps []string) error {
	if len(comps) == 0 {
		return nil
	}
	key := evalKeySQL("'component'", "p.component_id", "null::uuid", "null::uuid")
	if _, err := q.Exec(ctx, `update component_event_due m set eval_key = k.eval_key
		from (select p.component_id, p.lane, p.key, p.instance, p.source, `+key+` as eval_key from component_event_due p
			where p.component_id = any($1::uuid[]) order by `+dueMarkOrderSQL("p")+` for update of p) k
		where m.component_id = k.component_id and m.lane = k.lane and m.key = k.key and m.instance = k.instance and m.source = k.source
			and m.eval_key is distinct from k.eval_key`, comps); err != nil {
		return fmt.Errorf("storage: rekey due marks: %w", err)
	}
	return nil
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

// forget drops what a series was last evaluated at.
func (o *ownerPrints) forget(m seriesMark) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.by[m.component], m)
}

// moved forgets what a move reached: the components it names, the series a
// release let go of, or every owner when a variable was written.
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
	for _, r := range mv.released {
		for m := range o.by[r.component] {
			if m.lane == r.lane && m.key == r.key && m.instance == r.instance {
				delete(o.by[r.component], m)
			}
		}
	}
}

// stepRecorderKey carries, on an evaluation's context, what each rule's step
// left its streak at (stepRule), for the owner skip.
type stepRecorderKey struct{}

func stepRecorded(ctx context.Context, next rules.Streak) {
	if rec, ok := ctx.Value(stepRecorderKey{}).(func(rules.Streak)); ok {
		rec(next)
	}
}

// ruleView is the tick's read of the component event rules: the keys they
// read, the keys the owner skip may pass over (no rule on them reads a
// window or an age, or is bound with criteria of its own), the keys whose
// rules read variables and the names of those variables (the skip holds the
// values they resolve to in its print), and the epoch, which moves with any
// rule or binding write.
type ruleView struct {
	varKeys    map[string]bool
	varNames   []string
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
	v := ruleView{keys: map[string]bool{}, safe: map[string]bool{}, varKeys: map[string]bool{}}
	unsafe := map[string]bool{}
	varNames := map[string]bool{}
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
		} else if j, err := e.p.judges.judge(r); err == nil && j.ReadsVariables() {
			v.varKeys[r.SampleKey] = true
			for _, n := range j.Variables() {
				varNames[n] = true
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return ruleView{}, err
	}
	for k := range v.keys {
		v.safe[k] = !unsafe[k]
	}
	v.varNames = sortedKeys(varNames)
	v.epoch = b.String()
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
	return !j.ReadsAge() && !(r.SampleWindow > 0 && j.ReadsWindow())
}

// counters for Stats.
type wakeCounters struct {
	carried, dropped, fallbacks, dueRows atomic.Int64
}

func (c *wakeCounters) report() *WakeStats {
	return &WakeStats{Carried: c.carried.Load(), Dropped: c.dropped.Load(), Fallbacks: c.fallbacks.Load(), DueMarkRows: c.dueRows.Load()}
}
