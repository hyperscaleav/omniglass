package storage_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The pipeline's fingerprint skip passes over an owner whose inputs read as
// they did, but a remembered fingerprint expires, so a steady output the skip
// would leave unwritten is rewritten once its newest row is older than the
// calc output refresh (calcOutputRefresh, 12 hours): the same input landing
// again writes no row inside the refresh window, and writes one past it, an
// hour or more on.
func TestPipelineRefreshesASteadyOutputUnderTheSkip(t *testing.T) {
	t.Parallel()
	r := newEvalRig(t)
	if _, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "temp-mean", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "t", Key: "room-temperature"}}, Reduce: rules.CalcReduce{Expr: "avg(t)"}, OutputKey: "avg-temp"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	pl := storage.NewPipeline(r.gw, storage.PipelineOptions{Now: func() time.Time { return now }})
	tick := func(want int) {
		t.Helper()
		if d, err := pl.CalcTick(r.ctx); err != nil || d.Served != want {
			t.Fatalf("calc tick served %d, %v; want %d", d.Served, err, want)
		}
	}
	r.metric("room-temperature", "", 20)
	tick(1)
	if got := len(r.calculated("avg-temp")); got != 1 {
		t.Fatalf("%d calculated rows after the first evaluation, want 1", got)
	}
	r.metric("room-temperature", "", 20)
	tick(0) // the landing marks nothing: the value did not change (#3358)
	if got := len(r.calculated("avg-temp")); got != 1 {
		t.Fatalf("%d calculated rows after the same input again, want 1 (a steady output is not rewritten inside the refresh)", got)
	}
	// The output is thirteen hours old, past its refresh, and the pipeline's
	// clock two hours on, past its fingerprints' hour.
	if _, err := r.conn.Exec(r.ctx, `update metric set ts = ts - interval '13 hours' where source_rule is not null`); err != nil {
		t.Fatal(err)
	}
	// A steady owner is marked again once its rule has not computed on it for
	// a couple of hours, which is how the refresh reaches it.
	if _, err := r.conn.Exec(r.ctx, `update component_calc_rule_state set computed_at = computed_at - interval '3 hours'`); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Hour)
	r.metric("room-temperature", "", 20)
	tick(1)
	if got := len(r.calculated("avg-temp")); got != 2 {
		t.Fatalf("%d calculated rows after the output aged past its refresh, want 2: the skip held the owner past the refresh", got)
	}
}

// A calc tick serves every due mark it can within its time budget, not a fixed
// count (#3419): 700 due marks, more than a pass once served, are all served by
// one tick, oldest first, and each owner's output is written.
func TestACalcTickServesMoreMarksThanTheOldCapWithinItsBudget(t *testing.T) {
	t.Parallel()
	r := newEvalRig(t)
	const owners = 700
	if _, err := r.conn.Exec(r.ctx, `insert into component (name, product_id)
		select 'many-' || g, (select id from product where name = 'generic-device') from generate_series(2, $1::int) g`, owners); err != nil {
		t.Fatal(err)
	}
	if _, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "temp-mean", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "t", Key: "room-temperature"}}, Reduce: rules.CalcReduce{Expr: "avg(t)"}, OutputKey: "avg-temp"}); err != nil {
		t.Fatal(err)
	}
	ids := []string{r.comp}
	rows, err := r.conn.Query(r.ctx, `select id::text from component where name like 'many-%'`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	now := time.Now()
	var ws []storage.MetricSampleWrite
	for i, id := range ids {
		ws = append(ws, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: id, Key: "room-temperature", Value: float64(i), Source: "test", TS: now})
	}
	if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), ws); err != nil {
		t.Fatal(err)
	}
	if got := r.pending(); got != owners {
		t.Fatalf("%d marks pending after the landing, want %d", got, owners)
	}
	// A budget no shared test host runs past, so the count, not the time, is
	// what the tick is held to.
	pl := storage.NewPipeline(r.gw, storage.PipelineOptions{CalcBudget: time.Minute})
	d, err := pl.CalcTick(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if d.Served != owners || d.Depth != 0 {
		t.Fatalf("one tick served %d and left %d pending, want all %d served", d.Served, d.Depth, owners)
	}
	if got := count(t, r.conn, `select count(*) from component_calc_rule_state where error = ''`); got != owners {
		t.Fatalf("%d owners computed, want %d", got, owners)
	}
}

// A calc pass stops within one claim of its budget (#3419): with each claim
// taking 10 ms and a 50 ms budget, the first tick computes a handful of the
// 300 due marks, not a whole 200-mark batch, and leaves the rest pending; the
// ticks after serve them all, none lost.
func TestACalcPassStopsWithinOneClaimOfItsBudget(t *testing.T) {
	t.Parallel()
	r := newEvalRig(t)
	const owners = 300
	if _, err := r.conn.Exec(r.ctx, `insert into component (name, product_id)
		select 'many-' || g, (select id from product where name = 'generic-device') from generate_series(2, $1::int) g`, owners); err != nil {
		t.Fatal(err)
	}
	if _, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "temp-mean", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "t", Key: "room-temperature"}}, Reduce: rules.CalcReduce{Expr: "avg(t)"}, OutputKey: "avg-temp"}); err != nil {
		t.Fatal(err)
	}
	var ws []storage.MetricSampleWrite
	rows, err := r.conn.Query(r.ctx, `select id::text from component where name like 'many-%' or id = $1`, r.comp)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ws = append(ws, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: id, Key: "room-temperature", Value: 20, Source: "test", TS: time.Now()})
	}
	rows.Close()
	if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), ws); err != nil {
		t.Fatal(err)
	}
	const claim, budget = 10 * time.Millisecond, 50 * time.Millisecond
	r.gw.SetCalcServeHook(func(stage string) error {
		if stage == "claim" {
			time.Sleep(claim)
		}
		return nil
	})
	pl := storage.NewPipeline(r.gw, storage.PipelineOptions{CalcBudget: budget})
	d, err := pl.CalcTick(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The budget holds five claims; one more starts as it runs out.
	if d.Served < 1 || d.Served > int(budget/claim)+1 || d.Depth != owners-d.Served {
		t.Fatalf("the first tick served %d and left %d, want at most %d served and the rest pending", d.Served, d.Depth, int(budget/claim)+1)
	}
	r.gw.SetCalcServeHook(nil)
	pl = storage.NewPipeline(r.gw, storage.PipelineOptions{CalcBudget: time.Minute})
	if d, err := pl.CalcTick(r.ctx); err != nil || d.Depth != 0 {
		t.Fatalf("a later tick left %d pending, %v", d.Depth, err)
	}
	if got := count(t, r.conn, `select count(*) from component_calc_rule_state where error = ''`); got != owners {
		t.Fatalf("%d owners computed, want %d", got, owners)
	}
}
