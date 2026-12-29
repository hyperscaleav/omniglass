package storage_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A batch of systems takes its health locks in the one order (components,
// then systems, then locations, each by id), however many of its systems
// raise (#3489). Where a fire could be correlated (a rule another rule
// explains), the batch writes each fire on its own, and each raise used to
// recompute its own system's chain at once: system room-101, then the
// location hq, then system room-102. A raise on a member of system room-102
// (the event rule sweep's) takes that member's lock, room-102's, then hq's,
// the other way round, and Postgres aborted one of the two with a deadlock
// (40P01), as CI logged on the capacity bench.
//
// The test stands in for that raise. It holds the member's and system
// room-102's health locks, lets the tick's batch run into room-102's, waits
// past the deadlock detector's one check for the batch's wait, and then takes
// hq's as the raise would next. The batch must not be holding it.
func TestASystemBatchTakesNoSystemsHealthLockAfterALocations(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	ctx := f.ctx
	f.rule(t, "no-picture", noPictureFire, noPictureClear)
	// A rule that explains no-picture sends the batch's no-picture fires
	// through the one-at-a-time path. It never fires here: the route is right.
	if _, err := createBoundRule(ctx, f.gw, "classroom-std", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "routing", Label: sp("Routing mismatch"),
		FireCriteria: sp(routingFire), ClearCriteria: sp(routingClear), Severity: sp("high"), Explains: []string{"no-picture"}}); err != nil {
		t.Fatal(err)
	}
	// A second system in hq, made after the first, so its system's id is the
	// larger one and the batch reaches it second.
	std := "classroom-std"
	sys2, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "room-102", StandardID: &std, LocationName: strptr("hq")}, f.all, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	if sys2.ID <= f.sysID {
		t.Fatalf("room-102's id %s does not sort after room-101's %s", sys2.ID, f.sysID)
	}
	projector := storagetest.MintProduct(t, ctx, f.gw, "projector").Name
	proj2, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "proj-2", ProductName: &projector}, f.all, f.all, f.all, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	processor := storagetest.MintProduct(t, ctx, f.gw, "control-processor").Name
	if _, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "core-2", ProductName: &processor}, f.all, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	for slot, comp := range map[string]string{"projection": "proj-2", "control-system": "core-2"} {
		if err := f.gw.AssignSlot(ctx, "", "room-102", slot, comp, f.all, f.all, f.all, f.all); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.gw.SetAssignmentRoute(ctx, "", "room-102", "projection", "proj-2", "out1", f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	// No picture in both systems, so the next tick's batch fires no-picture on
	// both systems.
	for _, members := range [][2]string{{f.projectorN, "core-1"}, {"proj-2", "core-2"}} {
		f.report(t, members[0], "power-state", "on", "video-input", "hdmi1", "signal-state", "absent")
		f.report(t, members[1], "selected-source#out1", "hdmi1")
	}

	// A raise on proj-2 recomputes its chain: proj-2's lock, then room-102's.
	h := newLockHolder(t, f.dsn)
	var hq string
	if err := h.tx.QueryRow(ctx, `select id::text from location where name = 'hq'`).Scan(&hq); err != nil {
		t.Fatal(err)
	}
	h.lock(ctx, t, "health/component/"+proj2.ID, "health/system/"+sys2.ID)
	tick := make(chan error, 1)
	go func() {
		_, err := f.gw.CalcTick(ctx)
		tick <- err
	}()
	// The batch reaches room-102's health lock and waits on it.
	h.awaitWaiter(t, "health/system/"+sys2.ID, tick)
	wait, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := h.try(wait, "health/location/"+hq); err != nil {
		t.Fatalf("a raise on proj-2 holding room-102's health lock could not take hq's (%v): the batch took hq's before room-102's", err)
	}
	h.commit(ctx, t)
	if err := <-tick; err != nil {
		t.Fatal(err)
	}
	// Both systems' alarms are raised: the batch, not a fallback, did its work.
	for _, sys := range []string{f.sysID, sys2.ID} {
		got, err := f.gw.ListSystemAlarms(ctx, sys, storage.AlarmRange{Window: time.Hour}, 50, f.all, f.all)
		if err != nil {
			t.Fatal(err)
		}
		open := 0
		for _, a := range got {
			if a.OwnerKind == "system" && a.ClearedAt == nil {
				open++
			}
		}
		if open != 1 {
			t.Fatalf("system %s has %d open alarms, want its no-picture alarm", sys, open)
		}
	}
}

// An unassign that clears its member's system alarm takes its health locks
// once, in the one order (#3489). The clear recomputed the system's chain at
// once (the system, then hq), and the unassign then took the member's own
// lock, after both. A raise on the member (the sweep's) takes the member's
// lock and then the system's: the two deadlocked. The test holds the member's
// lock, lets the unassign run into it, waits past the detector's check for
// the unassign's wait, and then takes the system's lock as the raise would.
func TestAnUnassignTakesNoComponentsHealthLockAfterItsSystems(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	ctx := f.ctx
	f.rule(t, "no-picture", noPictureFire, noPictureClear)
	f.report(t, f.projectorN, "power-state", "on", "video-input", "hdmi1", "signal-state", "absent")
	f.sweep(t)
	if n := len(f.open(t)); n != 1 {
		t.Fatalf("open = %d, want the no-picture alarm on the projector", n)
	}
	h := newLockHolder(t, f.dsn)
	h.lock(ctx, t, "health/component/"+f.projector)
	done := make(chan error, 1)
	go func() {
		done <- f.gw.UnassignSlot(ctx, "", "room-101", "projection", f.projectorN, f.all, f.all, f.all, f.all)
	}()
	h.awaitWaiter(t, "health/component/"+f.projector, done)
	wait, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := h.try(wait, "health/system/"+f.sysID); err != nil {
		t.Fatalf("a raise on the projector holding its health lock could not take room-101's (%v): the unassign took room-101's before the projector's", err)
	}
	h.commit(ctx, t)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := len(f.open(t)); n != 0 {
		t.Fatalf("open = %d after the unassign, want its alarm cleared", n)
	}
}

// lockHolder is a second session standing in for another writer: it takes
// health locks in a transaction of its own and waits for a writer under test
// to queue behind one.
type lockHolder struct {
	conn     *pgx.Conn
	tx       pgx.Tx
	deadlock time.Duration
}

func newLockHolder(t *testing.T, dsn string) *lockHolder {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	var ms float64
	if err := conn.QueryRow(ctx, `select extract(epoch from current_setting('deadlock_timeout')::interval) * 1000`).Scan(&ms); err != nil {
		t.Fatal(err)
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	return &lockHolder{conn: conn, tx: tx, deadlock: time.Duration(ms) * time.Millisecond}
}

func (h *lockHolder) try(ctx context.Context, key string) error {
	_, err := h.tx.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, key)
	return err
}

func (h *lockHolder) lock(ctx context.Context, t *testing.T, keys ...string) {
	t.Helper()
	for _, key := range keys {
		if err := h.try(ctx, key); err != nil {
			t.Fatal(err)
		}
	}
}

// awaitWaiter returns once another session of the database waits on the
// advisory lock key hashes to, and past the deadlock detector's one check for
// that wait, so a cycle the holder's next wait closes is found on the holder's
// side, every time. done is the writer's result: it ending first fails the
// test.
//
// The wait is read from pg_locks, never pg_stat_activity: inside the holder's
// transaction pg_stat_activity is a snapshot of the sessions there were at its
// first read, so a writer whose pool connects after that is never seen to wait
// (#3515).
func (h *lockHolder) awaitWaiter(t *testing.T, key string, done <-chan error) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !h.waits(t, key) {
		select {
		case err := <-done:
			t.Fatalf("the writer ended (%v) without waiting on %s", err, key)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("the writer never waited on %s", key)
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(h.deadlock + 500*time.Millisecond)
}

// The lock holder sees a writer that queues on its lock from a connection
// opened after the holder started looking, as a pool that dials a new
// connection on a busy machine does (#3515). A look at pg_stat_activity
// inside the holder's transaction keeps the sessions of its first read, so
// it never saw this writer and the test failed at its deadline.
func TestALockHolderSeesAWriterThatConnectsLate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	const key = "health/component/late"
	h := newLockHolder(t, dsn)
	h.lock(ctx, t, key)
	done := make(chan error, 1)
	go func() {
		time.Sleep(200 * time.Millisecond)
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			done <- err
			return
		}
		defer func() { _ = conn.Close(ctx) }()
		_, err = conn.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, key)
		done <- err
	}()
	h.awaitWaiter(t, key, done)
	h.commit(ctx, t)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func (h *lockHolder) commit(ctx context.Context, t *testing.T) {
	t.Helper()
	if err := h.tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

// waits reports whether another session waits on the advisory lock key
// hashes to (pg_locks splits the 64-bit key into classid and objid).
func (h *lockHolder) waits(t *testing.T, key string) bool {
	t.Helper()
	var waiting bool
	if err := h.tx.QueryRow(context.Background(), `select exists (select 1 from pg_locks l
		where l.locktype = 'advisory' and not l.granted and l.pid <> pg_backend_pid()
		  and l.database = (select oid from pg_database where datname = current_database())
		  and ((l.classid::bigint << 32) | l.objid::bigint) = hashtextextended($1, 0))`, key).Scan(&waiting); err != nil {
		t.Fatal(err)
	}
	return waiting
}

// waitsOnTx reports whether another session waits for tx to end, as a writer
// does when it queues on a row tx holds a lock on. It reads pg_locks, never
// pg_stat_activity, for the reason awaitWaiter gives (#3516). tx must hold the
// row lock already, so it has a transaction id.
func waitsOnTx(t *testing.T, tx pgx.Tx) bool {
	t.Helper()
	var waiting bool
	if err := tx.QueryRow(context.Background(), `select exists (select 1 from pg_locks w
		join pg_locks m on m.locktype = 'transactionid' and m.granted and m.pid = pg_backend_pid()
		where w.locktype = 'transactionid' and not w.granted and w.pid <> pg_backend_pid()
		  and w.transactionid = m.transactionid)`).Scan(&waiting); err != nil {
		t.Fatal(err)
	}
	return waiting
}

// A writer that queues on a row from a connection opened after the holder
// started looking is seen to wait (#3516), as with an advisory lock.
func TestARowLockHolderSeesAWriterThatConnectsLate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	setup, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = setup.Close(context.Background()) })
	if _, err := setup.Exec(ctx, `create table late_row (id int primary key); insert into late_row values (1)`); err != nil {
		t.Fatal(err)
	}
	h := newLockHolder(t, dsn)
	if _, err := h.tx.Exec(ctx, `select id from late_row where id = 1 for update`); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		time.Sleep(200 * time.Millisecond)
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			done <- err
			return
		}
		defer func() { _ = conn.Close(ctx) }()
		_, err = conn.Exec(ctx, `select id from late_row where id = 1 for update`)
		done <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for !waitsOnTx(t, h.tx) {
		if time.Now().After(deadline) {
			t.Fatal("the writer never waited on the row the holder locks")
		}
		time.Sleep(20 * time.Millisecond)
	}
	h.commit(ctx, t)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// A level's health effect edit recomputes every component with an open alarm
