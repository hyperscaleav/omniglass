package storage_test

import (
	"context"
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
