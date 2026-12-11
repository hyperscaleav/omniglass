package storage_test

import (
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycount"
)

// windowRig is owners components, each with a windowed calc rule's input
// landed as several samples inside its five-minute window, at times fixed by
// the caller so two rigs land the same samples.
func windowRig(t *testing.T, owners int, at time.Time, tracer *querycount.Counter) (*evalRig, *storage.PG) {
	t.Helper()
	r := newEvalRig(t)
	if _, err := r.conn.Exec(r.ctx, `insert into component (name, product_id)
		select 'win-' || lpad(g::text, 3, '0'), (select id from product where name = 'generic-device') from generate_series(1, $1::int) g`, owners); err != nil {
		t.Fatal(err)
	}
	if _, err := r.create(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "temp-window", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "t", Key: "room-temperature", Window: 300}}, Reduce: rules.CalcReduce{Expr: "avg(t)"}, OutputKey: "avg-temp"}); err != nil {
		t.Fatal(err)
	}
	gw := r.gw
	if tracer != nil {
		var err error
		if gw, err = storage.NewPG(r.ctx, r.dsn, storage.WithQueryTracer(tracer)); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(gw.Close)
	}
	rows, err := r.conn.Query(r.ctx, `select id::text from component where name like 'win-%' order by name`)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	var ws []storage.MetricSampleWrite
	for i, id := range ids {
		// Owner i has i%4+1 samples in the window, and one older than it.
		ws = append(ws, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: id, Key: "room-temperature", Value: 99, Source: "test", TS: at.Add(-10 * time.Minute)})
		for j := range i%4 + 1 {
			ws = append(ws, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: id, Key: "room-temperature",
				Value: float64(10*i + j), Source: "test", TS: at.Add(-time.Duration(j*30+5) * time.Second)})
		}
	}
	if err := gw.InsertMetricSamples(r.ctx, storage.PushWriter(), ws); err != nil {
		t.Fatal(err)
	}
	return r, gw
}

// windowState is what the rule computed on each owner: its state's value,
// due time and error, and its output's newest value.
func windowState(t *testing.T, r *evalRig) string {
	t.Helper()
	rows, err := r.conn.Query(r.ctx, `select c.name || ' ' || coalesce(st.value::text, '') || ' ' || coalesce(st.window_due_at::text, '') || ' ' || st.error
			|| ' ' || coalesce((select m.value::text from `+storagetest.MetricRows+` m
				where m.component_id = c.id and m.metric_type_id = (select id from metric_type where name = 'avg-temp') order by m.ts desc limit 1), '')
		from component_calc_rule_state st join component c on c.id = st.component_id order by c.name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var l string
		if err := rows.Scan(&l); err != nil {
			t.Fatal(err)
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

// A batch of owners of a windowed calc rule computes exactly what computing
// each owner alone does (#3419): each owner's window average, the time its
// window next falls due, and its output.
func TestABatchOfWindowedOwnersComputesWhatEachAloneDoes(t *testing.T) {
	t.Parallel()
	at := time.Now().UTC().Truncate(time.Second)
	batch, _ := windowRig(t, 24, at, nil)
	pl := storage.NewPipeline(batch.gw, storage.PipelineOptions{CalcBudget: time.Minute})
	if d, err := pl.CalcTick(batch.ctx); err != nil || d.Depth != 0 {
		t.Fatalf("the batch tick left %d pending, %v", d.Depth, err)
	}
	alone, _ := windowRig(t, 24, at, nil)
	if _, err := alone.gw.DrainCalcPending(alone.ctx, 1000); err != nil {
		t.Fatal(err)
	}
	b, a := windowState(t, batch), windowState(t, alone)
	if b != a {
		t.Fatalf("the batch computed\n%s\n\neach owner alone computed\n%s", b, a)
	}
	if strings.Count(a, "\n") < 23 || !strings.Contains(a, " 2") {
		t.Fatalf("the fixture computed too little:\n%s", a)
	}
}

// A batch of windowed owners is read in a fixed handful of statements (#3419):
// the tick computing 60 owners' windows takes what the tick computing 10 does.
func TestABatchOfWindowedOwnersIsReadInAFixedHandfulOfStatements(t *testing.T) {
	t.Parallel()
	run := func(owners int) int {
		c := querycount.New()
		r, gw := windowRig(t, owners, time.Now().UTC(), c)
		pl := storage.NewPipeline(gw, storage.PipelineOptions{CalcBudget: time.Minute})
		c.Reset()
		d, err := pl.CalcTick(r.ctx)
		if err != nil || d.Served != owners {
			t.Fatalf("the tick served %d of %d, %v", d.Served, owners, err)
		}
		return len(c.Summary())
	}
	few, many := run(10), run(60)
	t.Logf("%d statements for 10 windowed owners, %d for 60", few, many)
	if many > few+5 {
		t.Fatalf("%d statements for 60 windowed owners against %d for 10: a handful an owner, want a fixed handful a batch", many, few)
	}
}
