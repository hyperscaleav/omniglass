package storage_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A system alarm opens when the system came to have the problem. A component
// down for two days while another covers for it is no problem of the system's
// until someone takes the cover away, or changes what the rule asks, and no
// reading carries the time of that write. So the alarm opens at the write, not
// two days before it (#3697).
func TestASystemAlarmNeverOpensBeforeTheWriteThatCausedIt(t *testing.T) {
	t.Parallel()
	outages := `any(members, .alarm_effect == "outage")`
	type step func(*testing.T, *sysAlarmFixture) error
	// spare puts a second projector in the slot, so one down is covered.
	spare := func(t *testing.T, f *sysAlarmFixture) error {
		f.projectorIn(t, "proj-2", "room-101")
		return nil
	}
	optional := func(_ *testing.T, f *sysAlarmFixture) error {
		return f.gw.SetSlotOverride(f.ctx, "", "room-101", "projection", storage.SlotOverrideSpec{Quorum: new(0)}, f.all, f.all)
	}
	for name, c := range map[string]struct {
		before, write step
		// alarm is the rule that opens one.
		alarm    string
		severity string
	}{
		"a covering component leaves its slot": {spare, func(_ *testing.T, f *sysAlarmFixture) error {
			return f.gw.UnassignSlot(f.ctx, "", "room-101", "projection", "proj-2", f.all, f.all, f.all, f.all)
		}, "component-outage", "high"},
		"a quorum override is withdrawn": {optional, func(_ *testing.T, f *sysAlarmFixture) error {
			return f.gw.SetSlotOverride(f.ctx, "", "room-101", "projection", storage.SlotOverrideSpec{Withdraw: []string{storage.SlotOverrideQuorum}}, f.all, f.all)
		}, "component-outage", "high"},
		"a slot is deleted": {func(t *testing.T, f *sysAlarmFixture) error {
			f.slot(t, "extra", 0)
			f.rule(t, "watch", `none(slots, .name == "extra") && `+outages, "")
			return optional(t, f)
		}, func(_ *testing.T, f *sysAlarmFixture) error {
			return f.gw.DeleteSystemSlot(f.ctx, "", "standard", "classroom-std", "extra")
		}, "watch", "high"},
		"a rule's criteria are edited": {func(t *testing.T, f *sysAlarmFixture) error {
			f.rule(t, "watch", `len(members) > 9`, "")
			return optional(t, f)
		}, func(_ *testing.T, f *sysAlarmFixture) error {
			_, err := f.gw.UpdateSystemEventRule(f.ctx, "", "watch", storage.SystemEventRuleSpec{ComponentRead: f.all, SystemRead: f.all, VariableRead: f.all, FireCriteria: sp(outages)}, f.all)
			return err
		}, "watch", "high"},
		"a rule with a sustain is edited": {func(t *testing.T, f *sysAlarmFixture) error {
			f.rule(t, "watch", `len(members) > 9`, "")
			return optional(t, f)
		}, func(_ *testing.T, f *sysAlarmFixture) error {
			_, err := f.gw.UpdateSystemEventRule(f.ctx, "", "watch", storage.SystemEventRuleSpec{ComponentRead: f.all, SystemRead: f.all, VariableRead: f.all, FireCriteria: sp(outages), FireSustain: new(300 * time.Millisecond)}, f.all)
			return err
		}, "watch", "high"},
		"a rule is bound": {func(t *testing.T, f *sysAlarmFixture) error {
			f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: f.all, SystemRead: f.all, Name: "watch", FireCriteria: sp(outages), Severity: sp("high")})
			return optional(t, f)
		}, func(t *testing.T, f *sysAlarmFixture) error {
			f.bind(t, "watch", storage.SystemEventRuleBindingSpec{System: "room-101", VariableRead: f.all})
			return nil
		}, "watch", "high"},
		"a level comes to mean an outage": {nil, func(_ *testing.T, f *sysAlarmFixture) error {
			_, err := f.gw.UpdateSeverityLevel(f.ctx, "", "site-watch", storage.SeverityLevelPatch{HealthEffect: sp("outage")}, f.all)
			return err
		}, "component-outage", "site-watch"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newSysAlarmFixture(t)
			if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "projection", Quorum: new(1), Capacity: intp(2)}); err != nil {
				t.Fatal(err)
			}
			if _, err := f.gw.CreateSeverityLevel(f.ctx, "", storage.SeverityLevel{Name: "site-watch", Label: "Site watch", Color: "gray", Rank: 95, HealthEffect: "none"}, f.all); err != nil {
				t.Fatal(err)
			}
			if c.before != nil {
				if err := c.before(t, f); err != nil {
					t.Fatal(err)
				}
			}
			f.settle(t)
			f.alarmAt(t, f.projectorN, c.severity)
			f.settle(t)
			if n := len(f.open(t)); n != 0 {
				t.Fatalf("%d system alarms open before the write, want none", n)
			}
			time.Sleep(20 * time.Millisecond)
			wrote := f.rows(t, `select to_char(clock_timestamp(), 'YYYY-MM-DD HH24:MI:SS.US')`)[0]
			if err := c.write(t, f); err != nil {
				t.Fatal(err)
			}
			opened := func() string {
				for _, a := range f.open(t) {
					if a.RaisedByRule != nil && *a.RaisedByRule == c.alarm {
						return f.openedAt(t, a.ID)
					}
				}
				return ""
			}
			f.settle(t)
			got := opened()
			for deadline := time.Now().Add(10 * time.Second); got == "" && time.Now().Before(deadline); got = opened() {
				time.Sleep(50 * time.Millisecond) // the sustain runs
				f.settle(t)
			}
			if got == "" {
				t.Fatalf("no %s alarm after the write", c.alarm)
			}
			if got < wrote {
				t.Fatalf("the alarm opened at %s, before the write that caused it at %s", got, wrote)
			}
		})
	}
}

// The moment of a write holds back no alarm a component raises after it: the
// system's alarm still opens at the component's, whether the tick has spent
// the write's mark by then or finds both together (#3656, #3697).
func TestAComponentsAlarmAfterAWriteStillDatesTheSystemsAlarm(t *testing.T) {
	t.Parallel()
	for name, between := range map[string]bool{"a tick between them": true, "both on one tick": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newSysAlarmFixture(t)
			if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "projection", Quorum: new(1), Capacity: intp(2)}); err != nil {
				t.Fatal(err)
			}
			f.projectorIn(t, "proj-2", "room-101")
			f.settle(t)
			if err := f.gw.UnassignSlot(f.ctx, "", "room-101", "projection", "proj-2", f.all, f.all, f.all, f.all); err != nil {
				t.Fatal(err)
			}
			if between {
				f.settle(t)
			}
			time.Sleep(20 * time.Millisecond)
			dead := f.down(t, f.projectorN)
			time.Sleep(20 * time.Millisecond)
			f.settle(t)
			ids := f.slotAlarmIDs(t, "room-101")
			if len(ids) != 1 {
				t.Fatalf("shipped alarms = %v, want one", ids)
			}
			if got, want := f.openedAt(t, ids[0]), f.openedAt(t, dead.ID); got != want {
				t.Fatalf("the system's alarm opened at %s, want %s, when its component's did", got, want)
			}
		})
	}
}
