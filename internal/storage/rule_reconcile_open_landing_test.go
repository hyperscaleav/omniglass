package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// openMetricLanding begins a transaction on a connection of its own and lands
// a metric sample in it on the series of bar-1's instance given: a copy of
// that series' newest row with the value given, as a landing does. It writes
// no due mark, as a landing whose mark was lost: only the reconcile can find
// it. It returns the open transaction and the row's id; the row is seen by no
// one until the transaction commits.
func openMetricLanding(t *testing.T, f *healthFixture, instance string, value float64) (pgx.Tx, int64) {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	var id int64
	if err := tx.QueryRow(ctx, `insert into metric (series_id, ts, value)
		select m.series_id, clock_timestamp(), $2 from metric m
		join metric_series s on s.id = m.series_id
		join component c on c.id = s.owner_id and c.name = 'bar-1'
		where s.instance = $1
		order by m.id desc limit 1
		returning id`, instance, value).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return tx, id
}

// A metric sample whose transaction stays open while two reconcile passes
// read past higher ids is still evaluated once it commits (#3652). A sample's id
// is taken when its insert runs, but the sample is seen only at its commit,
// so a reconcile that reads only from the older of its last two marks skips
// a sample open longer than one pass for good, and its rule is never
// evaluated.
func TestTheReconcileEvaluatesAMetricSampleThatCommitsAfterTwoPasses(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	if _, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "other-c"}, f.all, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "slow-late", SampleKey: "http-response-time",
		Fire: criteria("gt", 30), Clear: ptrCriteria(criteria("lt", 20)), Severity: "warning"}, f.all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, f.gw, "slow-late", "bar-1")
	land := func(component string, value float64) {
		t.Helper()
		if err := insertMetrics(ctx, f.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: component,
			Key: "http-response-time", Instance: "http", Value: value, TS: time.Now()}}); err != nil {
			t.Fatal(err)
		}
	}
	land("bar-1", 10)
	if n := openRuleAlarms(t, f, "slow-late"); n != 0 {
		t.Fatalf("setup: %d alarms with the response fast, want 0", n)
	}
	st := &storage.RuleReconcileState{}
	reconcile(t, f, st)

	landing, lowID := openMetricLanding(t, f, "http", 35)
	// Higher ids commit while the landing is open, and two passes read past
	// them.
	for range 2 {
		land("other-c", 10)
		if hi := maxSampleID(t, f, "metric"); hi <= lowID {
			t.Fatalf("the committed sample's id %d is not above the open one's %d", hi, lowID)
		}
		reconcile(t, f, st)
	}
	if err := landing.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		reconcile(t, f, st)
	}
	if n := openRuleAlarms(t, f, "slow-late"); n != 1 {
		t.Fatalf("the sample that committed after two passes was never evaluated: %d alarms, want 1", n)
	}
}
