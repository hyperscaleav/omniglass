package platformmetric_test

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/platformmetric"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// A rule evaluated N times reports the time one evaluation took: its unit's
// time shared among the evaluations it held, by rule.
func TestARuleEvaluatedManyTimesReportsItsTimePerEvaluation(t *testing.T) {
	t.Parallel()
	l := platformmetric.NewEvalLedger(0)
	// One unit of 100 ms evaluated rule a four times and rule b once: a's
	// share is 80 ms over 4 evaluations, 20 ms each, as b's 20 ms over 1.
	l.Evaluated(storage.EvalCost{Kind: storage.EvalComponentCalc, Evaluations: 5, Took: 100 * time.Millisecond,
		Rules: map[string]int{"rule-a": 4, "rule-b": 1}})
	// Another unit: rule a twice in 80 ms, 40 ms each.
	l.Evaluated(storage.EvalCost{Kind: storage.EvalComponentCalc, Evaluations: 2, Took: 80 * time.Millisecond,
		Rules: map[string]int{"rule-a": 2}})
	rec := platformmetric.NewRecorder(time.Now)
	l.Sampler()(t.Context(), rec)
	got := flushed(rec)
	if g := got[writerclass.EvalRuleEvaluatedCount]["rule-a"]; g != 6 {
		t.Errorf("rule-a evaluated %v times, want 6", g)
	}
	// (80 ms + 80 ms) / 6 evaluations.
	if g := got[writerclass.EvalRuleDuration]["rule-a"]; math.Abs(g-160.0/6) > 1e-6 {
		t.Errorf("rule-a took %v ms an evaluation, want %v", g, 160.0/6)
	}
	if g := got[writerclass.EvalRuleDuration]["rule-b"]; math.Abs(g-20) > 1e-6 {
		t.Errorf("rule-b took %v ms an evaluation, want 20", g)
	}
}

// Only the costliest rules flush by name; the rest roll up per rule kind, the
// mean over every evaluation they made.
func TestOnlyTheCostliestRulesFlushByNameAndTheRestRollUpPerKind(t *testing.T) {
	t.Parallel()
	const top = 200
	l := platformmetric.NewEvalLedger(top)
	// 250 rules, rule-000 the cheapest and rule-249 the costliest: each
	// evaluated once, rule i taking i+1 ms.
	for i := range 250 {
		kind := storage.EvalComponentEvent
		if i%2 == 1 {
			kind = storage.EvalSystemEvent
		}
		l.Evaluated(storage.EvalCost{Kind: kind, Evaluations: 1, Took: time.Duration(i+1) * time.Millisecond,
			Rules: map[string]int{fmt.Sprintf("rule-%03d", i): 1}})
	}
	rec := platformmetric.NewRecorder(time.Now)
	l.Sampler()(t.Context(), rec)
	got := flushed(rec)
	if n := len(got[writerclass.EvalRuleDuration]); n != top {
		t.Fatalf("%d rules flushed by name, want the costliest %d", n, top)
	}
	if _, ok := got[writerclass.EvalRuleDuration]["rule-249"]; !ok {
		t.Error("the costliest rule was not flushed by name")
	}
	if _, ok := got[writerclass.EvalRuleDuration]["rule-000"]; ok {
		t.Error("the cheapest rule was flushed by name")
	}
	// The 50 cheapest are rule-000 to rule-049: 25 even (component_event,
	// 1, 3, ... 49 ms) and 25 odd (system_event, 2, 4, ... 50 ms).
	ce, se := got[writerclass.EvalTailEvaluatedCount][string(storage.EvalComponentEvent)], got[writerclass.EvalTailEvaluatedCount][string(storage.EvalSystemEvent)]
	if ce != 25 || se != 25 {
		t.Fatalf("tail evaluations = %v / %v, want 25 per kind", ce, se)
	}
	if m := got[writerclass.EvalTailDuration][string(storage.EvalComponentEvent)]; math.Abs(m-25) > 1e-6 {
		t.Errorf("component_event tail mean = %v ms, want 25 (the mean of 1, 3 ... 49)", m)
	}
	if m := got[writerclass.EvalTailDuration][string(storage.EvalSystemEvent)]; math.Abs(m-26) > 1e-6 {
		t.Errorf("system_event tail mean = %v ms, want 26 (the mean of 2, 4 ... 50)", m)
	}
}

// A driver's polls read as the mean samples one returned.
func TestADriverTaskReportsSamplesPerPoll(t *testing.T) {
	t.Parallel()
	c := platformmetric.NewCosts(0)
	c.Add("snmp", "task-1", 1, 12)
	c.Add("snmp", "task-1", 1, 18)
	c.Add("snmp", "task-1", 1, 15)
	rec := platformmetric.NewRecorder(time.Now)
	c.Take().Write(rec, platformmetric.TaskCostKeys, 1)
	got := flushed(rec)
	if g := got[writerclass.TaskPollSamples]["task-1"]; g != 15 {
		t.Errorf("samples per poll = %v, want 15", g)
	}
	if g := got[writerclass.TaskPollCount]["task-1"]; g != 3 {
		t.Errorf("polls = %v, want 3", g)
	}
}

// The evaluation queue per kind reads from the ledger: evaluations as
// arrivals, the time of every unit of the kind as service.
func TestTheEvaluationQueueOfAKindReadsEvaluationsAndTime(t *testing.T) {
	t.Parallel()
	l := platformmetric.NewEvalLedger(0)
	l.Evaluated(storage.EvalCost{Kind: storage.EvalSystemCalc, Evaluations: 3, Took: 90 * time.Millisecond})
	l.Evaluated(storage.EvalCost{Kind: storage.EvalSystemCalc, Took: 10 * time.Millisecond})
	got := l.Source(storage.EvalSystemCalc, 1)()
	if got.Arrivals != 3 || got.Service != 100*time.Millisecond || got.Workers != 1 {
		t.Fatalf("tally = %+v", got)
	}
	if other := l.Source(storage.EvalComponentCalc, 1)(); other.Arrivals != 0 {
		t.Fatalf("another kind tallied %+v", other)
	}
}

// The platform's own evaluations are written apart, by rule kind, each window
// (a zero too, so the latest figure is never a stale one), and a window
// starts from none.
func TestThePlatformsOwnEvaluationsAreWrittenApartByKind(t *testing.T) {
	t.Parallel()
	l := platformmetric.NewEvalLedger(0)
	l.Evaluated(storage.EvalCost{Kind: storage.EvalComponentEvent, Evaluations: 10, Platform: 4, Took: time.Millisecond})
	l.Evaluated(storage.EvalCost{Kind: storage.EvalComponentEvent, Evaluations: 3, Platform: 1, Took: time.Millisecond})
	s := l.Sampler()
	rec := platformmetric.NewRecorder(time.Now)
	s(t.Context(), rec)
	got := flushed(rec)[writerclass.EvalPlatformEvaluatedCount]
	if got["evaluation:component_event"] != 5 {
		t.Errorf("platform evaluations = %v, want 5 component event", got)
	}
	if v, ok := got["evaluation:system_calc"]; !ok || v != 0 {
		t.Errorf("a kind with none of the platform's own writes 0, got %v, %v", v, ok)
	}
	rec = platformmetric.NewRecorder(time.Now)
	s(t.Context(), rec)
	if g := flushed(rec)[writerclass.EvalPlatformEvaluatedCount]["evaluation:component_event"]; g != 0 {
		t.Errorf("the next window starts from %v, want 0", g)
	}
}
