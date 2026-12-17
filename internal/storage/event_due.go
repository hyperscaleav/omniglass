package storage

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// Component event rules off the ingest transaction (#3309, #3249). A landing
// that carries a sample a component event rule reads writes that series' due
// mark (component_event_due) in its own transaction and evaluates nothing: it
// takes no rule row, raises no alarm and takes no health lock. Once the
// transaction commits it hands the samples themselves to the holder's evaluator
// through a Waker, the wake-up. The pipeline (Pipeline.EventTick) evaluates what
// the wakes carried, and a backstop reads the marks whose wake never arrived,
// so correctness rests on the durable marks and never on the wake.
//
// A landing that reaches the series without a sampleWrite (a calc rule's
// output, written by the drain's transaction) marks and wakes the same way,
// once its transaction commits, so a calc output is evaluated like any other
// sample and not inline in the drain.

// Wake is one series' newest sample a landing committed, carried to the
// evaluator that holds the component's evaluation key.
type Wake struct {
	Lane                             rules.Lane
	Component, Key, Instance, Source string
	TS                               time.Time
	Value                            any
	// EvalKey is the evaluation key the component's rules are evaluated
	// under, which names the partition, and so the holder, the wake goes to.
	// Zero when it could not be resolved: the due mark carries that wake.
	EvalKey EvalKey
	// Prior is the samples of the series before this one that the same
	// landing carried, oldest first: the evaluator evaluates them in order.
	Prior []WakeSample
	// Unparked is whether the landing found the series' due mark parked
	// (parkReleasedSQL): what a rule held on the series was released outside
	// an evaluation, perhaps on another replica, so the holder evaluates the
	// sample whatever its skip remembers of the series.
	Unparked bool
}

// WakeSample is one earlier sample of a wake's series.
type WakeSample struct {
	TS    time.Time
	Value any
}

// Waker carries a landing's samples to the evaluator that holds their
// components, once the landing commits. A wake that is lost or never routed
// costs latency, never an evaluation: the due marks it stands for are read by
// the holder's backstop. Wake must return at once and never block a landing.
//
// The in-process implementation is the default; the server's NATS waker
// (internal/bus, #3249) is a Waker too, delivering a wake the node holds in
// process and publishing the rest to their partition's holder.
type Waker interface {
	Wake(ctx context.Context, wakes []Wake)
}

// WithWaker sets how a landing's wakes reach the holder's evaluator, in place of
// the in-process waker.
func WithWaker(w Waker) Option { return func(p *PG) { p.SetWaker(w) } }

// SetWaker replaces how a landing's wakes reach their holder; nil restores the
// in-process waker. The bus sets its NATS waker once its connection is up and
// clears it when it shuts down.
func (p *PG) SetWaker(w Waker) {
	if w == nil {
		p.waker.Store(nil)
		return
	}
	p.waker.Store(&w)
}

// ReceiveWakes files wakes a holder received in its pipeline's inbox and asks
// the event tick to run. The evaluator drops, when it evaluates, what this node
// does not hold, leaving the mark for the node that does.
func (p *PG) ReceiveWakes(wakes []Wake) {
	e := p.eventPipeline().e
	for _, wk := range wakes {
		m, s := wk.series()
		e.receive(wake{m, s})
	}
	p.kickEvents()
}

func (w Wake) series() (seriesMark, newestSample) {
	n := newestSample{ts: w.TS, value: w.Value, unparked: w.Unparked}
	for _, p := range w.Prior {
		n.prior = append(n.prior, newestSample{ts: p.TS, value: p.Value})
	}
	return seriesMark{w.Lane, w.Component, w.Key, w.Instance, w.Source}, n
}

// inProcessWaker files a wake in the gateway's own pipeline. It files every
// wake: the evaluator drops, when it evaluates, what this replica no longer holds,
// leaving the mark for the replica that does.
type inProcessWaker struct{ p *PG }

func (w inProcessWaker) Wake(_ context.Context, wakes []Wake) { w.p.ReceiveWakes(wakes) }

// kickEvents asks the event tick to run now, not at its next interval.
func (p *PG) kickEvents() {
	select {
	case p.eventKick <- struct{}{}:
	default:
	}
}

// EventKicks is the channel the pipeline's event pass is kicked on: a landing
// that woke an evaluator sends on it, and the caller runs EventTick. Asking for
// it says the caller drives the evaluation, which is the server's; a gateway
// nobody drives (a library user, a test) evaluates its wakes itself, on the
// landing's goroutine, once the landing commits.
func (p *PG) EventKicks() <-chan struct{} {
	p.eventsDriven.Store(true)
	return p.eventKick
}

