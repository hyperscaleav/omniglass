package storage_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycount"
)

// The system event rules are on the pipeline's tick (#3356, ADR-3359): a
// member's sample makes its systems due and the tick evaluates them in
// set-based batches; a streak whose hold runs out with no further sample comes
// due by a stored time; and a system whose members read as they did, with a
// streak pending that has not run out, is passed over.

// skipAccount counts what the tick evaluated and what it passed over.
type skipAccount struct {
	mu                 sync.Mutex
	evaluated, skipped int
}

func (a *skipAccount) Evaluated(c storage.EvalCost) {
	if c.Kind != storage.EvalSystemEvent {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.evaluated += c.Evaluations
	a.skipped += c.Skips
}

func (a *skipAccount) counts() (evaluated, skipped int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.evaluated, a.skipped
}

// sysTickRig is a bench of systems evaluated by a counting gateway's pipeline.
type sysTickRig struct {
	*ruleBench
	counter *querycount.Counter
	pl      *storage.Pipeline
	cg      *storage.PG
	acct    *skipAccount
	ctx     context.Context
}

func newSysTickRig(t *testing.T, systems int, hold time.Duration) *sysTickRig {
	t.Helper()
	bf := newRuleBenchHeld(t, systems, hold)
	counter := querycount.New()
	cg, err := storage.NewPG(bf.ctx, bf.dsn, storage.WithQueryTracer(counter))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cg.Close)
	acct := &skipAccount{}
	r := &sysTickRig{ruleBench: bf, counter: counter, cg: cg, acct: acct, ctx: storage.WithEvalAccount(bf.ctx, acct)}
	r.pl = storage.NewPipeline(cg, storage.PipelineOptions{})
	// The first ticks drain what building the bench left due.
	for range 3 {
		if err := r.pl.SystemTick(r.ctx); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// land reports every projector's signal state, through the counting gateway.
func (r *sysTickRig) land(t *testing.T, value string) {
	t.Helper()
	var evs []storage.PropertySampleWrite
	ts := time.Now().UTC()
	for _, c := range r.projectors {
		evs = append(evs, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: c, Key: "signal-state", Value: value, TS: ts})
	}
	if err := r.cg.InsertPropertySamples(r.ctx, storage.PushWriter(), evs); err != nil {
		t.Fatal(err)
	}
}

func (r *sysTickRig) tick(t *testing.T) {
	t.Helper()
	if err := r.pl.SystemTick(r.ctx); err != nil {
		t.Fatal(err)
	}
}

func (r *sysTickRig) openAlarms(t *testing.T) int {
	t.Helper()
	c, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(r.ctx) }()
	var n int
	if err := c.QueryRow(r.ctx, `select count(*) from alarm where system_event_rule_id is not null and cleared_at is null`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A batch of due systems costs a fixed handful of statements, not a handful a
// system: the slots, values, bindings, held firings and streaks of the whole
// batch are read once each, and its streaks are written once.
func TestSystemEventStatementsPerEvaluationAreAHandfulOnABatch(t *testing.T) {
	t.Parallel()
	const systems = 20
	r := newSysTickRig(t, systems, time.Hour)
	r.land(t, "absent")
	before, _ := r.acct.counts()
	r.counter.Reset()
	r.tick(t)
	stmts := r.counter.Summary()
	after, _ := r.acct.counts()
	// Each system's rule is evaluated once per projector in its slot.
	if fills := after - before; fills != systems*2 {
		t.Fatalf("the tick evaluated %d fills, want %d", fills, systems*2)
	}
	per := float64(len(stmts)) / float64(systems)
	t.Logf("%d statements for %d systems (%.2f each)", len(stmts), systems, per)
	if per >= 5 {
		for i, s := range stmts {
			t.Logf("  %02d %s", i, s)
		}
		t.Fatalf("%d statements for %d systems: %.2f each, want under 5", len(stmts), systems, per)
	}
	if got := r.openAlarms(t); got != 0 {
		t.Fatalf("%d alarms open inside the hold, want none", got)
	}
}

// A hold that runs out between samples fires on the first tick after it, with
// no further sample: the outcome lands within the hold plus one tick, and the
// ticks before it evaluate nothing.
func TestASystemHoldFiresOnTheTickAfterItRunsOutWithNoSample(t *testing.T) {
	t.Parallel()
	const hold = 2 * time.Second
	r := newSysTickRig(t, 3, hold)
	r.land(t, "absent")
	r.tick(t)
	if got := r.openAlarms(t); got != 0 {
		t.Fatalf("%d alarms open before the hold ran out, want none", got)
	}
	before, _ := r.acct.counts()
	r.tick(t)
	if after, _ := r.acct.counts(); after != before {
		t.Fatalf("a tick inside the hold evaluated %d systems, want none: a pending streak is read by its due time, not swept", after-before)
	}
	time.Sleep(hold + 200*time.Millisecond)
	r.tick(t)
	if got := r.openAlarms(t); got != 6 {
		t.Fatalf("%d alarms open one tick after the hold ran out with no further sample, want 6 (a projector each of 3 systems)", got)
	}
}

// A system whose members read as they did when it was last evaluated is
// passed over while its streak is pending and has not run out, and evaluated
// again the tick it comes due.
func TestAPendingStreakIsSkippedUntilItsDueTime(t *testing.T) {
	t.Parallel()
	const hold = 2 * time.Second
	r := newSysTickRig(t, 4, hold)
	r.land(t, "absent")
	r.tick(t)
	_, skippedBefore := r.acct.counts()
	evaluatedBefore, _ := r.acct.counts()
	// The same reading again marks the systems due, but nothing they read moved.
	r.land(t, "absent")
	r.tick(t)
	evaluated, skipped := r.acct.counts()
	if skipped-skippedBefore != 4 || evaluated != evaluatedBefore {
		t.Fatalf("a repeated reading under a pending streak evaluated %d fills and skipped %d systems, want 0 and 4", evaluated-evaluatedBefore, skipped-skippedBefore)
	}
	time.Sleep(hold + 200*time.Millisecond)
	r.land(t, "absent")
	r.tick(t)
	if got := r.openAlarms(t); got != 8 {
		t.Fatalf("%d alarms open once the streak came due, want 8: the skip held a due streak back", got)
	}
}

