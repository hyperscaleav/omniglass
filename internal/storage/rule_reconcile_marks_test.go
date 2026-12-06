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
	if _, err := f.conn.Exec(ctx, `delete from event_rule_state s using event_rule r where r.id = s.rule_id and r.name = 'slow'`); err != nil {
		t.Fatal(err)
	}
	reconcile(t, f, st)
	var n int
	if err := f.conn.QueryRow(ctx, `select count(*) from event_rule_state s join event_rule r on r.id = s.rule_id where r.name = 'slow'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("a metric sample landing below a stored mark past the newest id was not read (%d streaks, marks %+v)", n, storage.ExportRuleMarks(st))
	}
	if m := storage.ExportRuleMarks(st)[1].Metric; m != maxSampleID(t, f, "metric") {
		t.Fatalf("the newer metric mark is %d, want the newest id %d", m, maxSampleID(t, f, "metric"))
	}
}

// TestReconcileResumeIsBoundedByTheLookback (#3268): marks stored far behind
// (a long outage) are floored at the lookback, so a pass never scans more of
// either lane than a fresh start would, and a timeout cannot rescan the same
// unbounded range every minute.
func TestReconcileResumeIsBoundedByTheLookback(t *testing.T) {
	t.Parallel()
	r := newStreakRig(t, "bounded", 10*time.Second)
	ctx := context.Background()
	reconcile(t, r.f, &storage.RuleReconcileState{Durable: true})
	for _, table := range []string{"property", "metric"} {
		if _, err := r.f.conn.Exec(ctx, `select setval(pg_get_serial_sequence('public.`+table+`', 'id'), $1)`,
			maxSampleID(t, r.f, table)+3*storage.RuleReconcileLookback); err != nil {
			t.Fatal(err)
		}
	}
	r.observe(t, "tcp", "down", time.Now().UTC())
	if err := insertMetrics(ctx, r.f.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: "bar-1",
		Key: "http-response-time", Instance: "http", Value: 1, TS: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.f.conn.Exec(ctx, `update rule_reconcile_mark set older_property_id = 0, older_metric_id = 0,
		newer_property_id = 0, newer_metric_id = 0`); err != nil {
		t.Fatal(err)
	}
	st := &storage.RuleReconcileState{Durable: true}
	reconcile(t, r.f, st)
	marks := storage.ExportRuleMarks(st)
	for lane, newest := range map[string]int64{"property": maxSampleID(t, r.f, "property"), "metric": maxSampleID(t, r.f, "metric")} {
		got := marks[0].Property
		if lane == "metric" {
			got = marks[0].Metric
		}
		if got < newest-storage.RuleReconcileLookback {
			t.Errorf("the %s lane resumed from %d, more than the lookback %d behind the newest id %d", lane, got, storage.RuleReconcileLookback, newest)
		}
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
