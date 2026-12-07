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
// mark (component_event_due) in its own transaction and judges nothing: it
// takes no rule row, raises no alarm and takes no health lock. Once the
// transaction commits it hands the samples themselves to the owner's evaluator
// through a Waker, the wake-up. The pipeline (Pipeline.EventTick) judges what
// the wakes carried, and a backstop reads the marks whose wake never arrived,
// so correctness rests on the durable marks and never on the wake.
//
// A landing that reaches the series without a sampleWrite (a calc rule's
// output, written by the drain's transaction) marks and wakes the same way,
// once its transaction commits, so a calc output is judged like any other
// sample and not inline in the drain.

// Wake is one series' newest sample a landing committed, carried to the
// evaluator that owns the component.
type Wake struct {
	Lane                             rules.Lane
	Component, Key, Instance, Source string
	TS                               time.Time
	Value                            any
	// EvalKey is the evaluation key the component's rules are evaluated
	// under, which names the partition, and so the holder, the wake goes to.
	// Zero when it could not be resolved: the due mark carries that wake.
	EvalKey OwnerKey
	// Prior is the samples of the series before this one that the same
	// landing carried, oldest first: the evaluator judges them in order.
	Prior []WakeSample
}

// WakeSample is one earlier sample of a wake's series.
type WakeSample struct {
	TS    time.Time
	Value any
}

// Waker carries a landing's samples to the evaluator that owns their
// components, once the landing commits. A wake that is lost or never routed
// costs latency, never an evaluation: the due marks it stands for are read by
// the owner's backstop. Wake must return at once and never block a landing.
//
// The in-process implementation is the default; the server's NATS waker
// (internal/bus, #3249) is a Waker too, delivering a wake the node holds in
// process and publishing the rest to their partition's holder.
type Waker interface {
	Wake(ctx context.Context, wakes []Wake)
}

// WithWaker sets how a landing's wakes reach the owner's evaluator, in place of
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
// the event tick to run. The evaluator drops, when it judges, what this node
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
	n := newestSample{ts: w.TS, value: w.Value}
	for _, p := range w.Prior {
		n.prior = append(n.prior, newestSample{ts: p.TS, value: p.Value})
	}
	return seriesMark{w.Lane, w.Component, w.Key, w.Instance, w.Source}, n
}

// inProcessWaker files a wake in the gateway's own pipeline. It files every
// wake: the evaluator drops, when it judges, what this replica no longer owns,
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
// nobody drives (a library user, a test) judges its wakes itself, on the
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

// settleEvents judges, on the caller's goroutine, what a gateway nobody drives
// was woken for.
func (p *PG) settleEvents(ctx context.Context) {
	if p.eventsDriven.Load() {
		return
	}
	// The landing's own commit hooks and collector are done with: a judgment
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

func (p *PG) wakeOwner() Waker {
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
	// is judged by each, as an ingest judged them.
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
// reads, in tx, and, once tx commits, wakes their evaluator. The rules are
// read without a lock: a landing judges nothing, so a rule written beside it
// owes it no order, and a rule created after this read judges the series' newest
// sample on its own reconcile.
func (p *PG) flushDue(ctx context.Context, tx pgx.Tx, c *dueCollector) error {
	if len(c.series) == 0 {
		return nil
	}
	keys := map[string]bool{}
	for m := range c.series {
		keys[m.key] = true
	}
	rows, err := tx.Query(ctx, `select distinct sample_key from component_event_rule where enabled and sample_key = any($1)`, sortedKeys(keys))
	if err != nil {
		return fmt.Errorf("storage: due marks: rule keys: %w", err)
	}
	read, err := scanNames(rows, "due mark rule keys")
	if err != nil {
		return err
	}
	if len(read) == 0 {
		return nil
	}
	reads := map[string]bool{}
	for _, k := range read {
		reads[k] = true
	}
	var wakes []wake
	for m, s := range c.series {
		if reads[m.key] {
			wakes = append(wakes, wake{m, s})
		}
	}
	slices.SortFunc(wakes, func(a, b wake) int { return compareMarks(a.mark, b.mark) })
	n, err := writeDueMarks(ctx, tx, wakes)
	if err != nil {
		return err
	}
	out := make([]Wake, len(wakes))
	for i, w := range wakes {
		out[i] = Wake{Lane: w.mark.lane, Component: w.mark.component, Key: w.mark.key, Instance: w.mark.instance, Source: w.mark.source, TS: w.s.ts, Value: w.s.value}
		for _, p := range w.s.prior {
			out[i].Prior = append(out[i].Prior, WakeSample{TS: p.ts, Value: p.value})
		}
	}
	p.afterCommit(ctx, tx, func() {
		p.dueRows.Add(n)
		p.resolveEvalKeys(ctx, out)
		p.wakeOwner().Wake(ctx, out)
	}, true)
	return nil
}

// afterCommit runs fn once tx commits: with the sample write's commit hooks
// when ctx belongs to one (and, when settle is set, then judges what a gateway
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
// carries it.
func (p *PG) resolveEvalKeys(ctx context.Context, wakes []Wake) {
	owners := p.eventPipeline().e.owners
	if owners == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	for i := range wakes {
		if k, err := owners.key(ctx, p.pool, wakes[i].Component); err == nil {
			wakes[i].EvalKey = k
		}
	}
}
