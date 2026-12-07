package storage

import (
	"context"
	"fmt"
	"time"
)

// The evaluation strategies (#3340, under #3249). Each candidate way of
// evaluating the four rule kinds (component event, system event, component
// calc, system calc) is an Evaluator here, on the real Gateway and the pure
// rules package, so the evaluation bench (internal/evalbench) drives every
// candidate through one seam and compares them on one load. The winner
// becomes the pipeline, and the pipeline's PR deletes the losers.
//
// The evaluators also report what each evaluation cost, through an
// EvalAccount a caller puts on the context: aggregated in the caller's
// memory, never written per evaluation. With no account on the context the
// accounting is one context lookup per evaluation and nothing else.

// EvalKind is one of the four rule kinds, by tier.
type EvalKind string

// The four rule kinds.
const (
	EvalComponentEvent EvalKind = "component_event"
	EvalSystemEvent    EvalKind = "system_event"
	EvalComponentCalc  EvalKind = "component_calc"
	EvalSystemCalc     EvalKind = "system_calc"
)

// EvalKinds are the four kinds in report order.
func EvalKinds() []EvalKind {
	return []EvalKind{EvalComponentEvent, EvalSystemEvent, EvalComponentCalc, EvalSystemCalc}
}

// EvalCost is one unit of evaluation work as an evaluator reports it: the
// rules it evaluated at one owner (Evaluations, zero for a claim that found
// nothing to evaluate), how many of them moved a firing or a calc output
// (Transitions), and the wall time it took. The statements it issued carry
// its kind on their context (EvalKindOf), for a query tracer to count.
type EvalCost struct {
	Kind        EvalKind
	Evaluations int
	Transitions int
	Took        time.Duration
}

// EvalAccount receives each EvalCost, on the evaluating goroutine. It must
// aggregate in memory and return at once: it runs inside the evaluation's
// transaction.
type EvalAccount interface {
	Evaluated(EvalCost)
}

type evalAccountKey struct{}

type evalRecordKey struct{}

// evalRecord is one evaluation in progress, carried on its context.
type evalRecord struct {
	kind                     EvalKind
	evaluations, transitions int
}

// WithEvalAccount puts an account on ctx: every evaluation run under it
// reports its cost there.
func WithEvalAccount(ctx context.Context, a EvalAccount) context.Context {
	return context.WithValue(ctx, evalAccountKey{}, a)
}

// EvalKindOf is the kind of the evaluation ctx belongs to, for a query
// tracer attributing a statement to its rule kind.
func EvalKindOf(ctx context.Context) (EvalKind, bool) {
	if r, ok := ctx.Value(evalRecordKey{}).(*evalRecord); ok {
		return r.kind, true
	}
	return "", false
}

// beginEval opens one evaluation of kind on ctx when ctx carries an
// account, and returns the context its statements run under and the done
// that reports it. Without an account it returns ctx and a done that does
// nothing.
func beginEval(ctx context.Context, kind EvalKind) (context.Context, func()) {
	a, ok := ctx.Value(evalAccountKey{}).(EvalAccount)
	if !ok {
		return ctx, func() {}
	}
	rec := &evalRecord{kind: kind}
	start := time.Now()
	return context.WithValue(ctx, evalRecordKey{}, rec), func() {
		a.Evaluated(EvalCost{Kind: kind, Evaluations: rec.evaluations, Transitions: rec.transitions, Took: time.Since(start)})
	}
}

// evalCounted counts one rule evaluated at one owner on ctx's evaluation.
func evalCounted(ctx context.Context) {
	if r, ok := ctx.Value(evalRecordKey{}).(*evalRecord); ok {
		r.evaluations++
	}
}

// evalTransitioned counts one transition (a firing started or ended, a calc
// output that changed) on ctx's evaluation.
func evalTransitioned(ctx context.Context) {
	if r, ok := ctx.Value(evalRecordKey{}).(*evalRecord); ok {
		r.transitions++
	}
}

// Evaluator is one strategy for evaluating the four rule kinds, driven the
// way the server drives today's (internal/bus/server.go): Land lands an
// ingest batch, evaluating in its transaction what the strategy evaluates
// at ingest; CalcTick is one pass of the calc tick (every second on a
// server); Sweep is one pass of the rule sweep at now (every five seconds).
type Evaluator interface {
	Name() string
	Land(ctx context.Context, b IngestBatch) (LandResult, error)
	CalcTick(ctx context.Context) (CalcDrain, error)
	Sweep(ctx context.Context, now time.Time) error
}

// evaluators are the candidates by name, in the order the bench runs them.
var evaluators = []struct {
	name string
	make func(*PG) Evaluator
}{
	{"per-mark-serial", func(p *PG) Evaluator { return baselineEvaluator{p} }},
}

// EvaluatorNames are the candidates' names, in the bench's order.
func EvaluatorNames() []string {
	out := make([]string, len(evaluators))
	for i, e := range evaluators {
		out[i] = e.name
	}
	return out
}

// Evaluator is the candidate named name on this gateway.
func (p *PG) Evaluator(name string) (Evaluator, error) {
	for _, e := range evaluators {
		if e.name == name {
			return e.make(p), nil
		}
	}
	return nil, fmt.Errorf("storage: no evaluator %q (have %v)", name, EvaluatorNames())
}

// baselineCalcBatch is the most marks one calc tick serves, the server's
// calcTickBatch.
const baselineCalcBatch = 500

// baselineEvaluator is candidate 1, today's evaluators unchanged: a
// component event rule judges each sample in the batch's transaction (per
// mark, serially), the calc tick drains the owned pending marks one
// transaction each (DrainCalcPending), and the sweep acts on the due event
// rule streaks and evaluates the systems whose standard rules are due
// (SweepEventRules).
type baselineEvaluator struct{ p *PG }

func (b baselineEvaluator) Name() string { return "per-mark-serial" }

func (b baselineEvaluator) Land(ctx context.Context, batch IngestBatch) (LandResult, error) {
	return b.p.LandBatch(ctx, batch)
}

func (b baselineEvaluator) CalcTick(ctx context.Context) (CalcDrain, error) {
	return b.p.DrainCalcPending(ctx, baselineCalcBatch)
}

func (b baselineEvaluator) Sweep(ctx context.Context, now time.Time) error {
	return b.p.SweepEventRules(ctx, now)
}