// at it, and takes their health locks once, in the one order (#3489). One
// recompute per component took the second component's lock after the first
// one's system and hq. Two sessions hold the two projectors' locks; the edit
// queues on one, which is let go; the edit then queues on the other, whose
// holder takes hq as a raise on that projector would next.
func TestASeverityEffectEditTakesNoComponentsHealthLockAfterALocations(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	ctx := f.ctx
	std := "classroom-std"
	if _, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "room-102", StandardID: &std, LocationName: strptr("hq")}, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	projector := storagetest.MintProduct(t, ctx, f.gw, "projector").Name
	proj2, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "proj-2", ProductName: &projector}, f.all, f.all, f.all, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.gw.AssignSlot(ctx, "", "room-102", "projection", "proj-2", f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateSeverityLevel(ctx, "", storage.SeverityLevel{Name: "major", Color: "orange", Rank: 35}, f.all); err != nil {
		t.Fatal(err)
	}
	for _, comp := range []string{f.projectorN, "proj-2"} {
		if _, err := f.gw.RaiseAlarm(ctx, "", comp, storage.AlarmSpec{Severity: "major", Message: "lamp hours"}); err != nil {
			t.Fatal(err)
		}
	}
	keys := []string{"health/component/" + f.projector, "health/component/" + proj2.ID}
	holders := []*lockHolder{newLockHolder(t, f.dsn), newLockHolder(t, f.dsn)}
	for i, h := range holders {
		h.lock(ctx, t, keys[i])
	}
	var hq string
	if err := holders[0].tx.QueryRow(ctx, `select id::text from location where name = 'hq'`).Scan(&hq); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		outage := "outage"
		_, err := f.gw.UpdateSeverityLevel(ctx, "", "major", storage.SeverityLevelPatch{HealthEffect: &outage}, f.all)
		done <- err
	}()
	// The edit queues on one projector's lock; that holder lets go, and the
	// edit queues on the other.
	second := runIntoSecond(t, holders, keys, done)
	time.Sleep(second.deadlock + 500*time.Millisecond)
	wait, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := second.try(wait, "health/location/"+hq); err != nil {
		t.Fatalf("a raise on a projector holding its health lock could not take hq's (%v): the edit took hq's before that projector's", err)
	}
	second.commit(ctx, t)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// runIntoSecond holds keys[i] in holders[i] until the writer under test
