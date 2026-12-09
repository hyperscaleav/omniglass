package platformmetric

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// EvalLedger is what the evaluation pipeline reports of its own work
// (#3281): it is the pipeline's storage.EvalAccount, so every evaluation
// unit lands here, and from it come the evaluation queue per rule kind
// (evaluations arrived, time they took) and the live cost per rule (the
// unit's time shared among the rules it evaluated, by evaluations). It
// aggregates in memory and returns at once, as an account must.
type EvalLedger struct {
	kinds [4]kindTally
	rules *Costs
}

type kindTally struct {
	evaluations atomic.Int64
	nanos       atomic.Int64
	platform    atomic.Int64 // the platform's own evaluations, since the last window
}

// NewEvalLedger is an empty ledger flushing its costliest top rules by name
// (DefaultCostTop for zero).
func NewEvalLedger(top int) *EvalLedger { return &EvalLedger{rules: NewCosts(top)} }

func kindIndex(k storage.EvalKind) int {
	switch k {
	case storage.EvalComponentEvent:
		return 0
	case storage.EvalSystemEvent:
		return 1
	case storage.EvalComponentCalc:
		return 2
	case storage.EvalSystemCalc:
		return 3
	}
	return -1
}

// Evaluated is storage.EvalAccount. The unit's time counts toward its kind
// whatever it evaluated (a claim that found nothing still held the worker),
// and is shared among the rules it evaluated by their evaluations.
func (l *EvalLedger) Evaluated(c storage.EvalCost) {
	if l == nil {
		return
	}
	if i := kindIndex(c.Kind); i >= 0 {
		l.kinds[i].evaluations.Add(int64(c.Evaluations))
		l.kinds[i].nanos.Add(int64(c.Took))
		l.kinds[i].platform.Add(int64(c.Platform))
	}
	if c.Evaluations <= 0 {
		return
	}
	per := c.Took.Seconds() / float64(c.Evaluations)
	for id, n := range c.Rules {
		l.rules.Add(string(c.Kind), id, int64(n), per*float64(n))
	}
}

// Source is the queue of one rule kind, served by workers goroutines.
func (l *EvalLedger) Source(kind storage.EvalKind, workers int) QueueSource {
	i := kindIndex(kind)
	return func() QueueTally {
		if l == nil || i < 0 {
			return QueueTally{Workers: workers}
		}
		return QueueTally{Arrivals: l.kinds[i].evaluations.Load(), Service: time.Duration(l.kinds[i].nanos.Load()), Workers: workers}
	}
}

// Register adds the evaluation queue of every rule kind to q.
func (l *EvalLedger) Register(q *Queues, workers int) {
	for _, k := range storage.EvalKinds() {
		q.Register(capacity.EvaluationQueue(string(k)), l.Source(k, workers))
	}
}

// RuleCostKeys are the figures a rule's live cost is written as.
var RuleCostKeys = CostKeys{
	Mean: writerclass.EvalRuleDuration, Count: writerclass.EvalRuleEvaluatedCount,
	TailMean: writerclass.EvalTailDuration, TailCount: writerclass.EvalTailEvaluatedCount,
}

// Sampler flushes the window's per-rule cost: the costliest rules by name,
// the rest per rule kind, the mean in ms per evaluation. It also writes the
// window's evaluations of the platform's own rules by kind, a zero too, so
// the capacity forecast's latest figure is never an old window's.
func (l *EvalLedger) Sampler() Sampler {
	return func(_ context.Context, rec *Recorder) {
		if l == nil {
			return
		}
		l.rules.Take().Write(rec, RuleCostKeys, 1000)
		for _, k := range storage.EvalKinds() {
			if i := kindIndex(k); i >= 0 {
				rec.Count(writerclass.EvalPlatformEvaluatedCount, string(capacity.EvaluationQueue(string(k))), float64(l.kinds[i].platform.Swap(0)))
			}
		}
	}
}

var _ storage.EvalAccount = (*EvalLedger)(nil)