// EventTick is one pass of the pipeline's component event evaluation: the
// wakes received, then the due marks no wake served.
func (p *PG) EventTick(ctx context.Context) error {
	return p.eventPipeline().EventTick(ctx)
}

// settleEvents evaluates, on the caller's goroutine, what a gateway nobody drives
// was woken for.
func (p *PG) settleEvents(ctx context.Context) {
	if p.eventsDriven.Load() {
		return
	}
	// The landing's own commit hooks and collector are done with: an evaluation
	// on this context would hang its after-commit work on a finished attempt.
	ctx = context.WithValue(context.WithValue(ctx, commitHooksKey{}, nil), dueCollectorKey{}, nil)
	if err := p.eventPipeline().EventTick(ctx); err != nil && ctx.Err() == nil {
		slog.Warn("component event evaluation failed; the marks stay for the next tick", "facility", "rules", "error", err.Error())
	}
}

// eventPipeline is the gateway's pipeline, built on first use.
func (p *PG) eventPipeline() *Pipeline {
	p.pipelineMu.Lock()
	defer p.pipelineMu.Unlock()
	if p.pipeline == nil {
		p.pipeline = newPipeline(p, PipelineOptions{})
	}
	return p.pipeline
}

func (p *PG) wakeHolder() Waker {
	if w := p.waker.Load(); w != nil {
		return *w
	}
	return inProcessWaker{p}
}

// ---- the landing's side ----

// dueCollector is the series a write transaction landed that a component event
// rule may read, the newest sample of each, until its transaction writes their
// due marks (flushDue).
type dueCollector struct {
	series map[seriesMark]newestSample
}

type dueCollectorKey struct{}

// noteDue records a sample the landing is writing, for its due mark. A sample
// of a system or location owner, or a landing that does not leave its rules to
// the pipeline, records nothing.
func noteDue(ctx context.Context, lane rules.Lane, ownerKind, ownerID, key, instance, source string, ts time.Time, value any) {
	if ownerKind != rules.OwnerComponent || ingestEventsOf(ctx) != eventsDue {
		return
	}
	c, _ := ctx.Value(dueCollectorKey{}).(*dueCollector)
	if c == nil {
		return
	}
	if c.series == nil {
		c.series = map[seriesMark]newestSample{}
	}
	m := seriesMark{lane, ownerID, key, instance, source}
	// Every sample is kept, in timestamp order: a series a batch carries twice
	// is evaluated by each, as an ingest evaluated them.
	n := newestSample{ts: ts, value: value}
	if have, ok := c.series[m]; ok {
		n = mergeSamples(have, n)
	}
	c.series[m] = n
}

// collectDue puts a collector on ctx for the write transaction tx, and returns
// the finish that writes its due marks: the write transaction that owns the
// collector (sampleWrite, or a drain writing a calc output) finishes it before
// it commits. A write nested in one that already collects finishes nothing.
func (p *PG) collectDue(ctx context.Context, tx pgx.Tx) (context.Context, func() error) {
	if ingestEventsOf(ctx) != eventsDue {
		return ctx, func() error { return nil }
	}
	if c, _ := ctx.Value(dueCollectorKey{}).(*dueCollector); c != nil {
		return ctx, func() error { return nil }
	}
	c := &dueCollector{}
	ctx = context.WithValue(ctx, dueCollectorKey{}, c)
	return ctx, func() error { return p.flushDue(ctx, tx, c) }
}