// (done is its result) queues on one of them, lets that holder go, and
// returns the other once the writer queues on its key too, past the
// deadlock detector's check for that wait. Which key the writer reaches
// first is its own business; the test needs it holding whatever it took
// before the second.
func runIntoSecond(t *testing.T, holders []*lockHolder, keys []string, done <-chan error) *lockHolder {
	t.Helper()
	ctx := context.Background()
	await := func(want func() bool, what string) {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for !want() {
			select {
			case err := <-done:
				t.Fatalf("the writer ended (%v) without waiting on %s", err, what)
			default:
			}
			if time.Now().After(deadline) {
				t.Fatalf("the writer never waited on %s", what)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	first := -1
	await(func() bool {
		for i, key := range keys {
			if holders[1-i].waits(t, key) {
				first = i
			}
		}
		return first >= 0
	}, "either held lock")
	holders[first].commit(ctx, t)
	second := holders[1-first]
	await(func() bool { return second.waits(t, keys[1-first]) }, "the other held lock")
	time.Sleep(second.deadlock + 500*time.Millisecond)
	return second
}

// A component batch takes its health locks once, in the one order (#3489).
// A fire on a component with a dependency edge is written on its own, and
// each raise recomputed its component's chain at once: proj-1, room-101, hq,
// then proj-2. A raise on proj-2 elsewhere (the sweep's) takes proj-2's lock
// and then hq's. Two sessions hold the two projectors' locks; the batch
// queues on one, which is let go; it then queues on the other, whose holder
// takes hq as that raise would next.
func TestAComponentBatchTakesNoComponentsHealthLockAfterALocations(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	ctx := f.ctx
	std := "classroom-std"
	if _, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "room-102", StandardID: &std, LocationName: strptr("hq")}, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	projector := storagetest.MintProduct(t, ctx, f.gw, "projector").Name
	proj2, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "proj-2", ProductName: &projector}, f.all, f.all, f.all, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.gw.AssignSlot(ctx, "", "room-102", "projection", "proj-2", f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	// The edge sends the batch's fires through the one-at-a-time path.
	if _, err := storagetest.Connect(ctx, f.gw, "", f.projectorN, storagetest.Link{Upstream: "proj-2", Kind: connection.KindNetworkLink}, f.all); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "lamp-hot",
		SampleKey: "room-temperature", Fire: criteria("gt", 30), Severity: "high", Message: "Lamp running hot"}, f.all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, f.gw, "lamp-hot", f.projectorN, "proj-2")
	ev, err := f.gw.Evaluator("production")
	if err != nil {
		t.Fatal(err)
	}
	b := storage.IngestBatch{BatchID: fmt.Sprintf("lock-order-%d", time.Now().UnixNano()), Writer: storage.OutpostWriter("", "")}
	for _, c := range []string{f.projectorN, "proj-2"} {
		b.Groups = append(b.Groups, storage.IngestGroup{TaskID: "t-" + c, Writer: storage.OutpostWriter(c, "ep-"+c),
			Metrics: []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: c, Key: "room-temperature", Value: 35, Source: "poll", TS: time.Now()}}})
	}
	if res, err := ev.Land(ctx, b); err != nil || !res.Landed {
		t.Fatalf("land: %+v, %v", res, err)
	}
	keys := []string{"health/component/" + f.projector, "health/component/" + proj2.ID}
	holders := []*lockHolder{newLockHolder(t, f.dsn), newLockHolder(t, f.dsn)}
	for i, h := range holders {
		h.lock(ctx, t, keys[i])
	}
	var hq string
	if err := holders[0].tx.QueryRow(ctx, `select id::text from location where name = 'hq'`).Scan(&hq); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := ev.CalcTick(ctx)
		done <- err
	}()
	second := runIntoSecond(t, holders, keys, done)
	wait, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := second.try(wait, "health/location/"+hq); err != nil {
		t.Fatalf("a raise on a projector holding its health lock could not take hq's (%v): the batch took hq's before that projector's", err)
	}
	second.commit(ctx, t)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{f.projectorN, "proj-2"} {
		alarms, err := f.gw.ListAlarms(ctx, c, storage.AlarmFilter{})
		if err != nil {
			t.Fatal(err)
		}
		if len(alarms) != 1 {
			t.Fatalf("%s has %d open alarms, want the rule's one", c, len(alarms))
		}
	}
}

