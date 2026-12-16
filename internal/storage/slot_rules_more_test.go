package storage_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// More of the shipped rules (#3697): a set of failing members, choices,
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

// slotAlarmIDs is the open alarms of the shipped rules on a system, by id.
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
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "projection", Quorum: new(2), Capacity: &two}); err != nil {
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
	if err := f.gw.RemoveMember(f.ctx, "", "room-101", f.projectorN, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.projectorIn(t, "proj-4", "room-101")
	f.sweep(t)
	if ids := f.slotAlarmIDs(t, "room-101"); len(ids) != 1 || ids[0] != first || f.namedMembers(t, first) != "proj-2,proj-3" {
		t.Fatalf("after replacing proj-1: slot alarms %v naming %q, want %s still open naming proj-2 and proj-3", ids, f.namedMembers(t, first), first)
	}
}

// A dead component taken out of its slot stays in the system, so it still
// counts, named with no slot, beside the Warning that its slot is short. Once
// it leaves the system its alarm clears.
func TestADeadComponentTakenOutOfItsSlotCountsUntilItLeaves(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.down(t, f.projectorN)
	f.sweep(t)
	first := f.slotAlarmIDs(t, "room-101")
	if err := f.gw.UnassignSlot(f.ctx, "", "room-101", "projection", f.projectorN, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	if got, want := f.shipped(t, "room-101"), "component-outage[/proj-1] system-incomplete[projection/]"; got != want {
		t.Fatalf("shipped alarms once the slot emptied = %q, want %q", got, want)
	}
	if got := f.rows(t, `select (cleared_at is null)::text from alarm where id = $1::uuid`, first[0]); got[0] != "true" {
		t.Fatal("the alarm cleared and opened again as its component left the slot, want the same one held")
	}
	if err := f.gw.RemoveMember(f.ctx, "", "room-101", f.projectorN, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	if got, want := f.shipped(t, "room-101"), "system-incomplete[projection/]"; got != want {
		t.Fatalf("shipped alarms once the projector left = %q, want %q", got, want)
	}
	if got, want := f.health(t), "healthy  "; got != want {
		t.Fatalf("health = %q, want %q", got, want)
	}
}

// choiceRoom builds av-std, a standard whose display choice is a projector
// (first) or a panel, each its own slot, and room-a on it
// with proj-a in the projector slot.
func (f *sysAlarmFixture) choiceRoom(t *testing.T) {
	t.Helper()
	if _, err := f.gw.CreateStandardFromTemplate(f.ctx, "", storage.StandardFromTemplate{
		Template: "test", Name: "av-std", Label: "AV",
		Choices: []storage.SlotChoiceSpec{{Name: "display", Label: "Display", Alternates: []storage.AlternateSpec{{Name: "projector", Label: "Projector"}, {Name: "panel", Label: "Panel"}}}},
		Slots: []storage.TemplateSlot{
			{SystemSlotSpec: storage.SystemSlotSpec{Name: "proj", Label: "Projector", Quorum: new(1)}, Choice: "display", Alternate: "projector"},
			{SystemSlotSpec: storage.SystemSlotSpec{Name: "panel", Label: "Panel", Quorum: new(1)}, Choice: "display", Alternate: "panel"},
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

// In a choice, only the slots of the alternate in use are checked, by all
// three rules: the empty panel is not short, and a dead projector still
// answers the choice, since it is what was installed, so it takes the system
// down rather than handing the choice to an empty panel. A working panel put in
// takes the choice over and clears the alarm.
func TestOnlyTheActiveAlternatesSlotsAreChecked(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.choiceRoom(t)
	f.sweep(t)
	if got, h := f.shipped(t, "room-a"), f.healthOf(t, "room-a"); got != "" || h != "healthy " {
		t.Fatalf("with the projector working and no panel: alarms %q, health %q, want none and healthy (the panel is the alternate not taken)", got, h)
	}
	f.down(t, "proj-a")
	f.sweep(t)
	if got, want := f.shipped(t, "room-a"), "component-outage[proj/proj-a]"; got != want {
		t.Fatalf("shipped alarms with the projector dead = %q, want %q", got, want)
	}
	if got := f.healthOf(t, "room-a"); got != "outage own" {
		t.Fatalf("with the projector dead: %q, want outage own", got)
	}
	f.fill(t, "room-a", "panel", "panel-a")
	f.sweep(t)
	if got, h := f.shipped(t, "room-a"), f.healthOf(t, "room-a"); got != "" || h != "healthy " {
		t.Fatalf("with the panel working: alarms %q, health %q, want none and healthy", got, h)
	}
	// The projector's slot is not in use, so it moves nothing; the panel does.
	f.down(t, "panel-a")
	f.sweep(t)
	if got := f.healthOf(t, "room-a"); got != "outage own" {
		t.Fatalf("with both dead: %q, want outage own", got)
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

// A system's binding override turns component-outage off for that system
// alone; a standard's override does the same for its systems.
func TestABindingOverrideTurnsAShippedRuleOff(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.roomTwo(t)
	if _, err := f.gw.CreateSystemEventRuleBinding(f.ctx, "", "component-outage", storage.SystemEventRuleBindingSpec{System: "room-101",
		Overrides: storage.SystemEventRuleOverrides{Enabled: new(false)}}, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.down(t, f.projectorN)
	f.down(t, "proj-b")
	f.sweep(t)
	if a, b := f.shipped(t, "room-101"), f.shipped(t, "room-102"); a != "" || b != "component-outage[projection/proj-b]" {
		t.Fatalf("room-101 holds %q and room-102 %q, want component-outage off on room-101 alone", a, b)
	}
	if _, err := f.gw.CreateSystemEventRuleBinding(f.ctx, "", "component-outage", storage.SystemEventRuleBindingSpec{Standard: "classroom-std",
		Overrides: storage.SystemEventRuleOverrides{Enabled: new(false)}}, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	if b := f.shipped(t, "room-102"); b != "" {
		t.Fatalf("room-102 holds %q once its standard turned component-outage off, want none", b)
	}
}

// A standard can say a dead confidence monitor only degrades its systems: the
// slot is optional, and a rule of the standard's own raises Average.
func TestAStandardsOwnRuleDegradesForADeadMonitor(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.slot(t, "confidence-monitor", 0)
	f.fill(t, "room-101", "confidence-monitor", "monitor-1")
	if _, err := createBoundRule(f.ctx, f.gw, "classroom-std", storage.SystemEventRuleSpec{ComponentRead: f.all, SystemRead: f.all, Name: "confidence-monitor-down",
		FireCriteria: sp(`any(slot["confidence-monitor"].members, .alarm_effect == "outage")`), Severity: sp("average")}); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	dead := f.down(t, "monitor-1")
	f.sweep(t)
	if got, want := f.health(t), "degraded own "+dead.ID; got != want {
		t.Fatalf("health = %q, want %q", got, want)
	}
	if open := f.open(t); len(open) != 1 || *open[0].RaisedByRule != "confidence-monitor-down" || len(open[0].Slots) != 1 || open[0].Slots[0].ComponentName != "monitor-1" {
		t.Fatalf("open alarms = %+v, want the standard's rule's one naming monitor-1", open)
	}
}

// A system's quorum override of 0 drops that slot from the shipped rules, for
// that system alone. It needs system:update and is audited.
func TestAQuorumOfZeroDropsTheSlotForOneSystem(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.roomTwo(t)
	if err := f.gw.SetSlotOverride(f.ctx, "", "room-101", "projection", storage.SlotOverrideSpec{Quorum: new(0)}, f.all, scope.Set{}); !errors.Is(err, storage.ErrSystemForbidden) {
		t.Fatalf("an override without system:update = %v, want forbidden", err)
	}
	if err := f.gw.SetSlotOverride(f.ctx, "", "room-101", "projection", storage.SlotOverrideSpec{Quorum: new(0)}, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if n := f.rows(t, `select count(*)::text from audit_log where resource = 'system_slot_override'`); n[0] != "1" {
		t.Fatalf("audit rows = %s, want 1", n[0])
	}
	f.down(t, f.projectorN)
	f.down(t, "proj-b")
	f.sweep(t)
	if a, b := f.shipped(t, "room-101"), f.shipped(t, "room-102"); a != "" || b != "component-outage[projection/proj-b]" {
		t.Fatalf("room-101 holds %q and room-102 %q, want the slot dropped on room-101 alone", a, b)
	}
	if err := f.gw.UnassignSlot(f.ctx, "", "room-101", "projection", f.projectorN, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	// The projector is still in the system, in no slot, so it counts until it
	// leaves; the empty slot raises nothing.
	if err := f.gw.RemoveMember(f.ctx, "", "room-101", f.projectorN, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	if a, h := f.shipped(t, "room-101"), f.healthOf(t, "room-101"); a != "" || h != "healthy " {
		t.Fatalf("room-101 with its slot empty holds %q and reads %q, want none and healthy", a, h)
	}
}

// A system with no open alarm never reads impacted, even when a member it
// does not need is down under an outside root.
func TestASystemWithNoOpenAlarmIsNeverImpacted(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	two := 2
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "projection", Quorum: new(1), Capacity: &two}); err != nil {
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
	// An empty slot opens a Warning, which holds no health, so there is no
	// cause to give.
	f.slot(t, "mics", 1)
	f.settle(t)
	if got, want := f.shipped(t, "room-101"), "system-incomplete[mics/]"; got != want {
		t.Fatalf("shipped alarms = %q, want %q", got, want)
	}
	if got := f.healthOf(t, "room-101"); got != "healthy " {
		t.Fatalf("room-101 with an empty slot = %q, want healthy", got)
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
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "projection", Quorum: new(2), Capacity: &cap3}); err != nil {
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
	if len(open) != 1 || open[0].RaisedByRule == nil || *open[0].RaisedByRule != "component-outage" {
		t.Fatalf("listed alarms = %+v, want the component-outage alarm", open)
	}
	if err := f.gw.ClearAlarm(f.ctx, "", f.projectorN, dead.ID); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	if got := strings.Join(f.ruleEvents(t, "room-101"), ","); got != "rule-fired +alarm,rule-cleared +alarm" {
		t.Fatalf("events = %s, want the slot rule's fired and cleared, naming its alarm", got)
	}
}
