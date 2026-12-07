package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestReconcileClampsStoredMetricMarkPastTheNewestSample (#3268): a stored
// mark beyond the newest id (a restored database, a reset sequence) is
// clamped on the metric lane too, so samples landing below it are read.
func TestReconcileClampsStoredMetricMarkPastTheNewestSample(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx, all := context.Background(), scope.Set{All: true}
	if _, err := f.gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "slow", SampleKey: "http-response-time",
		Fire: criteria("gt", 30), FireSustain: time.Minute, Severity: "warning"}, all); err != nil {
		t.Fatal(err)
	}
	bindEverywhere(t, f.gw, "slow")
	reconcile(t, f, &storage.RuleReconcileState{Durable: true})
	past := maxSampleID(t, f, "metric") + 1_000_000
	if _, err := f.conn.Exec(ctx, `update rule_reconcile_mark set older_metric_id = $1, newer_metric_id = $1`, past); err != nil {
		t.Fatal(err)
	}
	st := &storage.RuleReconcileState{Durable: true}
	reconcile(t, f, st)
	if err := insertMetrics(ctx, f.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: "bar-1",
		Key: "http-response-time", Instance: "http", Value: 35, TS: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.conn.Exec(ctx, `delete from component_event_rule_state s using component_event_rule r where r.id = s.rule_id and r.name = 'slow'`); err != nil {
		t.Fatal(err)
	}
	reconcile(t, f, st)
	var n int
	if err := f.conn.QueryRow(ctx, `select count(*) from component_event_rule_state s join component_event_rule r on r.id = s.rule_id where r.name = 'slow'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("a metric sample landing below a stored mark past the newest id was not read (%d streaks, marks %+v)", n, storage.ExportRuleMarks(st))
	}
	if m := storage.ExportRuleMarks(st)[1].Metric; m != maxSampleID(t, f, "metric") {
		t.Fatalf("the newer metric mark is %d, want the newest id %d", m, maxSampleID(t, f, "metric"))
	}
}

// TestReconcileCatchesUpFromFarBehindInBoundedSpans (#3268): marks stored
// more than three lookbacks behind (a long outage) are caught up a span at a
// time: each pass reads at most one lookback past the newer mark, the saved
// mark only advances, and after enough passes the drift is read.
func TestReconcileCatchesUpFromFarBehindInBoundedSpans(t *testing.T) {
	t.Parallel()
	r := newStreakRig(t, "chunked", 10*time.Second)
	ctx := context.Background()
	reconcile(t, r.f, &storage.RuleReconcileState{Durable: true})
	bump := func(to int64) {
		t.Helper()
		for _, table := range []string{"property", "metric"} {
			if _, err := r.f.conn.Exec(ctx, `select setval(pg_get_serial_sequence('public.`+table+`', 'id'), $1)`, to); err != nil {
				t.Fatal(err)
			}
		}
	}
	span := int64(storage.RuleReconcileLookback)
	bump(3 * span / 2)
	r.observe(t, "tcp", "down", time.Now().UTC()) // drift one and a half lookbacks in
	if _, err := r.f.conn.Exec(ctx, `delete from component_event_rule_state s using component_event_rule e where e.id = s.rule_id and e.name = 'chunked'`); err != nil {
		t.Fatal(err)
	}
	bump(7 * span / 2)
	r.observe(t, "icmp", "up", time.Now().UTC())
	if _, err := r.f.conn.Exec(ctx, `update rule_reconcile_mark set older_property_id = 0, older_metric_id = 0,
		newer_property_id = 0, newer_metric_id = 0`); err != nil {
		t.Fatal(err)
	}
	held := func() bool {
		t.Helper()
		var n int
		if err := r.f.conn.QueryRow(ctx, `select count(*) from component_event_rule_state s join component_event_rule e on e.id = s.rule_id
			where e.name = 'chunked' and s.instance = 'tcp'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}
	newest := maxSampleID(t, r.f, "property")
	st := &storage.RuleReconcileState{Durable: true}
	var prev int64
	for pass := 1; pass <= 6; pass++ {
		reconcile(t, r.f, st)
		got := storage.ExportRuleMarks(st)[1].Property
		if got < prev {
			t.Fatalf("pass %d moved the mark back, %d to %d", pass, prev, got)
		}
		if got-prev > span {
			t.Fatalf("pass %d read %d ids past the mark, more than one lookback (%d)", pass, got-prev, span)
		}
		if pass == 1 && held() {
			t.Fatal("the first pass already read past one lookback of a mark stored at the start")
		}
		prev = got
	}
	if prev != newest {
		t.Fatalf("after six passes the mark is %d, want the newest id %d", prev, newest)
	}
	if !held() {
		t.Fatal("the drift past the stored mark was never read")
	}
}

// TestSavedMarksNeverMoveBackward (#3268): a lagging former holder that saves
// after the survivor must not write older marks over the survivor's.
func TestSavedMarksNeverMoveBackward(t *testing.T) {
	t.Parallel()
	r := newStreakRig(t, "monotonic", 10*time.Second)
	ctx := context.Background()
	st := &storage.RuleReconcileState{Durable: true}
	reconcile(t, r.f, st)
	ahead := maxSampleID(t, r.f, "property") + 500
	aheadMetric := maxSampleID(t, r.f, "metric") + 500
	if _, err := r.f.conn.Exec(ctx, `update rule_reconcile_mark set older_property_id = $1, newer_property_id = $1,
		older_metric_id = $2, newer_metric_id = $2`, ahead, aheadMetric); err != nil {
		t.Fatal(err)
	}
	reconcile(t, r.f, st) // the lagging holder saves its own, older marks
	var op, np, om, nm int64
	if err := r.f.conn.QueryRow(ctx, `select older_property_id, newer_property_id, older_metric_id, newer_metric_id from rule_reconcile_mark`).
		Scan(&op, &np, &om, &nm); err != nil {
		t.Fatal(err)
	}
	if op != ahead || np != ahead || om != aheadMetric || nm != aheadMetric {
		t.Fatalf("a lagging save moved the stored marks back: property %d/%d (want %d), metric %d/%d (want %d)", op, np, ahead, om, nm, aheadMetric)
	}
}
