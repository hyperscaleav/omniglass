package storage_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// More of the shipped slot rules (#3656): a slot's failing set, choices,
// overrides and bindings.

// projector makes a projector of the fixture's product and assigns it to
// system's projection slot.
func (f *sysAlarmFixture) projectorIn(t *testing.T, name, system string) {
	t.Helper()
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: name, ProductName: f.productOf(t, f.projectorN)}, f.all, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.AssignSlot(f.ctx, "", system, "projection", name, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
}

// slotAlarmIDs is the open slot alarms on a system, by id.
func (f *sysAlarmFixture) slotAlarmIDs(t *testing.T, system string) []string {
	t.Helper()
	return f.rows(t, `select a.id::text from alarm a join system_event_rule r on r.id = a.system_event_rule_id join system s on s.id = a.system_id
		where s.name = $1 and a.cleared_at is null and r.namespace = 'builtin' order by 1`, system)
}

// namedMembers is the members an alarm names, by name.
func (f *sysAlarmFixture) namedMembers(t *testing.T, alarmID string) string {
	t.Helper()
	return strings.Join(f.rows(t, `select c.name from alarm_slot x join component c on c.id = x.component_id
		where x.alarm_id = $1::uuid order by c.name`, alarmID), ",")
}

// Two failing members of one slot give one alarm naming both; a third
// failing does not clear and reopen it, and replacing one of them while
// another still fails keeps it open.
func TestFailingMembersOfOneSlotShareOneAlarm(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	two := 3
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "projection", Quorum: 2, Capacity: &two}); err != nil {
		t.Fatal(err)
	}
	f.projectorIn(t, "proj-2", "room-101")
	f.projectorIn(t, "proj-3", "room-101")
	f.sweep(t)
	f.down(t, f.projectorN)
	f.down(t, "proj-2")
	f.sweep(t)
	ids := f.slotAlarmIDs(t, "room-101")
	if len(ids) != 1 || f.namedMembers(t, ids[0]) != "proj-1,proj-2" {
		t.Fatalf("slot alarms %v naming %q, want one naming proj-1 and proj-2", ids, f.namedMembers(t, ids[0]))
	}
	first := ids[0]
	f.down(t, "proj-3")
	f.sweep(t)
	if ids := f.slotAlarmIDs(t, "room-101"); len(ids) != 1 || ids[0] != first || f.namedMembers(t, first) != "proj-1,proj-2,proj-3" {
		t.Fatalf("after a third failed: slot alarms %v, want %s still open naming all three", ids, first)
	}
	if err := f.gw.UnassignSlot(f.ctx, "", "room-101", "projection", f.projectorN, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.projectorIn(t, "proj-4", "room-101")
	f.sweep(t)
	if ids := f.slotAlarmIDs(t, "room-101"); len(ids) != 1 || ids[0] != first || f.namedMembers(t, first) != "proj-2,proj-3" {
		t.Fatalf("after replacing proj-1: slot alarms %v naming %q, want %s still open naming proj-2 and proj-3", ids, f.namedMembers(t, first), first)
	}
}

