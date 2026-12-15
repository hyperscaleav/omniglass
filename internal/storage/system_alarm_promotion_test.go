package storage_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// When the outage behind a system alarm clears, the alarm follows the rule a
// component alarm follows (#3101, #3656): it becomes a root of its own, and is
// told as raised, only once its rule's fire sustain has run since that clear
// with no clear pending. Until then it keeps its cleared root and says
// nothing, so a recovery pages nobody.

// promotionRoom is the fixture with the shipped slot rule off in room-101 and
// one rule of its own on the projection slot, per slot or not, overridden for
// room-101 alone. It returns with the projector down and the rule's alarm open
// under the projector's.
func promotionRoom(t *testing.T, perSlot bool, clear string, over storage.SystemEventRuleOverrides) (f *sysAlarmFixture, dead, alarm storage.Alarm) {
	t.Helper()
	f = newSysAlarmFixture(t)
	f.pager(t)
	f.bind(t, "slot-outage", storage.SystemEventRuleBindingSpec{System: "room-101",
		Overrides: storage.SystemEventRuleOverrides{Enabled: boolp(false)}, VariableRead: f.all})
	subject := "slot.projection"
	if perSlot {
		subject = "each"
	}
	fire := subject + `.satisfying == 0`
	if perSlot {
		fire = `each.name == "projection" && ` + fire
	}
	if _, err := createBoundRule(f.ctx, f.gw, "classroom-std", storage.SystemEventRuleSpec{ComponentRead: f.all, SystemRead: f.all,
		Name: "projector-out", Label: sp("Projector out"), PerSlot: &perSlot, Severity: sp("high"),
		FireCriteria: sp(fire), ClearCriteria: sp(subject + clear)}); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	d := f.down(t, f.projectorN)
	f.sweep(t)
	open := f.open(t)
	if len(open) != 1 || open[0].RootAlarmID != d.ID || f.paged(t) != 0 {
		t.Fatalf("with the projector down, open = %+v (%d paged), want one quiet alarm under the projector's", open, f.paged(t))
	}
	f.bind(t, "projector-out", storage.SystemEventRuleBindingSpec{System: "room-101", Overrides: over, VariableRead: f.all})
	f.sweep(t)
	return f, *d, open[0]
}

// eachKind runs a test for a rule that names its slot and for a per-slot one.
func eachKind(t *testing.T, run func(t *testing.T, perSlot bool)) {
	t.Helper()
	for name, perSlot := range map[string]bool{"named-slot": false, "per-slot": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run(t, perSlot)
		})
	}
}

// passes stands in for time passing: every pending system streak and every
// clear moves back by d.
func (f *sysAlarmFixture) passes(t *testing.T, d time.Duration) {
	t.Helper()
	f.exec(t, `update system_event_rule_state set since = since - make_interval(secs => $1), due_at = due_at - make_interval(secs => $1)`, d.Seconds())
	f.exec(t, `update alarm set cleared_at = cleared_at - make_interval(secs => $1) where cleared_at is not null`, d.Seconds())
}

// told counts the notifications sent for one alarm, raised or cleared, open
// or not.
func (f *sysAlarmFixture) told(t *testing.T, alarmID string) string {
	t.Helper()
	return f.rows(t, `select count(*) filter (where transition = 'raised') || ' raised ' || count(*) filter (where transition = 'cleared') || ' cleared'
		from notification where alarm_id = $1::uuid and status <> 'suppressed'`, alarmID)[0]
}

