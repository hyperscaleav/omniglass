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
