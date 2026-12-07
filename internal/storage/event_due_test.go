package storage_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycount"
)

// Component event rules evaluated off the ingest transaction (#3309, #3355): a
// landing writes the due marks of the series a rule reads and evaluates nothing;
// the pipeline evaluates them on its tick, from the wake the landing sent or, when
// the wake never came, from the mark.

type dropWaker struct{ n atomic.Int64 }

func (w *dropWaker) Wake(_ context.Context, wakes []storage.Wake) { w.n.Add(int64(len(wakes))) }

// switchHolder holds every key while held is set, none otherwise: a replica
// that lost its lease.
type switchHolder struct{ held atomic.Bool }

func (o *switchHolder) Holds(storage.EvalKey) (uint64, bool) { return 1, o.held.Load() }
func (o *switchHolder) Held() ([]storage.EvalKey, bool)      { return nil, o.held.Load() }

// hotRule is a too-hot rule bound to the components, firing above 30.
func hotRule(t *testing.T, f *healthFixture, components ...string) *storage.EventRule {
	t.Helper()
	r, err := f.gw.CreateEventRule(context.Background(), "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "due-hot",
		SampleKey: "room-temperature", Fire: criteria("gt", 30), Severity: "warning", Message: "Running hot"}, scope.Set{All: true})
	if err != nil {
		t.Fatal(err)
	}
	bindComponents(t, f.gw, "due-hot", components...)
	return r
}

func hot(component string) []storage.MetricSampleWrite {
	return []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: component, Key: "room-temperature", Value: 35, TS: time.Now()}}
}

func openAlarms(t *testing.T, f *healthFixture, component string) int {
	t.Helper()
	alarms, err := f.gw.ListAlarms(context.Background(), component, storage.AlarmFilter{})
	if err != nil {
		t.Fatal(err)
	}
	return len(alarms)
}

func dueMarks(t *testing.T, f *healthFixture) int {
	t.Helper()
	var n int
	if err := f.conn.QueryRow(context.Background(), `select count(*) from component_event_due`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A wake that never arrives costs latency, not the evaluation: the landing's
// due mark is what the holder's backstop evaluates, once it is older than a tick.
func TestALostWakeIsRecoveredFromItsDueMark(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	hotRule(t, f, "bar-1")
	waker := &dropWaker{}
	gw, err := storage.NewPG(ctx, f.dsn, storage.WithWaker(waker))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if err := insertMetrics(ctx, gw, hot("bar-1")); err != nil {
		t.Fatal(err)
	}
	if waker.n.Load() != 1 {
		t.Fatalf("the landing handed its waker %d wakes, want 1", waker.n.Load())
	}
	if n := dueMarks(t, f); n != 1 {
		t.Fatalf("%d due marks after the landing, want 1", n)
	}
	if err := gw.EventTick(ctx); err != nil {
		t.Fatal(err)
	}
	if n := openAlarms(t, f, "bar-1"); n != 0 || dueMarks(t, f) != 1 {
		t.Fatalf("a tick on a mark younger than a tick evaluated it: %d alarms, %d marks", n, dueMarks(t, f))
	}
	time.Sleep(1100 * time.Millisecond)
	if err := gw.EventTick(ctx); err != nil {
		t.Fatal(err)
	}
	if n := openAlarms(t, f, "bar-1"); n != 1 {
		t.Fatalf("the backstop left %d alarms, want the rule's one", n)
	}
	if n := dueMarks(t, f); n != 0 {
		t.Fatalf("the backstop left %d due marks, want it spent", n)
	}
}

// A landing takes no rule row, evaluates nothing and raises nothing: a rule write
// holding its row does not hold the landing up, and the alarm opens on the tick.
func TestIngestHoldsNoRuleRowLockAndOpensNoAlarm(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	hotRule(t, f, "bar-1")
	counter := querycount.New()
	gw, err := storage.NewPG(ctx, f.dsn, storage.WithQueryTracer(counter))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	gw.EventKicks() // the server drives: a landing evaluates nothing itself

	tx, err := f.conn.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `select 1 from component_event_rule where name = 'due-hot' for update`); err != nil {
		t.Fatal(err)
	}
	lctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	counter.Reset()
	if err := insertMetrics(lctx, gw, hot("bar-1")); err != nil {
		t.Fatalf("a landing waited on a rule row a rule write holds: %v", err)
	}
	for _, s := range counter.Summary() {
		low := strings.ToLower(s)
		if strings.Contains(low, "for share") || strings.Contains(low, "insert into alarm") || strings.Contains(low, "from component_event_rule_state") ||
			strings.Contains(low, "select pg_advisory_xact_lock(hashtextextended($1, 0))") {
			t.Errorf("a landing ran a rule's statement: %s", s)
		}
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if n := openAlarms(t, f, "bar-1"); n != 0 {
		t.Fatalf("a landing opened %d alarms", n)
	}
	if n := dueMarks(t, f); n != 1 {
		t.Fatalf("%d due marks after the landing, want 1", n)
	}
	if err := gw.EventTick(ctx); err != nil {
		t.Fatal(err)
	}
	if n := openAlarms(t, f, "bar-1"); n != 1 || dueMarks(t, f) != 0 {
		t.Fatalf("the tick left %d alarms and %d marks, want 1 and none", n, dueMarks(t, f))
	}
}

// A replica that no longer holds a component's key evaluates nothing for it and
// spends none of its marks, whether the wake reached it or the backstop would:
// the replica holding the key evaluates the marks that are left.
func TestAReplicaThatLostTheKeySpendsNoMarks(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	hotRule(t, f, "bar-1")
	lost := &switchHolder{}
	lost.held.Store(true)
	a, err := storage.NewPG(ctx, f.dsn, storage.WithEvaluationHolder(lost))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	a.EventKicks()
	if err := insertMetrics(ctx, a, hot("bar-1")); err != nil {
		t.Fatal(err)
	}
	lost.held.Store(false) // the lease moves between the wake and the pass
	time.Sleep(1100 * time.Millisecond)
	if err := a.EventTick(ctx); err != nil {
		t.Fatal(err)
	}
	if n := openAlarms(t, f, "bar-1"); n != 0 {
		t.Fatalf("a replica without the key opened %d alarms", n)
	}
	if n := dueMarks(t, f); n != 1 {
		t.Fatalf("a replica without the key left %d marks, want the one it did not spend", n)
	}
	b, err := storage.NewPG(ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	if err := b.EventTick(ctx); err != nil {
		t.Fatal(err)
	}
	if n := openAlarms(t, f, "bar-1"); n != 1 || dueMarks(t, f) != 0 {
		t.Fatalf("the replica holding the key left %d alarms and %d marks, want 1 and none", n, dueMarks(t, f))
	}
}