// flushDue writes the due marks of the collected series a component event rule
// reads, in tx, and, once tx commits, wakes their evaluator. A series whose
// value did not change is marked only when a rule on it needs the sample
// (writeDueMarksOnChange, #3358). A value some rule reads through a relationship
// marks the series of the components that read it, in the same write
// (readersOfLanding, #3634). The rules are
// read without a lock: a landing evaluates nothing, so a rule written beside it
// owes it no order, and a rule created after this read evaluates the series' newest
// sample on its own reconcile.
func (p *PG) flushDue(ctx context.Context, tx pgx.Tx, c *dueCollector) error {
	if len(c.series) == 0 {
		return nil
	}
	keys := map[string]bool{}
	for m := range c.series {
		keys[m.key] = true
	}
	safe, through, err := p.eventKeysRead(ctx, tx, sortedKeys(keys))
	if err != nil {
		return err
	}
	if len(safe) == 0 && len(through) == 0 {
		return nil
	}
	var readers []seriesMark
	if len(through) > 0 {
		if _, ok := tx.(*batchTx); !ok {
			tx = newBatchTx(tx) // both statements below ask for the metric lane's days
		}
		if readers, err = p.readersOfLanding(ctx, tx, c.series, through); err != nil {
			return err
		}
	}
	var wakes []wake
	for m, s := range c.series {
		if _, ok := safe[m.key]; ok {
			wakes = append(wakes, wake{m, s})
		}
	}
	slices.SortFunc(wakes, func(a, b wake) int { return compareMarks(a.mark, b.mark) })
	wakes, err = p.writeDueMarksOnChange(ctx, tx, wakes, safe, readers)
	if err != nil {
		return err
	}
	n := int64(len(wakes) + len(readers))
	out := make([]Wake, len(wakes))
	for i, w := range wakes {
		out[i] = Wake{Lane: w.mark.lane, Component: w.mark.component, Key: w.mark.key, Instance: w.mark.instance, Source: w.mark.source,
			TS: w.s.ts, Value: w.s.value, Unparked: w.s.unparked}
		for _, p := range w.s.prior {
			out[i].Prior = append(out[i].Prior, WakeSample{TS: p.ts, Value: p.value})
		}
	}
	if n == 0 {
		return nil
	}
	p.afterCommit(ctx, tx, func() {
		p.dueRows.Add(n)
		if len(readers) > 0 {
			p.kickEvents()
		}
		if len(out) > 0 {
			p.resolveEvalKeys(ctx, out)
			p.wakeHolder().Wake(ctx, out)
		}
	}, true)
	return nil
}

// afterCommit runs fn once tx commits: with the sample write's commit hooks
// when ctx belongs to one (and, when settle is set, then evaluates what a gateway
// nobody drives was woken for), else when the connection's transaction ends.
func (p *PG) afterCommit(ctx context.Context, tx pgx.Tx, fn func(), settle bool) {
	if h, ok := ctx.Value(commitHooksKey{}).(*commitHooks); ok {
		h.fns = append(h.fns, func() {
			fn()
			if settle {
				p.settleEvents(ctx)
			}
		})
		return
	}
	if p.changes != nil {
		p.changes.afterCommit(tx.Conn(), fn)
		return
	}
	fn()
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// resolveEvalKeys names each wake's evaluation key from the pipeline's
// component map, a read of the database only for a component it has not seen.
// A key that cannot be read leaves the wake without one, and its due mark
// carries it. The landing has committed, so its deadline no longer applies;
// the lookups get a bound of their own, so a database gone silent cannot hold
// the landing's lane.
func (p *PG) resolveEvalKeys(ctx context.Context, wakes []Wake) {
	keyMap := p.eventPipeline().e.keyMap
	if keyMap == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), evalKeyLookupBound)
	defer cancel()
	for i := range wakes {
		if k, err := keyMap.key(ctx, p.pool, wakes[i].Component); err == nil {
			wakes[i].EvalKey = k
		}
	}
}

// evalKeyLookupBound is how long a committed landing's eval-key lookups may
// take, as a worklist change's post-commit read is bounded.
const evalKeyLookupBound = time.Second

// eventKeysReadSQL reads the enabled rules on the keys $1, and those that read
// one of them through a relationship (#3634) by the rule's own upstream_keys,
// whose partial index holds only such rules: each rule row once, with no look
// in the read index. Each row says whether a binding overrides the criteria and
// whether the rule is on one of the keys itself.
var eventKeysReadSQL = `select exists (select 1 from component_event_rule_binding b where b.rule_id = r.id and (b.fire_criteria is not null or b.clear_criteria is not null)),
		r.own, ` + ruleCols("r.") + `
	from (select r.*, true as own from component_event_rule r where r.enabled and r.sample_key = any($1)
		union all
		select r.*, false from component_event_rule r where r.enabled and r.upstream_keys is not null and r.upstream_keys ?| $1
			and r.sample_key <> all($1)) r`

// eventKeysRead is the enabled component event rules' sample keys among keys,
// each with whether a sample of it that did not change moves nothing: no rule
// on the key reads a window, an age, a variable or a value through a
// relationship, or is bound with criteria of its own (the owner skip's test,
// skippable). through is the keys among keys that some enabled rule reads
// through a relationship (#3634), found by the same statement.
func (p *PG) eventKeysRead(ctx context.Context, tx pgx.Tx, keys []string) (safe, through map[string]bool, err error) {
	rows, err := tx.Query(ctx, eventKeysReadSQL, keys)
	if err != nil {
		return nil, nil, fmt.Errorf("storage: due marks: rule keys: %w", err)
	}
	defer rows.Close()
	safe, through = map[string]bool{}, map[string]bool{}
	for rows.Next() {
		var overridden, own bool
		r, err := scanEventRuleAfter(rows, &overridden, &own)
		if err != nil {
			return nil, nil, err
		}
		for _, k := range keys {
			if _, ok := r.upstream[k]; ok {
				through[k] = true
			}
		}
		if !own {
			continue
		}
		ok := !overridden
		if ok {
			j, jerr := p.judges.judge(r)
			ok = jerr == nil && !j.ReadsVariables() && !j.ReadsAge() && !j.ReadsUpstream() && !(r.SampleWindow > 0 && j.ReadsWindow())
		}
		if have, seen := safe[r.SampleKey]; !seen || have {
			safe[r.SampleKey] = ok
		}
	}
	return safe, through, rows.Err()
}

