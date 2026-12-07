package storage_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// rulesEvaluated keeps the rules an evaluation unit reports (#3281).
type rulesEvaluated struct {
	mu    sync.Mutex
	rules map[string]int
}

func (r *rulesEvaluated) Evaluated(c storage.EvalCost) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.rules == nil {
		r.rules = map[string]int{}
	}
	for id, n := range c.Rules {
		r.rules[id] += n
	}
}

// An evaluation names the rule it evaluated, so a unit's time can be booked to
// it: the tick evaluating a component event rule over three series reports that
// rule's id three times.
func TestAnEvaluationReportsTheRuleItEvaluated(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	names := []string{"cost-a", "cost-b", "cost-c"}
	for _, name := range names {
		if _, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: name}, f.all, f.all, f.all, f.all, f.all); err != nil {
			t.Fatal(err)
		}
	}
	rule := hotRule(t, f, names...)
	ev, err := f.gw.Evaluator("production")
	if err != nil {
		t.Fatal(err)
	}
	acct := &rulesEvaluated{}
	ctx = storage.WithEvalAccount(ctx, acct)
	b := storage.IngestBatch{BatchID: "rule-cost", Writer: storage.OutpostWriter("", "")}
	for _, c := range names {
		b.Groups = append(b.Groups, storage.IngestGroup{TaskID: "t-" + c, Writer: storage.OutpostWriter(c, "ep-"+c),
			Metrics: []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: c, Key: "room-temperature", Value: 35, Source: "poll", TS: time.Now()}}})
	}
	if res, err := ev.Land(ctx, b); err != nil || !res.Landed {
		t.Fatalf("land: %+v, %v", res, err)
	}
	if _, err := ev.CalcTick(ctx); err != nil {
		t.Fatal(err)
	}
	acct.mu.Lock()
	defer acct.mu.Unlock()
	if got := acct.rules[rule.ID]; got != len(names) {
		t.Fatalf("rule %s reported %d evaluations (%v), want %s", rule.ID, got, acct.rules, fmt.Sprint(len(names)))
	}
}
