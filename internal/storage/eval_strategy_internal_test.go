package storage

import (
	"context"
	"testing"
)

type costs []EvalCost

func (c *costs) Evaluated(e EvalCost) { *c = append(*c, e) }

// With an account on the context an evaluation reports its kind, its
// evaluations and its transitions once, and its statements' context names
// the kind; without one the accounting changes nothing.
func TestEvalAccountingReportsOnlyWhereAsked(t *testing.T) {
	t.Parallel()
	bare := context.Background()
	ctx, done := beginEval(bare, EvalSystemCalc)
	evalCounted(ctx)
	evalTransitioned(ctx)
	done()
	if ctx != bare {
		t.Fatal("an evaluation with no account wrapped its context")
	}
	if _, ok := EvalKindOf(ctx); ok {
		t.Fatal("an evaluation with no account named a kind")
	}

	var got costs
	ctx, done = beginEval(WithEvalAccount(bare, &got), EvalComponentEvent)
	if k, ok := EvalKindOf(ctx); !ok || k != EvalComponentEvent {
		t.Fatalf("the evaluation's context names %q, %v; want component_event", k, ok)
	}
	evalCounted(ctx)
	evalCounted(ctx)
	evalTransitioned(ctx)
	done()
	if len(got) != 1 || got[0].Kind != EvalComponentEvent || got[0].Evaluations != 2 || got[0].Transitions != 1 {
		t.Fatalf("reported %+v, want one component event cost of 2 evaluations and 1 transition", got)
	}
}

func TestEveryEvaluatorNameResolves(t *testing.T) {
	t.Parallel()
	p := &PG{}
	for _, name := range EvaluatorNames() {
		e, err := p.Evaluator(name)
		if err != nil || e.Name() != name {
			t.Fatalf("evaluator %q: %v, %v", name, e, err)
		}
	}
	if _, err := p.Evaluator("no-such"); err == nil {
		t.Fatal("an unknown evaluator resolved")
	}
}