// dueMarkOnChangeSQL is dueMarkInsertSQL for a landing's marks, writing one
// only when the series needs evaluating again (#3358): $7 forces a series whose
// value cannot be compared (a property's, a text, one the batch carried at
// two values, a key a rule reads a window, an age or a variable of), $8 is the
// value the batch carried and $9 the time of its first sample. A series with
// no earlier stored sample, one whose earlier sample's value differs, one a
// rule on it holds a streak on, and one a rule or binding was written after
// its earlier sample landed (so no evaluation of it stood under the rules as
// they are), and one a release parked a mark on (parkReleasedSQL: what the rule
// held on it ended outside an evaluation) is marked; the rest is unchanged, and evaluating it again would find
// what the last evaluation did. A mark already there keeps its marked_at unless
// it was parked (dueMarkInsertSQL).
//
// $10 is whether the mark is for a series whose own samples did not land: a
// value its rules read through a relationship moved (#3634). Such a mark says
// so (upstream_moved) and names no sample time, and since no wake carries it, it
// is marked a tick ago, so the next pass reads it. It leaves a parked mark
// parked: what is parked has no live value to evaluate.
func dueMarkOnChangeSQL(days string) string {
	return `insert into component_event_due (component_id, lane, key, instance, source, ts, marked_at, eval_key, upstream_moved)
		select k.c, k.l, k.k, k.i, k.s, case when k.up then '-infinity' else k.t end, case when k.up then ` + readerMarkedAtSQL + ` else now() end,
			` + evalKeySQL("'component'", "k.c", "null::uuid", "null::uuid") + `, k.up
		from unnest($1::uuid[], $2::text[], $3::text[], $4::text[], $5::text[], $6::timestamptz[], $7::bool[], $8::float8[], $9::timestamptz[], $10::bool[])
			as k(c, l, k, i, s, t, force, v, t0, up)
		left join lateral (select x.ts, x.value from metric_series ms cross join lateral (` + metricAsOfSQL("ms.id", "k.t0", days) + `) x
			where not k.force and k.l = 'metric' and ms.owner_id = k.c and ms.instance = k.i and ms.source = k.s
				and ms.metric_type_id = (select mt.id from metric_type_in_effect() mt where mt.name = k.k)
			order by x.ts desc limit 1) p on true
		where exists (select 1 from component cx where cx.id = k.c)
			and (k.force or p.ts is null or p.value is distinct from k.v
				or exists (select 1 from component_event_rule_state st join component_event_rule r on r.id = st.rule_id
					where st.component_id = k.c and r.enabled and r.sample_key = k.k)
				or exists (select 1 from component_event_rule r where r.enabled and r.sample_key = k.k and r.updated_at >= p.ts)
				or exists (select 1 from component_event_rule_binding b join component_event_rule r on r.id = b.rule_id
					where r.enabled and r.sample_key = k.k and b.updated_at >= p.ts)
				or exists (select 1 from component_event_due pk where pk.component_id = k.c and pk.lane = k.l and pk.key = k.k
					and pk.instance = k.i and pk.source = k.s and pk.marked_at = 'infinity'))
		on conflict (component_id, lane, key, instance, source) do update
			set ts = greatest(component_event_due.ts, excluded.ts), eval_key = excluded.eval_key,
				upstream_moved = component_event_due.upstream_moved or (excluded.upstream_moved and component_event_due.marked_at < 'infinity'),
				marked_at = case when not excluded.upstream_moved then ` + unparkedAtSQL + `
					when component_event_due.marked_at = 'infinity' then component_event_due.marked_at
					else least(component_event_due.marked_at, excluded.marked_at) end`
}

// readerMarkedAtSQL is when a mark no wake carries is marked: far enough back
// that the next pass reads it (fallbackAge).
var readerMarkedAtSQL = fmt.Sprintf("now() - interval '%d milliseconds'", fallbackAge.Milliseconds())

