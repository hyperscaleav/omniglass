package storage_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A system alarm opened quiet under another alarm can lose that root without
// the root clearing: the member it names leaves its slot or is deleted, the
// root's severity stops meaning outage, or the rule that explained it no
// longer does. Nothing is explaining it then, so it is told at once, once
// (#3656). A wait keyed on the root's clear alone would leave it quiet for
// good.

// lostRoot is the fixture with a pager, and the shipped slot rule off in
// room-101 so one rule's alarm is the only one.
func lostRoot(t *testing.T) *sysAlarmFixture {
	t.Helper()
	f := newRuleFixture(t)
	f.pager(t)
	f.bind(t, "slot-outage", storage.SystemEventRuleBindingSpec{System: "room-101",
		Overrides: storage.SystemEventRuleOverrides{Enabled: boolp(false)}, VariableRead: f.all})
	return f
}

// warmRoom is lostRoot with three warm sensors, sensor-1 in outage at the
// level given, and the too-warm alarm open and quiet under sensor-1's.
func warmRoom(t *testing.T, severity string) (f *sysAlarmFixture, dead, alarm storage.Alarm) {
	t.Helper()
	f = lostRoot(t)
	if severity != "high" {
		if _, err := f.gw.CreateSeverityLevel(f.ctx, "", storage.SeverityLevel{Name: severity, Label: severity, Color: "red", Rank: 45, HealthEffect: "outage"}, f.all); err != nil {
			t.Fatal(err)
		}
	}
	ids := f.sensors(t, 3)
	f.temperatures(t, ids, 35, 35, 35)
	d, err := f.gw.RaiseAlarm(f.ctx, "", "sensor-1", storage.AlarmSpec{Severity: severity, Message: "down", DedupKey: "down"})
	if err != nil {
		t.Fatal(err)
	}
	f.rule(t, "too-warm", sensorsAverage+" > 30", sensorsAverage+" < 28")
	f.sweep(t)
	return f, *d, f.quietUnder(t, d.ID)
}

// quietUnder is the one open alarm of the system under root, told to nobody.
func (f *sysAlarmFixture) quietUnder(t *testing.T, root string) storage.Alarm {
	t.Helper()
	for _, a := range f.open(t) {
		if a.RootAlarmID == root {
			if got := f.told(t, a.ID); got != "0 raised 0 cleared" {
				t.Fatalf("the alarm under %s was told %s, want it quiet", root, got)
			}
			return a
		}
	}
	t.Fatalf("no open system alarm under %s: %+v", root, f.open(t))
	return storage.Alarm{}
}

