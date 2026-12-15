package storage_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// heldHealthLock holds a system's health lock from a transaction of its own,
// so a test can line writers up behind it, and counts the sessions waiting
// on a lock from a connection of its own (pg_stat_activity is snapshotted
// once per transaction).
type heldHealthLock struct {
	t       *testing.T
	ctx     context.Context
	blocker pgx.Tx
	probe   *pgx.Conn
}

func holdSystemHealthLock(t *testing.T, f *sysAlarmFixture, systemID string) *heldHealthLock {
	t.Helper()
	return holdHealthLock(t, f, "system", systemID)
}

func holdHealthLock(t *testing.T, f *sysAlarmFixture, kind, id string) *heldHealthLock {
	t.Helper()
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(f.ctx) })
	blocker, err := conn.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = blocker.Rollback(f.ctx) })
	if _, err := blocker.Exec(f.ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, storage.ExportHealthLockKey(kind, id)); err != nil {
		t.Fatal(err)
	}
	probe, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { probe.Close(f.ctx) })
	return &heldHealthLock{t: t, ctx: f.ctx, blocker: blocker, probe: probe}
}

// waitFor returns once at least n sessions wait on a lock.
func (h *heldHealthLock) waitFor(n int, what string) {
	h.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var waiting int
		if err := h.probe.QueryRow(h.ctx, `select count(*) from pg_stat_activity where datname = current_database()
			and wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
			h.t.Fatal(err)
		}
		if waiting >= n {
			return
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("%s never waited on a lock", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (h *heldHealthLock) release() {
	h.t.Helper()
	if err := h.blocker.Rollback(h.ctx); err != nil {
		h.t.Fatal(err)
	}
}

// finish fails the test unless every write ends, and ends well.
func finish(t *testing.T, writes map[string]chan error) {
	t.Helper()
	for what, ch := range writes {
		select {
		case err := <-ch:
			if err != nil {
				t.Fatalf("%s failed: %v", what, err)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("%s never finished", what)
		}
	}
}

// Turning a rule off for one system while a member of that system goes into
// outage never deadlocks (#3655 review). Turning the rule off clears its
// alarm on the system, which takes the system's health lock, and marks the
// system due; the member's outage marks the system due, then takes the same
// health lock. Each must take the due mark before the health lock, or one
// holds the lock waiting on the other's mark while the other holds the mark
// waiting on the lock.
//
// The race is made certain by holding the system's health lock from a third
// transaction: the binding write queues on it first, the raise second, then
// the lock is let go.
func TestTurningARuleOffWhileAMemberGoesDownNeverDeadlocks(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.sensors(t, 3)
	f.rule(t, "sensors-counted", `slot.sensors.satisfying > 0`, `slot.sensors.satisfying == 0`)
	f.sweep(t)
	if open := f.open(t); len(open) != 1 {
		t.Fatalf("open = %+v, want the rule's alarm on room-101", open)
	}
	held := holdSystemHealthLock(t, f, f.sysID)
	off := false
	turnedOff := make(chan error, 1)
	go func() {
		_, err := f.gw.CreateSystemEventRuleBinding(f.ctx, "", "sensors-counted", storage.SystemEventRuleBindingSpec{System: "room-101",
			Overrides: storage.SystemEventRuleOverrides{Enabled: &off}, VariableRead: f.all}, f.all, f.all, f.all)
		turnedOff <- err
	}()
	held.waitFor(1, "turning the rule off")
	raised := make(chan error, 1)
	go func() {
		_, err := f.gw.RaiseAlarm(f.ctx, "", "sensor-2", storage.AlarmSpec{Severity: "high", Message: "down", DedupKey: "down"})
		raised <- err
	}()
	held.waitFor(2, "the member going down")
	held.release()
	finish(t, map[string]chan error{"turning the rule off": turnedOff, "the member going down": raised})
}

// Turning off a rule that holds alarms on two systems under one location,
// while a member of the second raises an alarm, never deadlocks (#3655
// review, #3489). Settling each system with a recompute of its own would
// take the first system's health lock and its location's, then the second
// system's, while the member's alarm takes the second system's and then the
// location's. (The alarm does not reach outage, so it marks nothing and
// waits on no due mark the settle holds.) One recompute at the end takes the systems' locks together,
// in id order, before any location's.
//
// The race is made certain by holding the location's health lock: turning
// the rule off queues on it first, the member's alarm second.
func TestTurningARuleOffOnTwoSystemsWhileAMemberRaisesNeverDeadlocks(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.secondRoom(t)
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: f.all, SystemRead: f.all, Name: "staffed", PerSlot: boolp(true),
		FireCriteria: sp(`each.satisfying > 0`), ClearCriteria: sp(`each.satisfying == 0`), Severity: sp("warning")})
	f.bind(t, "staffed", storage.SystemEventRuleBindingSpec{Platform: true, VariableRead: f.all})
	f.sweep(t)
	if a, b := f.openOn(t, "room-101"), f.openOn(t, "room-202"); len(a) == 0 || len(b) == 0 {
		t.Fatalf("open = %v and %v, want the rule's alarms on each system", a, b)
	}
	hq := f.rows(t, `select id::text from location where name = 'hq'`)
	held := holdHealthLock(t, f, "location", hq[0])
	off := false
	turnedOff := make(chan error, 1)
	go func() {
		_, err := f.gw.UpdateSystemEventRule(f.ctx, "", "staffed", storage.SystemEventRuleSpec{ComponentRead: f.all, SystemRead: f.all, Enabled: &off}, f.all)
		turnedOff <- err
	}()
	held.waitFor(1, "turning the rule off")
	raised := make(chan error, 1)
	go func() {
		_, err := f.gw.RaiseAlarm(f.ctx, "", "proj-9", storage.AlarmSpec{Severity: "warning", Message: "running warm", DedupKey: "warm"})
		raised <- err
	}()
	held.waitFor(2, "the member's alarm")
	held.release()
	finish(t, map[string]chan error{"turning the rule off": turnedOff, "the member's alarm": raised})
}

// A write that changes what a system's rules read is never lost to an
// evaluation already running (#3657 review). The system is already due; the
// member goes down and marks it due again, but has not committed when an
// evaluation reads the system, sees nothing wrong, and finishes. The mark
// must still be there afterwards, or the outage waits for some later change.
//
// The write is held open by holding the system's health lock, which it takes
// after its mark; the evaluation raises nothing, so it never takes it.
func TestAnEvaluationKeepsTheMarkOfAWriteItDidNotSee(t *testing.T) {
	t.Parallel()
	for what, evaluate := range map[string]func(f *sysAlarmFixture) error{
		"a batch": func(f *sysAlarmFixture) error {
			return f.gw.ExportEvaluateSystemBatch(f.ctx, []string{f.sysID}, time.Now())
		},
		"one at a time": func(f *sysAlarmFixture) error { return f.gw.ExportEvaluateSystemRules(f.ctx, f.sysID, time.Now()) },
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			f := newSysAlarmFixture(t)
			f.sweep(t)
			f.exec(t, `insert into system_event_rule_due (system_id) values ($1::uuid) on conflict (system_id) do nothing`, f.sysID)
			held := holdSystemHealthLock(t, f, f.sysID)
			raised := make(chan error, 1)
			go func() {
				_, err := f.gw.RaiseAlarm(f.ctx, "", f.projectorN, storage.AlarmSpec{Severity: "high", Message: "down", DedupKey: "down"})
				raised <- err
			}()
			held.waitFor(1, "the member going down")
			evaluated := make(chan error, 1)
			go func() { evaluated <- evaluate(f) }()
			finish(t, map[string]chan error{"the evaluation": evaluated})
			held.release()
			finish(t, map[string]chan error{"the member going down": raised})
			if due := f.rows(t, `select system_id::text from system_event_rule_due where system_id = $1::uuid`, f.sysID); len(due) != 1 {
				t.Fatalf("room-101 has %d due marks after its member went down behind an evaluation, want 1", len(due))
			}
			f.sweep(t)
			if got := f.slotAlarms(t, "room-101"); len(got) != 1 {
				t.Fatalf("open slot alarms = %v, want slot-outage's one", got)
			}
			if due := f.rows(t, `select system_id::text from system_event_rule_due where system_id = $1::uuid`, f.sysID); len(due) != 0 {
				t.Fatalf("room-101 is still due once its member's outage was evaluated")
			}
		})
	}
}

// A slot edit on a shared standard and an evaluation whose child system goes
// into outage never deadlock (#3657 review). The evaluation is of the child
// and of a second system of the standard; the child's outage marks its
// parent, the first system of the standard, due. The slot edit marks both
// systems of the standard due. An evaluation that held the second system's
// mark while it wrote the parent's would cross it.
//
// The evaluation is held, after it has read what it evaluates, on the row of
// the rule that takes the child down.
func TestASlotEditAndAChildsOutageNeverDeadlock(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	child, _ := f.childRoom(t)
	f.roomTwo(t)
	second := f.rows(t, `select id::text from system where name = 'room-102'`)[0]
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "system", child, storage.SystemSlotSpec{Name: "unit", Quorum: 1, Impact: "none"}); err != nil {
		t.Fatal(err)
	}
	f.component(t, "unit-1")
	if err := f.gw.AssignSlot(f.ctx, "", "codec-a", "unit", "unit-1", f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: f.all, SystemRead: f.all, Name: "unit-in", FireCriteria: sp(`slot.unit.member != ""`), Severity: sp("high")})
	f.bind(t, "unit-in", storage.SystemEventRuleBindingSpec{System: "codec-a"})
	f.exec(t, `delete from system_event_rule_due where system_id = $1::uuid`, f.sysID)
	f.exec(t, `insert into system_event_rule_due (system_id) select unnest($1::uuid[]) on conflict (system_id) do nothing`, []string{child, second})
	deadlocks := func() string {
		return f.rows(t, `select deadlocks::text from pg_stat_database where datname = current_database()`)[0]
	}
	before := deadlocks()
	holder, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close(f.ctx)
	rule, err := holder.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rule.Rollback(f.ctx) }()
	if _, err := rule.Exec(f.ctx, `select 1 from system_event_rule where name = 'unit-in' for update`); err != nil {
		t.Fatal(err)
	}
	batch := []string{child, second}
	slices.Sort(batch)
	evaluated := make(chan error, 1)
	go func() { evaluated <- f.gw.ExportEvaluateSystemBatch(f.ctx, batch, time.Now()) }()
	waitForWaiters(t, f.ctx, rule, 1, nil)
	edited := make(chan error, 1)
	go func() {
		_, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "projection", Label: "Picture"})
		edited <- err
	}()
	waitForWaiters(t, f.ctx, rule, 2, func() bool { return len(edited) == 1 })
	if err := rule.Rollback(f.ctx); err != nil {
		t.Fatal(err)
	}
	finish(t, map[string]chan error{"the evaluation": evaluated, "the slot edit": edited})
	if after := deadlocks(); after != before {
		t.Fatalf("the database counted %s deadlocks, %s before", after, before)
	}
	if got := f.slotAlarms(t, "codec-a"); len(got) != 0 {
		t.Logf("codec-a's slot alarms: %v", got)
	}
	if due := f.rows(t, `select system_id::text from system_event_rule_due where system_id = $1::uuid`, f.sysID); len(due) != 1 {
		t.Fatalf("room-101 has %d due marks after its child went into outage, want 1", len(due))
	}
}