// A slot that empties clears its alarm.
func TestASlotThatEmptiesClearsItsAlarm(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.down(t, f.projectorN)
	f.sweep(t)
	if got := f.slotAlarmIDs(t, "room-101"); len(got) != 1 {
		t.Fatalf("slot alarms = %v, want one", got)
	}
	if err := f.gw.UnassignSlot(f.ctx, "", "room-101", "projection", f.projectorN, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	if got := f.slotAlarmIDs(t, "room-101"); len(got) != 0 {
		t.Fatalf("slot alarms once the slot emptied = %v, want none", got)
	}
	if got, want := f.health(t), "incomplete own "; got != want {
		t.Fatalf("health = %q, want %q", got, want)
	}
}

// choiceRoom builds av-std, a standard whose display choice is a projector
// (first) or a panel, each its own slot of impact outage, and room-a on it
// with proj-a in the projector slot.
func (f *sysAlarmFixture) choiceRoom(t *testing.T) {
	t.Helper()
	if _, err := f.gw.CreateStandardFromTemplate(f.ctx, "", storage.StandardFromTemplate{
		Template: "test", Name: "av-std", Label: "AV",
		Choices: []storage.SlotChoiceSpec{{Name: "display", Label: "Display", Alternates: []storage.AlternateSpec{{Name: "projector", Label: "Projector"}, {Name: "panel", Label: "Panel"}}}},
		Slots: []storage.TemplateSlot{
			{SystemSlotSpec: storage.SystemSlotSpec{Name: "proj", Label: "Projector", Quorum: 1, Impact: "outage"}, Choice: "display", Alternate: "projector"},
			{SystemSlotSpec: storage.SystemSlotSpec{Name: "panel", Label: "Panel", Quorum: 1, Impact: "outage"}, Choice: "display", Alternate: "panel"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	std := "av-std"
	if _, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: "room-a", StandardID: &std, LocationName: strptr("hq")}, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, slot string }{{"proj-a", "proj"}} {
		if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: c.name}, f.all, f.all, f.all, f.all, f.all); err != nil {
			t.Fatal(err)
		}
		if err := f.gw.AssignSlot(f.ctx, "", "room-a", c.slot, c.name, f.all, f.all, f.all, f.all); err != nil {
			t.Fatal(err)
		}
	}
}

// healthOf is a system's health and cause.
func (f *sysAlarmFixture) healthOf(t *testing.T, system string) string {
	t.Helper()
	rep, err := f.gw.SystemHealth(f.ctx, system, storage.HealthRange{}, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	return rep.Verdict + " " + rep.Cause
}

// In a choice, only the active alternate's slots are checked: a system is
// not incomplete for the alternate it did not take, its dead projector
// opens an alarm while the projector is the choice, and taking the panel
// instead clears that alarm with reason alternate.
func TestOnlyTheActiveAlternatesSlotsAreChecked(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.choiceRoom(t)
	f.sweep(t)
	if got := f.healthOf(t, "room-a"); got != "healthy " {
		t.Fatalf("with the projector working and no panel: %q, want healthy (the panel is the alternate not taken)", got)
	}
	f.down(t, "proj-a")
	f.sweep(t)
	ids := f.slotAlarmIDs(t, "room-a")
	if len(ids) != 1 {
		t.Fatalf("slot alarms with the projector dead = %v, want one", ids)
	}
	if got := f.healthOf(t, "room-a"); got != "outage own" {
		t.Fatalf("with the projector dead: %q, want outage own", got)
	}
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "panel-a"}, f.all, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.AssignSlot(f.ctx, "", "room-a", "panel", "panel-a", f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	if got := f.slotAlarmIDs(t, "room-a"); len(got) != 0 {
		t.Fatalf("slot alarms once the panel is the choice = %v, want none", got)
	}
	if got := f.rows(t, `select coalesce(cleared_reason, '') from alarm where id = $1::uuid`, ids[0]); got[0] != storage.ClearReasonAlternate {
		t.Fatalf("the projector's slot alarm cleared with reason %q, want %q", got[0], storage.ClearReasonAlternate)
	}
	if got := f.healthOf(t, "room-a"); got != "healthy " {
		t.Fatalf("with the panel working: %q, want healthy", got)
	}
}

// roomTwo builds room-102 on classroom-std with proj-b in its slot.
func (f *sysAlarmFixture) roomTwo(t *testing.T) {
	t.Helper()
	std := "classroom-std"
	if _, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: "room-102", StandardID: &std, LocationName: strptr("hq")}, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.projectorIn(t, "proj-b", "room-102")
}

// A system's binding override turns slot-outage off for that system alone;
// a standard's override does the same for its systems.
func TestABindingOverrideTurnsSlotOutageOff(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.roomTwo(t)
	off := false
	if _, err := f.gw.CreateSystemEventRuleBinding(f.ctx, "", "slot-outage", storage.SystemEventRuleBindingSpec{System: "room-101",
		Overrides: storage.SystemEventRuleOverrides{Enabled: &off}}, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.down(t, f.projectorN)
	f.down(t, "proj-b")
	f.sweep(t)
	if a, b := f.slotAlarms(t, "room-101"), f.slotAlarms(t, "room-102"); len(a) != 0 || len(b) != 1 {
		t.Fatalf("room-101 holds %v and room-102 %v, want slot-outage off on room-101 alone", a, b)
	}
	if _, err := f.gw.CreateSystemEventRuleBinding(f.ctx, "", "slot-outage", storage.SystemEventRuleBindingSpec{Standard: "classroom-std",
		Overrides: storage.SystemEventRuleOverrides{Enabled: &off}}, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	if b := f.slotAlarms(t, "room-102"); len(b) != 0 {
		t.Fatalf("room-102 holds %v once its standard turned slot-outage off, want none", b)
	}
}

// A system's slot override to impact none drops that slot from its slot
// rules and from incomplete, for that system alone. It needs system:update
// and is audited.
func TestAnImpactNoneOverrideDropsTheSlotForOneSystem(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.roomTwo(t)
	none := "none"
	if err := f.gw.SetSlotOverride(f.ctx, "", "room-101", "projection", storage.SlotOverrideSpec{Impact: &none}, f.all, scope.Set{}); !errors.Is(err, storage.ErrSystemForbidden) {
		t.Fatalf("an override without system:update = %v, want forbidden", err)
	}
	if err := f.gw.SetSlotOverride(f.ctx, "", "room-101", "projection", storage.SlotOverrideSpec{Impact: &none}, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if n := f.rows(t, `select count(*)::text from audit_log where resource = 'system_slot_override'`); n[0] != "1" {
		t.Fatalf("audit rows = %s, want 1", n[0])
	}
	f.down(t, f.projectorN)
	f.down(t, "proj-b")
	f.sweep(t)
	if a, b := f.slotAlarms(t, "room-101"), f.slotAlarms(t, "room-102"); len(a) != 0 || len(b) != 1 {
		t.Fatalf("room-101 holds %v and room-102 %v, want the slot dropped on room-101 alone", a, b)
	}
	if got := f.healthOf(t, "room-101"); got != "healthy " {
		t.Fatalf("room-101 = %q, want healthy", got)
	}
	if err := f.gw.UnassignSlot(f.ctx, "", "room-101", "projection", f.projectorN, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	if got := f.healthOf(t, "room-101"); got != "healthy " {
		t.Fatalf("room-101 with its slot empty = %q, want healthy, not incomplete (impact none)", got)
	}
}

// A system with no open alarm never reads impacted, even when a member it
// does not need is down under an outside root.
func TestASystemWithNoOpenAlarmIsNeverImpacted(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	two := 2
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "projection", Quorum: 1, Capacity: &two}); err != nil {
		t.Fatal(err)
	}
	f.projectorIn(t, "proj-2", "room-101")
	f.component(t, "pdu-1")
	f.powers(t, "pdu-1", f.projectorN, 1)
	f.sweep(t)
	f.down(t, "pdu-1")
	f.down(t, f.projectorN)
	f.settle(t)
	if got := f.slotAlarmIDs(t, "room-101"); len(got) != 0 {
		t.Fatalf("slot alarms with one of two at quorum 1 down = %v, want none", got)
	}
	if got := f.healthOf(t, "room-101"); got != "healthy " {
		t.Fatalf("room-101 = %q, want healthy", got)
	}
	// Incomplete with no alarm holding it records a cause, and it is own:
	// an empty slot is not anyone else's outage.
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "mics", Quorum: 1}); err != nil {
		t.Fatal(err)
	}
	f.settle(t)
	if got := f.healthOf(t, "room-101"); got != "incomplete own" {
		t.Fatalf("room-101 with an empty slot = %q, want incomplete own", got)
	}
}

// openedAt is when an alarm opened, as text to the microsecond.
func (f *sysAlarmFixture) openedAt(t *testing.T, alarmID string) string {
	t.Helper()
	return f.rows(t, `select to_char(raised_at, 'YYYY-MM-DD HH24:MI:SS.US') from alarm where id = $1::uuid`, alarmID)[0]
}

// A slot alarm opens at the newest input change it read, its member's
// failure, not when the tick evaluated it.
func TestASlotAlarmOpensWhenItsMemberFailed(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.sweep(t)
	dead := f.down(t, f.projectorN)
	f.sweep(t)
	ids := f.slotAlarmIDs(t, "room-101")
	if len(ids) != 1 {
		t.Fatalf("slot alarms = %v, want one", ids)
	}
	if got, want := f.openedAt(t, ids[0]), f.openedAt(t, dead.ID); got != want {
		t.Fatalf("slot alarm opened at %s, want %s, when the projector failed", got, want)
	}
}

// A slot alarm never opens before its root: a projector that failed before
// the outside PDU that took it down opens the system's alarm at the PDU's.
func TestASlotAlarmNeverOpensBeforeItsRoot(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.component(t, "pdu-1")
	f.powers(t, "pdu-1", f.projectorN, 1)
	f.sweep(t)
	f.down(t, f.projectorN)
	pdu := f.down(t, "pdu-1")
	f.settle(t)
	ids := f.slotAlarmIDs(t, "room-101")
	if len(ids) != 1 {
		t.Fatalf("slot alarms = %v, want one", ids)
	}
	if got, want := f.openedAt(t, ids[0]), f.openedAt(t, pdu.ID); got != want {
		t.Fatalf("slot alarm opened at %s, want %s, when its root opened", got, want)
	}
}

// A slot alarm that opens again never opens before the system's last
// alarm change: a quorum raised over a member that failed long ago opens
// it no earlier than the clear before it.
func TestASlotAlarmNeverOpensBeforeTheSystemsLastChange(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	cap3 := 3
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "projection", Quorum: 2, Capacity: &cap3}); err != nil {
		t.Fatal(err)
	}
	f.projectorIn(t, "proj-2", "room-101")
	f.sweep(t)
	f.down(t, "proj-2")
	f.sweep(t)
	first := f.slotAlarmIDs(t, "room-101")
	if len(first) != 1 {
		t.Fatalf("slot alarms = %v, want one", first)
	}
	one, two := 1, 2
	if err := f.gw.SetSlotOverride(f.ctx, "", "room-101", "projection", storage.SlotOverrideSpec{Quorum: &one}, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	cleared := f.rows(t, `select to_char(cleared_at, 'YYYY-MM-DD HH24:MI:SS.US') from alarm where id = $1::uuid`, first[0])[0]
	if err := f.gw.SetSlotOverride(f.ctx, "", "room-101", "projection", storage.SlotOverrideSpec{Quorum: &two}, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	again := f.slotAlarmIDs(t, "room-101")
	if len(again) != 1 || again[0] == first[0] {
		t.Fatalf("slot alarms = %v, want a new one", again)
	}
	if got := f.openedAt(t, again[0]); got < cleared {
		t.Fatalf("the slot alarm opened again at %s, before the last one cleared at %s", got, cleared)
	}
}

// A root on the system itself, one rule's alarm explaining another's, reads
// own and names the explaining alarm (listed change 2).
func TestARulePairOnTheSystemReadsOwn(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.rule(t, "no-picture", noPictureFire, noPictureClear)
	if _, err := createBoundRule(f.ctx, f.gw, "classroom-std", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "routing", Label: sp("Routing mismatch"),
		FireCriteria: sp(routingFire), ClearCriteria: sp(routingClear), Severity: sp("high"), Explains: []string{"no-picture"}}); err != nil {
		t.Fatal(err)
	}
	f.report(t, f.projectorN, "power-state", "on", "video-input", "hdmi1", "signal-state", "absent")
	f.report(t, "core-1", "selected-source#out1", "hdmi2")
	f.sweep(t)
	var routing string
	for _, a := range f.open(t) {
		if *a.RaisedByRule == "routing" {
			routing = a.ID
		}
	}
	if got, want := f.health(t), "outage own "+routing; got != want {
		t.Fatalf("health = %q, want %q: a root on the system itself is the system's own", got, want)
	}
}

// A slot alarm shows in the system's alarm list and its rule writes fired
// and cleared events like any rule (listed change 8).
func TestASlotAlarmIsListedAndWritesEvents(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	dead := f.down(t, f.projectorN)
	f.sweep(t)
	open := f.open(t)
	if len(open) != 1 || open[0].RaisedByRule == nil || *open[0].RaisedByRule != "slot-outage" {
		t.Fatalf("listed alarms = %+v, want the slot-outage alarm", open)
	}
	if err := f.gw.ClearAlarm(f.ctx, "", f.projectorN, dead.ID); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	if got := strings.Join(f.ruleEvents(t, "room-101"), ","); got != "rule-fired +alarm,rule-cleared +alarm" {
		t.Fatalf("events = %s, want the slot rule's fired and cleared, naming its alarm", got)
	}
}