// restart is a new server process on the same database: whatever the old one
// held in memory is gone.
func (f *sysAlarmFixture) restart(t *testing.T) {
	t.Helper()
	gw, err := storage.NewPG(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	f.gw = gw
}

// toldOnceAfterRestart restarts the server and checks the database alone
// brings the system back, and the alarm is then told exactly once.
func (f *sysAlarmFixture) toldOnceAfterRestart(t *testing.T, alarmID string) {
	t.Helper()
	f.restart(t)
	due, err := f.gw.ExportDueSystems(f.ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 || due[0] != f.sysID {
		t.Errorf("after a restart the systems due = %v, want room-101", due)
	}
	f.sweep(t)
	if got := f.told(t, alarmID); got != "1 raised 0 cleared" {
		t.Fatalf("nothing explains the alarm any more: told %s, want it raised once", got)
	}
	for _, a := range f.open(t) {
		if a.ID == alarmID && (a.Consequential() || a.PromotedAt == nil) {
			t.Errorf("the alarm = %+v, want it standing on its own", a)
		}
	}
	if got, want := f.health(t), "outage own "+alarmID; got != want {
		t.Errorf("health = %q, want %q", got, want)
	}
	f.sweep(t)
	f.passes(t, time.Hour)
	f.sweep(t)
	if got := f.told(t, alarmID); got != "1 raised 0 cleared" {
		t.Errorf("later ticks: told %s, want it raised once", got)
	}
	f.idle(t)
}

func (f *sysAlarmFixture) unassignSensor1(t *testing.T) {
	t.Helper()
	if err := f.gw.UnassignSlot(f.ctx, "", "room-101", "sensors", "sensor-1", f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
}

// sensor-1 leaves the slot with its own alarm still open: the room is still
// too warm by the other two.
func TestAnAlarmIsToldWhenItsRootsMemberLeavesTheSlot(t *testing.T) {
	t.Parallel()
	f, _, alarm := warmRoom(t, "high")
	f.unassignSensor1(t)
	f.toldOnceAfterRestart(t, alarm.ID)
}

// sensor-1 leaves and is deleted before the room is evaluated again, and its
// alarm goes with it.
func TestAnAlarmIsToldWhenItsRootIsDeleted(t *testing.T) {
	t.Parallel()
	f, _, alarm := warmRoom(t, "high")
	f.unassignSensor1(t)
	if err := f.gw.DeleteComponent(f.ctx, "", "sensor-1", f.all, f.all); err != nil {
		t.Fatal(err)
	}
	// Even with no due mark left, the lost root alone brings the room back.
	f.exec(t, `delete from system_event_rule_due`)
	f.toldOnceAfterRestart(t, alarm.ID)
}

// The level of sensor-1's alarm stops meaning outage.
func TestAnAlarmIsToldWhenItsRootsLevelStopsMeaningOutage(t *testing.T) {
	t.Parallel()
	f, _, alarm := warmRoom(t, "site-down")
	if _, err := f.gw.UpdateSeverityLevel(f.ctx, "", "site-down", storage.SeverityLevelPatch{HealthEffect: sp("degraded")}, f.all); err != nil {
		t.Fatal(err)
	}
	f.toldOnceAfterRestart(t, alarm.ID)
}

// A child system in outage leaves the slot it filled, which is still short.
func TestAnAlarmIsToldWhenItsRootsChildSystemLeavesTheSlot(t *testing.T) {
	t.Parallel()
	f := lostRoot(t)
	a, _ := f.childRoom(t)
	fire, clear := `slot.codecs.satisfying == 0`, `slot.codecs.satisfying > 0`
	if _, err := f.gw.CreateSystemEventRule(f.ctx, "", storage.SystemEventRuleSpec{ComponentRead: f.all, SystemRead: f.all, SystemUpdate: f.all, VariableRead: f.all,
		Name: "no-codec", FireCriteria: &fire, ClearCriteria: &clear, Severity: sp("high"), FireEventType: sp("rule-fired"), BindSystem: "room-101"}, f.all); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	down := f.downSystem(t, a)
	f.sweep(t)
	alarm := f.quietUnder(t, down.ID)
	if err := f.gw.UnassignChildSystem(f.ctx, "", "room-101", "codecs", "codec-a", f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.toldOnceAfterRestart(t, alarm.ID)
}

// The rule whose alarm explained it is edited to explain nothing.
func TestAnAlarmIsToldWhenItsRootsRuleStopsExplainingIt(t *testing.T) {
	t.Parallel()
	f := lostRoot(t)
	f.rule(t, "no-picture", noPictureFire, noPictureClear)
	all := scope.Set{All: true}
	if _, err := createBoundRule(f.ctx, f.gw, "classroom-std", storage.SystemEventRuleSpec{ComponentRead: all, SystemRead: all, Name: "routing", Label: sp("Routing mismatch"),
		FireCriteria: sp(routingFire), ClearCriteria: sp(routingClear), Severity: sp("warning"), Explains: []string{"no-picture"}}); err != nil {
		t.Fatal(err)
	}
	f.report(t, f.projectorN, "power-state", "on", "video-input", "hdmi1", "signal-state", "absent")
	f.report(t, "core-1", "selected-source#out1", "hdmi2")
	f.sweep(t)
	var root string
	for _, a := range f.open(t) {
		if *a.RaisedByRule == "routing" {
			root = a.ID
		}
	}
	alarm := f.quietUnder(t, root)
	if _, err := f.gw.UpdateSystemEventRule(f.ctx, "", "routing", storage.SystemEventRuleSpec{ComponentRead: all, SystemRead: all, Explains: []string{}}, f.all); err != nil {
		t.Fatal(err)
	}
	f.toldOnceAfterRestart(t, alarm.ID)
}

// The root goes while the rule holds its clear: nobody is told, neither while
// it holds nor when the alarm then closes.
func TestAnAlarmHoldingItsClearIsNotToldWhenItsRootGoes(t *testing.T) {
	t.Parallel()
	for name, deleted := range map[string]bool{"left-the-slot": false, "deleted": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, _, alarm := warmRoom(t, "high")
			hour := time.Hour
			f.bind(t, "too-warm", storage.SystemEventRuleBindingSpec{System: "room-101",
				Overrides: storage.SystemEventRuleOverrides{ClearSustain: &hour}, VariableRead: f.all})
			ids := f.rows(t, `select id::text from component where name like 'sensor-%' order by name`)
			f.temperatures(t, ids, 20, 20, 20)
			f.unassignSensor1(t)
			f.sweep(t)
			if deleted {
				if err := f.gw.DeleteComponent(f.ctx, "", "sensor-1", f.all, f.all); err != nil {
					t.Fatal(err)
				}
				f.sweep(t)
			}
			if n := len(f.open(t)); n != 1 {
				t.Fatalf("%d alarms open, want the one holding its clear", n)
			}
			if got := f.told(t, alarm.ID); got != "0 raised 0 cleared" {
				t.Fatalf("the rule holds its clear: told %s, want nothing", got)
			}
			f.idle(t)
			f.passes(t, time.Hour+time.Second)
			f.sweep(t)
			if n := len(f.open(t)); n != 0 {
				t.Fatalf("%d alarms open after the clear held its hour, want none", n)
			}
			if got := f.told(t, alarm.ID); got != "0 raised 0 cleared" {
				t.Fatalf("the alarm closed: told %s, want nothing, for nobody was told it opened", got)
			}
		})
	}
}
