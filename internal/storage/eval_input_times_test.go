package storage_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycount"
)

// An evaluated state row carries the time of its newest input sample and when
// an input last moved, written with the row; a skipped evaluation writes no
// row at all (#3363).
func TestEvaluatedCalcStateCarriesItsInputTimesAndASkipWritesNoRow(t *testing.T) {
	t.Parallel()
	r := newEvalRig(t)
	if _, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "temp-mean", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "t", Key: "room-temperature"}}, Reduce: rules.CalcReduce{Expr: "avg(t)"}, OutputKey: "avg-temp"}); err != nil {
		t.Fatal(err)
	}
	counter := querycount.New()
	cg, err := storage.NewPG(r.ctx, r.dsn, storage.WithQueryTracer(counter))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cg.Close)
	pl := storage.NewPipeline(cg, storage.PipelineOptions{})
	land := func(v float64, ago time.Duration) time.Time {
		t.Helper()
		ts := time.Now().Add(-ago).UTC().Truncate(time.Millisecond)
		if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.comp,
			Key: "room-temperature", Value: v, Source: "test", TS: ts}}); err != nil {
			t.Fatal(err)
		}
		return ts
	}
	tick := func() {
		t.Helper()
		if _, err := pl.CalcTick(r.ctx); err != nil {
			t.Fatal(err)
		}
	}
	times := func() (captured, changed, computed time.Time) {
		t.Helper()
		if err := r.conn.QueryRow(r.ctx, `select inputs_captured_at, inputs_changed_at, computed_at from component_calc_rule_state`).Scan(&captured, &changed, &computed); err != nil {
			t.Fatal(err)
		}
		return
	}
	first := land(20, 3*time.Minute)
	tick()
	captured, changed, computed := times()
	if !captured.Equal(first) || !changed.Equal(first) {
		t.Fatalf("captured %v, changed %v; both want the sample's time %v", captured, changed, first)
	}
	// The same value again, later: the skip passes the owner over and writes no row.
	land(20, 2*time.Minute)
	counter.Reset()
	tick()
	for _, s := range counter.Statements() {
		if strings.Contains(s, "insert into component_calc_rule_state") {
			t.Fatalf("a skipped evaluation wrote its state row: %s", s)
		}
	}
	if _, _, again := times(); !again.Equal(computed) {
		t.Fatalf("computed_at moved from %v to %v on a skipped evaluation", computed, again)
	}
	// A new value: evaluated, both times advance in the one statement.
	third := land(25, time.Minute)
	tick()
	if captured, changed, _ = times(); !captured.Equal(third) || !changed.Equal(third) {
		t.Fatalf("after a changed input captured %v, changed %v; both want %v", captured, changed, third)
	}
}

// A late sample on one input, older than another input's newest, still moves
// inputs_changed_at when it changes what the computation reads (#3363): an
// outpost replaying its spool lands one input's samples behind the other's
// live ones, and the newest sample time across the inputs never moves.
func TestALateOlderSampleOnOneInputMovesInputsChangedAt(t *testing.T) {
	t.Parallel()
	r := newEvalRig(t)
	if _, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "per-person", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "t", Key: "room-temperature"}, {Alias: "n", Key: "occupancy-count"}},
		Reduce: rules.CalcReduce{Expr: "avg(t) * max(n)"}, OutputKey: "temp-sum"}); err != nil {
		t.Fatal(err)
	}
	pl := storage.NewPipeline(r.gw, storage.PipelineOptions{})
	land := func(key string, v float64, ago time.Duration) time.Time {
		t.Helper()
		ts := time.Now().Add(-ago).UTC().Truncate(time.Millisecond)
		if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.comp,
			Key: key, Value: v, Source: "test", TS: ts}}); err != nil {
			t.Fatal(err)
		}
		return ts
	}
	tick := func() {
		t.Helper()
		if _, err := pl.CalcTick(r.ctx); err != nil {
			t.Fatal(err)
		}
	}
	times := func() (captured, changed time.Time, value string) {
		t.Helper()
		if err := r.conn.QueryRow(r.ctx, `select inputs_captured_at, inputs_changed_at, value::text from component_calc_rule_state`).Scan(&captured, &changed, &value); err != nil {
			t.Fatal(err)
		}
		return
	}
	land("occupancy-count", 2, 10*time.Minute)
	live := land("room-temperature", 20, time.Minute)
	tick()
	captured, changed, value := times()
	if !captured.Equal(live) || !changed.Equal(live) || value != "40" {
		t.Fatalf("captured %v, changed %v, value %s; want both at the live sample %v and 40", captured, changed, value, live)
	}
	// The occupancy arrives late, older than the live temperature, and changes the result.
	land("occupancy-count", 3, 5*time.Minute)
	tick()
	again, moved, value := times()
	if value != "60" {
		t.Fatalf("the late occupancy computed %s, want 60", value)
	}
	if !again.Equal(live) {
		t.Fatalf("captured %v, want still the live sample %v (the newest input sample)", again, live)
	}
	if moved.Equal(changed) {
		t.Fatalf("a late input changed the result, but inputs_changed_at stayed at %v", changed)
	}
}

