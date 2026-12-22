package storage_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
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

// delay makes a landing slow, as a busy machine does: the wake takes this long
// to hand over, so the landing commits later than the one second an old mark
// waits before the backstop reads it.
type dropWaker struct {
	n     atomic.Int64
	delay time.Duration
}

func (w *dropWaker) Wake(_ context.Context, wakes []storage.Wake) {
	time.Sleep(w.delay)
	w.n.Add(int64(len(wakes)))
}

// slowLanding is longer than the age at which the backstop takes a mark.
const slowLanding = 1200 * time.Millisecond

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
	gw.EventKicks() // the test drives the evaluation: a landing evaluates nothing itself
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

// holdWaker keeps the wakes it is handed, for the test to deliver late.
type holdWaker struct {
	mu    sync.Mutex
	wakes []storage.Wake
}

func (w *holdWaker) Wake(_ context.Context, wakes []storage.Wake) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.wakes = append(w.wakes, wakes...)
}

func (w *holdWaker) take() []storage.Wake {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := w.wakes
	w.wakes = nil
	return out
}

// A wake that reaches its tick after a later sample of the same value landed
// is still evaluated, on the newest sample (#3476). The later sample changed
// nothing, so its landing wrote no mark and sent no wake: the late wake is the
// only thing that evaluates the series. Dropping it as history and spending its
// mark left the fault with no alarm for as long as the value held.
func TestALateWakePassedByAnUnchangedSampleStillEvaluates(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	hotRule(t, f, "bar-1")
	waker := &holdWaker{}
	gw, err := storage.NewPG(ctx, f.dsn, storage.WithWaker(waker))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	gw.EventKicks() // the server drives: a landing evaluates nothing itself
	// Both samples land after the rule's binding was written, so the second
	// reads as unchanged (a sample older than a rule write is marked).
	at := time.Now()
	sample := func(ts time.Time) []storage.MetricSampleWrite {
		return []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: "bar-1", Key: "room-temperature", Value: 35, TS: ts}}
	}
	if err := insertMetrics(ctx, gw, sample(at)); err != nil {
		t.Fatal(err)
	}
	first := waker.take()
	if len(first) != 1 {
		t.Fatalf("the fault's landing sent %d wakes, want 1", len(first))
	}
	if err := insertMetrics(ctx, gw, sample(at.Add(500*time.Millisecond))); err != nil {
		t.Fatal(err)
	}
	if n := len(waker.take()); n != 0 {
		t.Fatalf("the unchanged sample's landing sent %d wakes, want none", n)
	}
	gw.ReceiveWakes(first)
	if err := gw.EventTick(ctx); err != nil {
		t.Fatal(err)
	}
	if n := openAlarms(t, f, "bar-1"); n != 1 {
		t.Fatalf("the late wake left %d alarms open, want the fault's one", n)
	}
	if n := dueMarks(t, f); n != 0 {
		t.Fatalf("the tick left %d due marks, want none", n)
	}
}