// idle fails when a tick would evaluate any system now: an alarm waiting for
// its promotion costs nothing until it is due.
func (f *sysAlarmFixture) idle(t *testing.T) {
	t.Helper()
	due, err := f.gw.ExportDueSystems(f.ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 0 {
		t.Errorf("systems due while the alarm waits = %v, want none", due)
	}
}

// The projector recovers and the rule holds its clear for an hour: nobody is
// paged while it holds, nor when the alarm then clears.
func TestARecoveryHoldingItsClearPagesNobody(t *testing.T) {
	t.Parallel()
	eachKind(t, func(t *testing.T, perSlot bool) {
		hour := time.Hour
		f, dead, alarm := promotionRoom(t, perSlot, `.satisfying > 0`, storage.SystemEventRuleOverrides{ClearSustain: &hour})
		if err := f.gw.ClearAlarm(f.ctx, "", f.projectorN, dead.ID); err != nil {
			t.Fatal(err)
		}
		f.sweep(t)
		f.sweep(t)
		if got := f.told(t, alarm.ID); got != "0 raised 0 cleared" {
			t.Fatalf("the projector recovered and the rule holds its clear: told %s, want nothing", got)
		}
		open := f.open(t)
		if len(open) != 1 || !open[0].Consequential() || open[0].RootAlarmID != dead.ID {
			t.Fatalf("open = %+v, want the alarm still under the projector's cleared one", open)
		}
		if got, want := f.health(t), "outage own "+dead.ID; got != want {
			t.Errorf("health while the clear is held = %q, want %q", got, want)
		}
		f.idle(t)
		f.passes(t, time.Hour+time.Second)
		f.sweep(t)
		if n := len(f.open(t)); n != 0 {
			t.Fatalf("%d alarms open once the clear has held its hour, want none", n)
		}
		if got := f.told(t, alarm.ID); got != "0 raised 0 cleared" {
			t.Fatalf("the alarm closed: told %s, want nothing, for nobody was told it opened", got)
		}
	})
}

// The projector recovers but the rule still fires: once the fire sustain
// room-101's own binding sets has run since the recovery, the alarm stands on
// its own and is told once.
func TestAnAlarmOutlastingItsRootIsToldOnceAfterItsSustain(t *testing.T) {
	t.Parallel()
	eachKind(t, func(t *testing.T, perSlot bool) {
		ten := 10 * time.Minute
		f, dead, alarm := promotionRoom(t, perSlot, `.satisfying > 1`, storage.SystemEventRuleOverrides{FireSustain: &ten})
		if err := f.gw.ClearAlarm(f.ctx, "", f.projectorN, dead.ID); err != nil {
			t.Fatal(err)
		}
		f.sweep(t)
		f.passes(t, 9*time.Minute)
		f.sweep(t)
		open := f.open(t)
		if len(open) != 1 || !open[0].Consequential() || f.paged(t) != 0 {
			t.Fatalf("nine minutes after its root cleared, open = %+v (%d paged), want it quiet under its old root", open, f.paged(t))
		}
		f.idle(t)
		f.passes(t, 2*time.Minute)
		f.sweep(t)
		open = f.open(t)
		if len(open) != 1 || open[0].Consequential() || open[0].PromotedAt == nil || open[0].RootAlarmID != dead.ID {
			t.Fatalf("eleven minutes after its root cleared, open = %+v, want it promoted, its old root kept", open)
		}
		if got, want := f.health(t), "outage own "+alarm.ID; got != want {
			t.Errorf("health once promoted = %q, want %q", got, want)
		}
		f.sweep(t)
		f.passes(t, time.Hour)
		f.sweep(t)
		if got := f.told(t, alarm.ID); got != "1 raised 0 cleared" {
			t.Fatalf("told %s, want it raised exactly once", got)
		}
		f.idle(t)
	})
}

// The projector recovers and goes down again before the alarm is due: the
// alarm moves under the new outage and says nothing, however long it stays.
func TestAnAlarmTakenOverBeforeItIsDueIsNotTold(t *testing.T) {
	t.Parallel()
	eachKind(t, func(t *testing.T, perSlot bool) {
		ten := 10 * time.Minute
		f, dead, alarm := promotionRoom(t, perSlot, `.satisfying > 1`, storage.SystemEventRuleOverrides{FireSustain: &ten})
		if err := f.gw.ClearAlarm(f.ctx, "", f.projectorN, dead.ID); err != nil {
			t.Fatal(err)
		}
		f.sweep(t)
		again := f.down(t, f.projectorN)
		f.sweep(t)
		f.passes(t, 11*time.Minute)
		f.sweep(t)
		open := f.open(t)
		if len(open) != 1 || open[0].ID != alarm.ID || !open[0].Consequential() || open[0].RootAlarmID != again.ID {
			t.Fatalf("open = %+v, want the same alarm under the projector's new one %s", open, again.ID)
		}
		if got := f.told(t, alarm.ID); got != "0 raised 0 cleared" {
			t.Fatalf("told %s, want nothing: the new outage explains it", got)
		}
	})
}

// A PDU outside the system clears while the projector it feeds is still down.
// Until the projector's alarm stands on its own, the projector and the system
// both read impacted by the PDU; then both read it as their own, the system
// naming the projector's alarm.
func TestASystemReadsItsMembersRootUntilTheMembersAlarmIsPromoted(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.pager(t)
	f.component(t, "pdu-1")
	f.powers(t, "pdu-1", f.projectorN, 1)
	f.sweep(t)
	pdu := f.down(t, "pdu-1")
	own := f.down(t, f.projectorN)
	f.sweep(t)
	component := func() string {
		rep, err := f.gw.ComponentHealthReport(f.ctx, f.projectorN, storage.HealthRange{Window: time.Hour}, f.all)
		if err != nil {
			t.Fatal(err)
		}
		return rep.Verdict + " " + rep.Cause + " " + rep.RootAlarmID
	}
	reads := func(when, wantC, wantS string) {
		t.Helper()
		if c, s := component(), f.health(t); c != wantC || s != wantS {
			t.Errorf("%s: the projector reads %q and the system %q, want %q and %q", when, c, s, wantC, wantS)
		}
	}
	impacted := "outage impacted " + pdu.ID
	reads("with the PDU down", impacted, impacted)
	if err := f.gw.ClearAlarm(f.ctx, "", "pdu-1", pdu.ID); err != nil {
		t.Fatal(err)
	}
	// The system pass alone: the sweep that promotes the projector's alarm
	// has not run yet. Marking the system makes sure it is evaluated.
	f.exec(t, `insert into system_event_rule_due (system_id) values ($1::uuid) on conflict do nothing`, f.sysID)
	f.sweep(t)
	reads("between the PDU's clear and the promotion", impacted, impacted)
	f.idle(t)
	f.settle(t)
	// A component's own cause names no root: it is the alarm itself.
	reads("once the projector's alarm is promoted", "outage own ", "outage own "+own.ID)
	if n := f.paged(t); n != 0 {
		t.Errorf("%d raises paged on the system, want none: the projector's alarm is the one told", n)
	}
}
