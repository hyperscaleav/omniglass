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

// Two hash holders split every key between them, each holding exactly the
// keys it holds.
func TestHashEvalKeysSplitTheKeys(t *testing.T) {
	t.Parallel()
	keys := []EvalKey{FleetKey()}
	for i := range 50 {
		keys = append(keys, SystemKey(string(rune('a'+i%26))+string(rune('a'+i/26))))
	}
	a, b := HashEvalKey(0, 2, keys), HashEvalKey(1, 2, keys)
	ha, allA := a.Held()
	hb, _ := b.Held()
	if allA || len(ha)+len(hb) != len(keys) || len(ha) == 0 || len(hb) == 0 {
		t.Fatalf("held %d and %d of %d keys, want a split of all of them", len(ha), len(hb), len(keys))
	}
	for _, k := range keys {
		_, oa := a.Holds(k)
		_, ob := b.Holds(k)
		if oa == ob {
			t.Fatalf("key %s held by both or neither", k)
		}
	}
}

// An evaluation of a rule on a platform key (the server's and the outposts'
// own health) is counted as the platform's own as well; one on a fleet key
// is not.
func TestAPlatformKeysEvaluationIsCountedAsThePlatformsOwn(t *testing.T) {
	t.Parallel()
	var got costs
	ctx, done := beginEval(WithEvalAccount(context.Background(), &got), EvalComponentEvent)
	evalRuleCountedOn(ctx, "heap", "process-heap-size")
	evalRuleCountedOn(ctx, "temp", "temperature")
	done()
	if len(got) != 1 || got[0].Evaluations != 2 || got[0].Platform != 1 {
		t.Fatalf("reported %+v, want 2 evaluations, 1 of them the platform's own", got)
	}
}

// An evaluation counts the owners it read as visits, whether it evaluated
// them or passed them over; with no account on the context the count goes
// nowhere.
func TestEvalVisitsAreCountedOnTheEvaluationsAccount(t *testing.T) {
	t.Parallel()
	var got costs
	ctx, done := beginEval(WithEvalAccount(context.Background(), &got), EvalSystemEvent)
	evalVisited(ctx, 5)
	evalVisited(ctx, 2)
	evalCounted(ctx)
	evalSkipped(ctx)
	done()
	if len(got) != 1 || got[0].Visited != 7 || got[0].Evaluations != 1 || got[0].Skips != 1 {
		t.Fatalf("reported %+v, want one cost of 7 visits, 1 evaluation and 1 skip", got)
	}
	evalVisited(context.Background(), 3) // no account: nothing to count on, and no panic
}