// A landing that evaluates its samples' event rules as they land takes its
// health locks once, in the one order (#3367). The evaluation bench's
// reference (per-mark-serial) evaluates each sample in the landing's
// transaction, and each raise recomputed its component's chain at once:
// proj-1, room-101, hq, then proj-2. On two evaluation holders, the other
// holder's raise on proj-2 takes proj-2's lock, then room-102's, then hq's,
// and the two deadlocked on every run of the bench with an endpoint on
// every component. Two sessions hold the two projectors' locks; the landing
// queues on one, which is let go; it then queues on the other, whose holder
// takes hq as that raise would next.
func TestALandingThatEvaluatesTakesNoComponentsHealthLockAfterALocations(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	ctx := f.ctx
	std := "classroom-std"
	if _, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "room-102", StandardID: &std, LocationName: strptr("hq")}, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	projector := storagetest.MintProduct(t, ctx, f.gw, "projector").Name
	proj2, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "proj-2", ProductName: &projector}, f.all, f.all, f.all, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.gw.AssignSlot(ctx, "", "room-102", "projection", "proj-2", f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "lamp-hot",
		SampleKey: "room-temperature", Fire: criteria("gt", 30), Severity: "high", Message: "Lamp running hot"}, f.all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, f.gw, "lamp-hot", f.projectorN, "proj-2")
	ev, err := f.gw.Evaluator("per-mark-serial")
	if err != nil {
		t.Fatal(err)
	}
	b := storage.IngestBatch{BatchID: fmt.Sprintf("land-lock-order-%d", time.Now().UnixNano()), Writer: storage.OutpostWriter("", "")}
	for _, c := range []string{f.projectorN, "proj-2"} {
		b.Groups = append(b.Groups, storage.IngestGroup{TaskID: "t-" + c, Writer: storage.OutpostWriter(c, "ep-"+c),
			Metrics: []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: c, Key: "room-temperature", Value: 35, Source: "poll", TS: time.Now()}}})
	}
	keys := []string{"health/component/" + f.projector, "health/component/" + proj2.ID}
	holders := []*lockHolder{newLockHolder(t, f.dsn), newLockHolder(t, f.dsn)}
	for i, h := range holders {
		h.lock(ctx, t, keys[i])
	}
	var hq string
	if err := holders[0].tx.QueryRow(ctx, `select id::text from location where name = 'hq'`).Scan(&hq); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		res, err := ev.Land(ctx, b)
		if err == nil && !res.Landed {
			err = fmt.Errorf("land: %+v", res)
		}
		done <- err
	}()
	second := runIntoSecond(t, holders, keys, done)
	wait, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := second.try(wait, "health/location/"+hq); err != nil {
		t.Fatalf("a raise on a projector holding its health lock could not take hq's (%v): the landing took hq's before that projector's", err)
	}
	second.commit(ctx, t)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// Both raises still happened: the landing evaluated both samples.
	for _, c := range []string{f.projectorN, "proj-2"} {
		alarms, err := f.gw.ListAlarms(ctx, c, storage.AlarmFilter{})
		if err != nil {
			t.Fatal(err)
		}
		if len(alarms) != 1 {
			t.Fatalf("%s has %d open alarms, want the rule's one", c, len(alarms))
		}
	}
}