// The same holds for a series a failed batch evaluates on its own: a sample of
// the same value landing between that evaluation's read of the newest sample
// and its decision writes no mark and sends no wake, so the evaluation decides
// on what it read rather than passing the series over (#3476).
func TestASeriesEvaluatedAloneIsNotPassedOverByAnUnchangedSample(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	hotRule(t, f, "bar-1")
	waker := &holdWaker{}
	gw, err := storage.NewPG(ctx, f.dsn, storage.WithWaker(waker))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	gw.EventKicks()
	gw.ExportSetBatchHook(func(stage string) error {
		if stage == "series" {
			return errors.New("injected batch failure")
		}
		return nil
	})
	const instance = "zone-alone"
	at := time.Now()
	sample := func(ts time.Time) []storage.MetricSampleWrite {
		return []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: "bar-1", Key: "room-temperature", Instance: instance, Value: 35, TS: ts}}
	}
	if err := insertMetrics(ctx, gw, sample(at)); err != nil {
		t.Fatal(err)
	}
	var landed error
	storage.ExportBeforeEvaluation(instance, func() {
		landed = insertMetrics(ctx, gw, sample(at.Add(500*time.Millisecond)))
	})
	gw.ReceiveWakes(waker.take())
	if err := gw.EventTick(ctx); err != nil {
		t.Fatal(err)
	}
	if landed != nil {
		t.Fatal(landed)
	}
	if n := len(waker.take()); n != 0 {
		t.Fatalf("the unchanged sample's landing sent %d wakes, want none", n)
	}
	if n := openAlarms(t, f, "bar-1"); n != 1 {
		t.Fatalf("the series evaluated alone left %d alarms open, want the fault's one", n)
	}
	if n := dueMarks(t, f); n != 0 {
		t.Fatalf("the tick left %d due marks, want none", n)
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

// An evaluation spending a component's due marks on two lanes and a move
// re-keying them take the marks in one order, so neither waits on the other in
// a cycle: with a third transaction holding one mark, the spend and the re-key
// queue behind it and both finish once it lets go, and the database counts no
// deadlock (#3249).
func TestSpendingDueMarksNeverDeadlocksAReKey(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	c, err := f.gw.GetComponent(ctx, "bar-1", f.all)
	if err != nil {
		t.Fatal(err)
	}
	// The property mark is written first, so it is first on the heap too.
	for _, m := range [][2]string{{"property", "aa"}, {"metric", "zz"}} {
		if _, err := f.conn.Exec(ctx, `insert into component_event_due (component_id, lane, key, instance, source, ts, marked_at, eval_key)
			values ($1::uuid, $2, $3, '', '', now(), now(), 'stale')`, c.ID, m[0], m[1]); err != nil {
			t.Fatal(err)
		}
	}
	deadlocks := func() int64 {
		var n int64
		if err := f.conn.QueryRow(ctx, `select deadlocks from pg_stat_database where datname = current_database()`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := deadlocks()
	open := func() *pgx.Conn {
		conn, err := pgx.Connect(ctx, f.dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close(ctx) })
		return conn
	}
	hold, err := open().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = hold.Rollback(ctx) }()
	if _, err := hold.Exec(ctx, `select 1 from component_event_due where component_id = $1::uuid and key = 'aa' for update`, c.ID); err != nil {
		t.Fatal(err)
	}
	waitFor := lockWaiters(t, ctx, f.dsn)
	run := func(conn *pgx.Conn, fn func(pgx.Tx) error) <-chan error {
		out := make(chan error, 1)
		go func() {
			tx, err := conn.Begin(ctx)
			if err != nil {
				out <- err
				return
			}
			defer func() { _ = tx.Rollback(ctx) }()
			if err := fn(tx); err != nil {
				out <- err
				return
			}
			out <- tx.Commit(ctx)
		}()
		return out
	}
	far := time.Now().Add(time.Hour)
	spent := run(open(), func(tx pgx.Tx) error {
		return storage.ExportSpendDue(ctx, tx, []storage.ExportDueMark{
			{Lane: "property", Component: c.ID, Key: "aa", TS: far},
			{Lane: "metric", Component: c.ID, Key: "zz", TS: far},
		})
	})
	waitFor(1, "the spend")
	rekeyed := run(open(), func(tx pgx.Tx) error { return storage.ExportRekeyDueMarks(ctx, tx, []string{c.ID}) })
	waitFor(2, "the re-key")
	if err := hold.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	for what, ch := range map[string]<-chan error{"the spend": spent, "the re-key": rekeyed} {
		select {
		case err := <-ch:
			if err != nil {
				t.Errorf("%s failed: %v", what, err)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("%s never finished", what)
		}
	}
	if n := deadlocks() - before; n != 0 {
		t.Fatalf("the database counted %d deadlocks", n)
	}
}

// A series that keeps landing while every wake is lost still reaches the
// backstop: a landing that finds the series already marked moves the mark's
// sample time and leaves its marked_at, so the mark ages past a tick and the
// backstop evaluates it (#3249).
func TestASeriesLandingFasterThanATickStillReachesTheBackstop(t *testing.T) {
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
	gw.EventKicks()
	for i := range 12 {
		s := hot("bar-1")
		s[0].Value = float64(35 + i) // a new value each time, so each landing marks
		if err := insertMetrics(ctx, gw, s); err != nil {
			t.Fatal(err)
		}
		if err := gw.EventTick(ctx); err != nil {
			t.Fatal(err)
		}
		if openAlarms(t, f, "bar-1") == 1 {
			return
		}
		time.Sleep(300 * time.Millisecond)
	}
	t.Fatalf("a series landing every 300ms with every wake lost was never evaluated: %d marks left", dueMarks(t, f))
}

// Marks whose evaluation keeps failing do not hold the head of the backstop's
// read: more failing marks than one read takes, and a healthy mark whose wake
// was lost behind them, and the healthy one is still evaluated (#3249).
func TestFailingDueMarksDoNotStarveAHealthyOne(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	hotRule(t, f, "bar-1")
	gw, err := storage.NewPG(ctx, f.dsn, storage.WithWaker(&dropWaker{}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	gw.EventKicks()
	const failing = storage.ExportBackstopBatch + 1
	var samples []storage.MetricSampleWrite
	for i := range failing {
		inst := fmt.Sprintf("starve-%d", i)
		defer storage.ExportFailEvaluation(inst)()
		s := hot("bar-1")[0]
		s.Instance = inst
		samples = append(samples, s)
	}
	if err := insertMetrics(ctx, gw, samples); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // the healthy mark is the newest
	healthy := hot("bar-1")
	healthy[0].Instance = "starve-ok"
	if err := insertMetrics(ctx, gw, healthy); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	for range 2 {
		if err := gw.EventTick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := openAlarms(t, f, "bar-1"); n != 1 {
		t.Fatalf("two backstop passes left %d alarms on the healthy series, want 1", n)
	}
}

// A move locks a component's due marks and then its health; the pipeline's
// batch takes them in the same order, locking the marks it spends before any
// transition reaches the component's health. So a batch raising an alarm on
// a component and a slot assign moving it never wait on each other in a
// cycle: with a third transaction holding the component's health lock, the
// batch queues on it first and the move second, and once it lets go both
// finish and the database counts no deadlock (#3375 review, catalog-1).
func TestAMoveAndABatchTakeTheMarksBeforeTheHealthLock(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	hotRule(t, f, "bar-1")
	std, room := "health-huddle", "hq-r1"
	if _, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "hq-huddle-2", StandardID: &std, LocationName: &room}, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	c, err := f.gw.GetComponent(ctx, "bar-1", f.all)
	if err != nil {
		t.Fatal(err)
	}
	gw, err := storage.NewPG(ctx, f.dsn, storage.WithWaker(&dropWaker{delay: slowLanding}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	gw.EventKicks() // the test drives the evaluation: a landing evaluates nothing itself
	if err := insertMetrics(ctx, gw, hot("bar-1")); err != nil {
		t.Fatal(err)
	}
	if n := dueMarks(t, f); n != 1 {
		t.Fatalf("%d due marks after the landing, want 1", n)
	}
	time.Sleep(1100 * time.Millisecond) // the backstop reads marks older than a tick
	deadlocks := func() int64 {
		var n int64
		if err := f.conn.QueryRow(ctx, `select deadlocks from pg_stat_database where datname = current_database()`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := deadlocks()
	holdConn, err := pgx.Connect(ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = holdConn.Close(ctx) })
	hold, err := holdConn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = hold.Rollback(ctx) }()
	if _, err := hold.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, storage.ExportHealthLockKey("component", c.ID)); err != nil {
		t.Fatal(err)
	}
	waitFor := lockWaiters(t, ctx, f.dsn)
	ticked := make(chan error, 1)
	go func() { ticked <- gw.EventTick(ctx) }()
	waitFor(1, "the batch")
	moved := make(chan error, 1)
	go func() {
		moved <- f.gw.AssignSlot(ctx, "", "hq-huddle-2", "table-mic", "bar-1", f.all, f.all, f.all, f.all)
	}()
	waitFor(2, "the move")
	if err := hold.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	for what, ch := range map[string]<-chan error{"the batch": ticked, "the move": moved} {
		select {
		case err := <-ch:
			if err != nil {
				t.Errorf("%s failed: %v", what, err)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("%s never finished", what)
		}
	}
	if n := deadlocks() - before; n != 0 {
		t.Fatalf("the database counted %d deadlocks", n)
	}
	if n := openAlarms(t, f, "bar-1"); n != 1 || dueMarks(t, f) != 0 {
		t.Fatalf("the tick left %d alarms and %d marks, want 1 and none", n, dueMarks(t, f))
	}
}

// The backstop evaluates the newest sample a landing could have marked, never
// an operator's declared value (#3249): a declared row newer than the observed
// sample its mark names is not the reading, as it never was at ingest.
func TestTheBackstopEvaluatesTheObservedValueNotADeclaredOne(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	if _, err := f.gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "fw-down",
		SampleKey: "firmware-version", Fire: criteria("eq", "down"), Severity: "warning", Message: "firmware down"}, scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, f.gw, "fw-down", "bar-1")
	waker := &dropWaker{delay: slowLanding}
	gw, err := storage.NewPG(ctx, f.dsn, storage.WithWaker(waker))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	gw.EventKicks() // the test drives the evaluation: a landing evaluates nothing itself
	if err := insertProperties(ctx, gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: "bar-1", Key: "firmware-version",
		Value: "down", TS: time.Now().Add(-time.Minute)}}); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	if _, err := f.gw.SetProperty(ctx, "", "component", "bar-1", "firmware-version", "", []byte(`"up"`), all, all); err != nil {
		t.Fatalf("declare: %v", err)
	}
	if n := dueMarks(t, f); n != 1 {
		t.Fatalf("%d due marks after the landing, want 1", n)
	}
	time.Sleep(1100 * time.Millisecond)
	if err := gw.EventTick(ctx); err != nil {
		t.Fatal(err)
	}
	if n := openAlarms(t, f, "bar-1"); n != 1 {
		t.Fatalf("the backstop left %d alarms on an observed down, want the rule's one", n)
	}
}