// unparkedReturning is a due mark upsert that returns each mark it wrote, with
// whether the mark was parked before it (parkReleasedSQL). The park state is
// the old row's (RETURNING old, Postgres 18): the version the upsert locked
// and wrote over, not the one its snapshot read. A park that commits while
// the upsert waits on its row is the parked row the upsert unparks, so it
// reports it; a snapshot read would see the ordinary mark from before the
// wait, report nothing, and the holder would pass the series over as
// unchanged though the release left it to be evaluated again. A mark the
// upsert inserts has no old row and was not parked.
func unparkedReturning(upsert string) string {
	return upsert + `
			returning component_id, lane, key, instance, source, coalesce(old.marked_at = 'infinity', false)`
}

// writeDueMarksOnChange upserts a due mark for each wake whose series needs
// evaluating again (dueMarkOnChangeSQL), and returns those wakes. safe is the
// keys a rule reads, with whether an unchanged sample of the key moves
// nothing (eventKeysRead). A wake whose mark was parked comes back unparked.
//
// readers are the series to mark though none of their samples landed, because a
// value their rules read through a relationship moved (#3634). They go in the
// same statement, in one order with the rest, so two landings that mark each
// other's series never wait on one another in a circle. A series that is in both
// is the landing's: its rules read the new value when they evaluate its sample.
func (p *PG) writeDueMarksOnChange(ctx context.Context, tx pgx.Tx, wakes []wake, safe map[string]bool, readers []seriesMark) ([]wake, error) {
	if len(wakes)+len(readers) == 0 {
		return nil, nil
	}
	up := make([]bool, len(wakes))
	if len(readers) > 0 {
		wakes, up = withReaders(wakes, readers)
	}
	marks := make([]seriesMark, len(wakes))
	at := map[seriesMark]time.Time{}
	for i, w := range wakes {
		marks[i], at[w.mark] = w.mark, w.s.ts
	}
	comps, lanes, keys, insts, srcs, tss := markColumns(marks, func(m seriesMark) time.Time { return at[m] })
	force := make([]bool, len(wakes))
	vals := make([]float64, len(wakes))
	first := make([]time.Time, len(wakes))
	for i, w := range wakes {
		force[i], vals[i], first[i] = true, 0, w.s.ts
		if up[i] || w.mark.lane != rules.LaneMetric || !safe[w.mark.key] {
			continue
		}
		all := w.s.all()
		first[i] = all[0].ts
		v, ok := all[0].value.(float64)
		for _, smp := range all {
			if f, isF := smp.value.(float64); !isF || f != v {
				ok = false
			}
		}
		force[i], vals[i] = !ok, v
	}
	// A landing none of whose series can be compared (properties, or keys a rule
	// reads a window, an age or a variable of) needs no look at the stored
	// samples: every series is marked.
	var rows pgx.Rows
	var err error
	if len(readers) > 0 || slices.Contains(force, false) {
		var days string
		if days, err = p.metricLaneOf(ctx, tx); err != nil {
			return nil, err
		}
		rows, err = tx.Query(ctx, unparkedReturning(dueMarkOnChangeSQL(days)), comps, lanes, keys, insts, srcs, tss, force, vals, first, up)
	} else {
		rows, err = tx.Query(ctx, unparkedReturning(dueMarkInsertSQL), comps, lanes, keys, insts, srcs, tss)
	}
	if err != nil {
		return nil, fmt.Errorf("storage: write due marks: %w", err)
	}
	written := map[seriesMark]bool{} // whether the mark was parked
	for rows.Next() {
		var m seriesMark
		var lane string
		var unparked bool
		if err := rows.Scan(&m.component, &lane, &m.key, &m.instance, &m.source, &unparked); err != nil {
			rows.Close()
			return nil, err
		}
		m.lane = rules.Lane(lane)
		written[m] = unparked
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []wake
	for i, w := range wakes {
		if up[i] {
			continue
		}
		if unparked, ok := written[w.mark]; ok {
			w.s.unparked = unparked
			out = append(out, w)
		}
	}
	return out, nil
}

// withReaders is wakes with each of readers that is not among them already, in
// compareMarks' order, and which of the result are the readers.
func withReaders(wakes []wake, readers []seriesMark) ([]wake, []bool) {
	landed := make(map[seriesMark]bool, len(wakes))
	for _, w := range wakes {
		landed[w.mark] = true
	}
	all := slices.Clone(wakes)
	for _, m := range readers {
		if !landed[m] {
			all = append(all, wake{mark: m})
		}
	}
	slices.SortFunc(all, func(a, b wake) int { return compareMarks(a.mark, b.mark) })
	up := make([]bool, len(all))
	for i, w := range all {
		up[i] = !landed[w.mark]
	}
	return all, up
}
