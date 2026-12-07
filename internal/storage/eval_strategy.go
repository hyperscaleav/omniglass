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
// accounting costs several ctx.Value lookups per sample evaluated (beginEval's,
// then evalCounted's for each rule evaluated, evalSkipped's for each passed
// over and evalTransitioned's for each transition), each a walk up the
// context chain that finds nothing: no allocation and no statement.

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
// (Transitions), how many it passed over because their inputs read as they
// did when last evaluated (Skips, the fingerprint skip), and the wall time
// it took. The statements it issued carry
// its kind on their context (EvalKindOf), for a query tracer to count.
type EvalCost struct {
	Kind        EvalKind
	Evaluations int
	Transitions int
	Skips       int
	Took        time.Duration
	// Rules is the evaluations of those counted, by the rule that was
	// evaluated (#3281): what a unit's Took is shared among, by evaluations,
	// to attribute time to a rule. A unit that evaluated rules of more than
	// one id reports each; nil for a unit with no evaluation or none that
	// named its rule.
	Rules map[string]int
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
	kind                            EvalKind
	evaluations, transitions, skips int
	rules                           map[string]int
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
		a.Evaluated(EvalCost{Kind: kind, Evaluations: rec.evaluations, Transitions: rec.transitions, Skips: rec.skips, Took: time.Since(start), Rules: rec.rules})
	}
}

// evalCounted counts one rule evaluated at one owner on ctx's evaluation.
func evalCounted(ctx context.Context) {
	if r, ok := ctx.Value(evalRecordKey{}).(*evalRecord); ok {
		r.evaluations++
	}
}

// evalRuleCounted is evalCounted for a rule whose id is known: the evaluation
// is also booked to the rule (#3281).
func evalRuleCounted(ctx context.Context, ruleID string) {
	if r, ok := ctx.Value(evalRecordKey{}).(*evalRecord); ok {
		r.evaluations++
		if ruleID != "" {
			if r.rules == nil {
				r.rules = map[string]int{}
			}
			r.rules[ruleID]++
		}
	}
}

// evalSkipped counts one evaluation the fingerprint skip passed over.
func evalSkipped(ctx context.Context) {
	if r, ok := ctx.Value(evalRecordKey{}).(*evalRecord); ok {
		r.skips++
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

// EvaluatorOptions are a candidate's knobs: Workers for the parallel one,
// BatchSize for the set-based ones, and for the wake candidate the bus its
// replicas share (Wakes; nil makes one of its own that drops nothing). Zero
// takes the default.
type EvaluatorOptions struct {
	Workers   int
	BatchSize int
	Wakes     *WakeBus
	// Now is the clock fingerprints age by; nil is time.Now.
	Now func() time.Time
}

// The defaults: eight workers, two hundred marks or owners a batch.
const (
	defaultWorkers   = 8
	defaultBatchSize = 200
)

func (o EvaluatorOptions) withDefaults() EvaluatorOptions {
	if o.Workers < 1 {
		o.Workers = defaultWorkers
	}
	if o.BatchSize < 1 {
		o.BatchSize = defaultBatchSize
	}
	return o
}

// evaluators are the candidates by name, in the order the bench runs them
// (the #3249 numbering).
var evaluators = []struct {
	name string
	make func(*PG, EvaluatorOptions) Evaluator
}{
	{"per-mark-serial", func(p *PG, _ EvaluatorOptions) Evaluator { return baselineEvaluator{p} }},
	{"per-mark-parallel", func(p *PG, o EvaluatorOptions) Evaluator { return parallelEvaluator{p, o.Workers} }},
	{"set-batch", batched("set-batch", batchMode{})},
	{"set-batch-skip", batched("set-batch-skip", batchMode{skip: true})},
	{"set-batch-async", batched("set-batch-async", batchMode{async: true})},
	{"owner-map", batched("owner-map", batchMode{skip: true, ownerMap: true})},
	{"wake-carried", batched("wake-carried", batchMode{skip: true, ownerMap: true, durable: true, carry: true})},
	{"due-marks", batched("due-marks", batchMode{skip: true, ownerMap: true, durable: true})},
	{"watermark", batched("watermark", batchMode{skip: true, ownerMap: true, watermark: true})},
	{"production", func(p *PG, o EvaluatorOptions) Evaluator {
		// The bench drives the pipeline as the server does: a landing wakes
		// the evaluator and the tick judges.
		p.eventsDriven.Store(true)
		return productionEvaluator{p, NewPipeline(p, PipelineOptions{BatchSize: o.BatchSize, Now: o.Now})}
	}},
}

// batched makes a set-based candidate of mode.
func batched(name string, mode batchMode) func(*PG, EvaluatorOptions) Evaluator {
	return func(p *PG, o EvaluatorOptions) Evaluator { return newBatchEvaluator(p, name, o, mode) }
}

// EvaluatorNames are the candidates' names, in the bench's order.
func EvaluatorNames() []string {
	out := make([]string, len(evaluators))
	for i, e := range evaluators {
		out[i] = e.name
	}
	return out
}

// Evaluator is the candidate named name on this gateway, at its defaults.
func (p *PG) Evaluator(name string) (Evaluator, error) {
	return p.EvaluatorWith(name, EvaluatorOptions{})
}

// EvaluatorWith is the candidate named name on this gateway, with o.
func (p *PG) EvaluatorWith(name string, o EvaluatorOptions) (Evaluator, error) {
	o = o.withDefaults()
	for _, e := range evaluators {
		if e.name == name {
			return e.make(p, o), nil
		}
	}
	return nil, fmt.Errorf("storage: no evaluator %q (have %v)", name, EvaluatorNames())
}

// baselineCalcBatch is the most marks one calc tick serves: the server's
// pass (Pipeline.CalcTick) and the baseline's alike.
const baselineCalcBatch = 500

// baselineEvaluator is candidate 1, today's evaluators unchanged: a
// component event rule judges each sample in the batch's transaction (per
// mark, serially), the calc tick drains the owned pending marks one
// transaction each (DrainCalcPending), and the sweep acts on the due event
// rule streaks and evaluates the systems whose standard rules are due
// (sweepEventRulesAndSystems).
type baselineEvaluator struct{ p *PG }

func (b baselineEvaluator) Name() string { return "per-mark-serial" }

func (b baselineEvaluator) Land(ctx context.Context, batch IngestBatch) (LandResult, error) {
	return b.p.LandBatch(withIngestEvents(ctx, eventsJudged), batch)
}

func (b baselineEvaluator) CalcTick(ctx context.Context) (CalcDrain, error) {
	return b.p.DrainCalcPending(withIngestEvents(ctx, eventsJudged), baselineCalcBatch)
}

func (b baselineEvaluator) Sweep(ctx context.Context, now time.Time) error {
	return b.p.sweepEventRulesAndSystems(ctx, now)
}