// The last pass of each partition a holder holds is stamped by a pass that
// only skipped, and at most once an interval (#3363).
func TestPassStampAdvancesOnASkipOnlyPassAndCoalesces(t *testing.T) {
	t.Parallel()
	r := newEvalRig(t)
	pl := storage.NewPipeline(r.gw, storage.PipelineOptions{})
	tick := func() {
		t.Helper()
		if _, err := pl.CalcTick(r.ctx); err != nil {
			t.Fatal(err)
		}
	}
	passed := func() (n int, newest time.Time) {
		t.Helper()
		if err := r.conn.QueryRow(r.ctx, `select count(*), max(passed_at) from evaluation_partition_pass`).Scan(&n, &newest); err != nil {
			t.Fatal(err)
		}
		return
	}
	tick()
	n, stamped := passed()
	if n != storage.PartitionCount {
		t.Fatalf("%d partitions stamped, want all %d the sole holder holds", n, storage.PartitionCount)
	}
	tick()
	if _, again := passed(); !again.Equal(stamped) {
		t.Fatalf("a second pass inside the interval rewrote the stamp: %v then %v", stamped, again)
	}
	// Nothing was due on either pass: a pass that only skipped advances it once the interval is up.
	if _, err := r.conn.Exec(r.ctx, `update evaluation_partition_pass set passed_at = passed_at - interval '10 seconds'`); err != nil {
		t.Fatal(err)
	}
	tick()
	if _, later := passed(); !later.After(stamped.Add(-10*time.Second)) || later.Before(stamped) {
		t.Fatalf("the stamp did not advance on a skip-only pass: %v, was %v", later, stamped)
	}
	lags, err := r.gw.PartitionPassLags(r.ctx)
	if err != nil || len(lags) != storage.PartitionCount {
		t.Fatalf("lags %d, %v; want one a partition", len(lags), err)
	}
}

// With the evaluator stopped, the oldest unspent due mark only ages; serving it
// spends it (#3363).
func TestOldestDueMarkAgeGrowsWhileTheEvaluatorIsStopped(t *testing.T) {
	t.Parallel()
	r := newEvalRig(t)
	if _, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "temp-mean", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "t", Key: "room-temperature"}}, Reduce: rules.CalcReduce{Expr: "avg(t)"}, OutputKey: "avg-temp"}); err != nil {
		t.Fatal(err)
	}
	age := func() time.Duration {
		t.Helper()
		ages, err := r.gw.OldestDueMarkAges(r.ctx)
		if err != nil {
			t.Fatal(err)
		}
		return ages[storage.MarkKindCalcComponent]
	}
	if got := age(); got != 0 {
		t.Fatalf("age %v with no mark, want 0", got)
	}
	r.metric("room-temperature", "", 20)
	first := age()
	time.Sleep(1200 * time.Millisecond)
	if second := age(); second < first+time.Second {
		t.Fatalf("the oldest mark's age went %v to %v with nothing evaluating, want it to grow by the time waited", first, second)
	}
	pl := storage.NewPipeline(r.gw, storage.PipelineOptions{})
	if _, err := pl.CalcTick(r.ctx); err != nil {
		t.Fatal(err)
	}
	if got := age(); got != 0 {
		t.Fatalf("age %v after the mark was served, want 0", got)
	}
}

// A pending streak on a component event rule carries the time of the sample it
// was evaluated on (#3363), read back by the rule's state.
func TestComponentStreakCarriesItsInputTimes(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	if _, err := f.gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "slow-hot", SampleKey: "room-temperature",
		Fire: criteria("gt", 30), FireSustain: time.Hour, Severity: "info"}, all); err != nil {
		t.Fatal(err)
	}
	bindEverywhere(t, f.gw, "slow-hot")
	ts := time.Now().Add(-time.Minute).UTC().Truncate(time.Millisecond)
	if err := insertMetrics(ctx, f.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: "bar-1", Key: "room-temperature", Value: 35, TS: ts}}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	if err := f.gw.EventTick(ctx); err != nil {
		t.Fatal(err)
	}
	st, err := f.gw.EventRuleState(ctx, "slow-hot", all)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Pending) != 1 || st.Pending[0].InputsCapturedAt == nil || !st.Pending[0].InputsCapturedAt.Equal(ts) ||
		st.Pending[0].InputsChangedAt == nil || !st.Pending[0].InputsChangedAt.Equal(ts) {
		t.Fatalf("pending = %+v, want one streak captured and changed at %v", st.Pending, ts)
	}
}

// A pending streak on a system event rule carries the time of the newest
// member sample it was evaluated on (#3363).
func TestSystemStreakCarriesItsInputTimes(t *testing.T) {
	t.Parallel()
	r := newSysTickRig(t, 2, time.Hour)
	r.land(t, "absent")
	r.tick(t)
	var n, captured, changed int
	var newest time.Time
	c, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(r.ctx) }()
	if err := c.QueryRow(r.ctx, `select count(*), count(inputs_captured_at), count(inputs_changed_at), coalesce(max(inputs_captured_at), 'epoch')
		from system_event_rule_state`).Scan(&n, &captured, &changed, &newest); err != nil {
		t.Fatal(err)
	}
	if n == 0 || captured != n || changed != n {
		t.Fatalf("%d streaks, %d with captured, %d with changed times; want every one", n, captured, changed)
	}
	if time.Since(newest) > time.Minute {
		t.Fatalf("captured %v, want the landed samples' time", newest)
	}
}
