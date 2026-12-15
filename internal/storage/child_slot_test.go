package storage_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A child system can fill a slot on its parent (#3657): it counts by its
// alarms, as a component does, so health never moves health.

// childRoom is room-101 with a slot that holds systems ("codecs", impact
// outage) and two children: codec-a, assigned to it, and codec-b, in no
// slot. It returns the children's ids.
func (f *sysAlarmFixture) childRoom(t *testing.T) (a, b string) {
	t.Helper()
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "system", f.sysID, storage.SystemSlotSpec{
		Name: "codecs", Quorum: 1, Impact: "outage", Holds: "systems"}); err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, n := range []string{"codec-a", "codec-b"} {
		s, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: n, ParentName: strptr("room-101")}, f.all, f.all, f.all)
		if err != nil {
			t.Fatal(err)
		}
		ids[n] = s.ID
	}
	if err := f.gw.AssignChildSystem(f.ctx, "", "room-101", "codecs", "codec-a", f.all, f.all); err != nil {
		t.Fatal(err)
	}
	return ids["codec-a"], ids["codec-b"]
}

// downSystem raises an outage-level alarm on a system.
func (f *sysAlarmFixture) downSystem(t *testing.T, systemID string) *storage.Alarm {
	t.Helper()
	a, _, err := f.gw.ExportRaiseSystemAlarm(f.ctx, systemID, storage.SystemAlarmSpec{Severity: "high", Message: "down", DedupKey: "down"})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// A child system assigned to its parent's slot counts in that slot by its
// alarms: in outage it opens slot-outage on the parent, which reads outage
// and names the child in the alarm's slot. A child in no slot moves nothing,
// and the child clearing clears the parent.
func TestAChildSystemInItsParentsSlotCountsByItsAlarms(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	a, b := f.childRoom(t)
	f.sweep(t)
	if got := f.healthOf(t, "room-101"); got != "healthy " {
		t.Fatalf("room-101 with its child in the slot = %q, want healthy", got)
	}
	f.downSystem(t, b)
	f.sweep(t)
	if got := f.slotAlarms(t, "room-101"); len(got) != 0 {
		t.Fatalf("a child in no slot going down opened %v on its parent, want nothing", got)
	}
	if got := f.healthOf(t, "room-101"); got != "healthy " {
		t.Fatalf("room-101 with a child in no slot down = %q, want healthy", got)
	}
	down := f.downSystem(t, a)
	f.sweep(t)
	if got := f.slotAlarms(t, "room-101"); strings.Join(got, ",") != "slot-outage slot:codecs" {
		t.Fatalf("open slot alarms = %v, want slot-outage's one about the codecs slot", got)
	}
	if got := f.healthOf(t, "room-101"); got != "outage own" {
		t.Fatalf("room-101 with its slotted child down = %q, want outage own", got)
	}
	named := f.rows(t, `select coalesce(x.child_system_id::text, '') from alarm_slot x join alarm al on al.id = x.alarm_id
		where al.system_id = $1::uuid and al.cleared_at is null and x.slot_name = 'codecs'`, f.sysID)
	if len(named) != 1 || named[0] != a {
		t.Fatalf("the slot alarm names %v in codecs, want codec-a", named)
	}
	if _, err := f.gw.ExportClearSystemAlarm(f.ctx, a, down.ID, "test"); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	if got := f.slotAlarms(t, "room-101"); len(got) != 0 {
		t.Fatalf("after codec-a recovered, open slot alarms = %v, want none", got)
	}
}

// Only a system's own child can be assigned, only to a slot that holds
// systems, and only if the slot accepts its standard: a slot naming no
// standards accepts any child, and one naming standards accepts only a
// child built to one of them. A component cannot fill a slot that holds
// systems.
func TestOnlyAnOwnChildBuiltToAnAcceptedStandardFillsASlotForSystems(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.childRoom(t)
	std := "classroom-std"
	for _, s := range []storage.SystemSpec{
		{Name: "elsewhere"},
		{Name: "codec-std", ParentName: strptr("room-101"), StandardID: &std},
	} {
		if _, err := f.gw.CreateSystem(f.ctx, "", s, f.all, f.all, f.all); err != nil {
			t.Fatal(err)
		}
	}
	var notChild *storage.ChildSystemShortfall
	if err := f.gw.AssignChildSystem(f.ctx, "", "room-101", "codecs", "elsewhere", f.all, f.all); !errors.As(err, &notChild) {
		t.Fatalf("assigning a system that is not room-101's child = %v, want refused as not its child", err)
	}
	var holds *storage.SlotHoldsShortfall
	if err := f.gw.AssignChildSystem(f.ctx, "", "room-101", "projection", "codec-b", f.all, f.all); !errors.As(err, &holds) {
		t.Fatalf("assigning a child to a slot that holds components = %v, want refused", err)
	}
	if err := f.gw.AssignSlot(f.ctx, "", "room-101", "codecs", f.projectorN, f.all, f.all, f.all, f.all); !errors.As(err, &holds) {
		t.Fatalf("assigning a component to a slot that holds systems = %v, want refused", err)
	}
	// The slot names no standard: a child built to one fills it.
	if err := f.gw.AssignChildSystem(f.ctx, "", "room-101", "codecs", "codec-std", f.all, f.all); err != nil {
		t.Fatalf("a child built to a standard, in a slot naming none = %v, want assigned", err)
	}
	if err := f.gw.UnassignChildSystem(f.ctx, "", "room-101", "codecs", "codec-std", f.all, f.all); err != nil {
		t.Fatal(err)
	}
	// Name a standard: a child built to none is refused, one built to it fills it.
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "system", f.sysID, storage.SystemSlotSpec{Name: "codecs",
		AcceptedStandards: []string{"classroom-std"}}); err != nil {
		t.Fatal(err)
	}
	var wrong *storage.StandardShortfall
	if err := f.gw.AssignChildSystem(f.ctx, "", "room-101", "codecs", "codec-b", f.all, f.all); !errors.As(err, &wrong) {
		t.Fatalf("a child built to no standard, in a slot naming one = %v, want refused", err)
	}
	if err := f.gw.AssignChildSystem(f.ctx, "", "room-101", "codecs", "codec-std", f.all, f.all); err != nil {
		t.Fatalf("a child built to the slot's standard = %v, want assigned", err)
	}
	slot := effectiveSlot(t, f, "codecs")
	if slot.Holds != "systems" || strings.Join(slot.AcceptedStandards, ",") != "classroom-std" ||
		strings.Join(slot.AssignedTo, ",") != "codec-a,codec-std" {
		t.Fatalf("the codecs slot reads holds %q, standards %v, assigned %v; want systems, classroom-std, codec-a and codec-std",
			slot.Holds, slot.AcceptedStandards, slot.AssignedTo)
	}
}

// Moving or deleting an assigned child is refused, naming the slot.
// system:update on only one of the two systems is refused. Each assignment
// writes its audit row.
func TestAnAssignedChildCannotBeMovedOrDeletedAndBothSystemsNeedUpdate(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	a, b := f.childRoom(t)
	if _, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: "room-102"}, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	var held *storage.ChildSystemAssigned
	_, err := f.gw.MoveSystem(f.ctx, "", "codec-a", storage.SystemMove{ParentName: strptr("room-102")}, f.all, f.all, f.all)
	if !errors.As(err, &held) || !strings.Contains(err.Error(), "codecs") {
		t.Fatalf("moving an assigned child = %v, want refused naming the codecs slot", err)
	}
	if err := f.gw.DeleteSystem(f.ctx, "", "codec-a", f.all, f.all); !errors.As(err, &held) || !strings.Contains(err.Error(), "codecs") {
		t.Fatalf("deleting an assigned child = %v, want refused naming the codecs slot", err)
	}
	parentOnly := scope.Set{SelfIDs: []string{f.sysID}}
	if err := f.gw.AssignChildSystem(f.ctx, "", "room-101", "codecs", "codec-b", f.all, parentOnly); !errors.Is(err, storage.ErrSystemForbidden) {
		t.Fatalf("assigning with system:update on the parent alone = %v, want forbidden", err)
	}
	childOnly := scope.Set{IDs: []string{b}}
	if err := f.gw.AssignChildSystem(f.ctx, "", "room-101", "codecs", "codec-b", f.all, childOnly); !errors.Is(err, storage.ErrSystemForbidden) {
		t.Fatalf("assigning with system:update on the child alone = %v, want forbidden", err)
	}
	if err := f.gw.UnassignChildSystem(f.ctx, "", "room-101", "codecs", "codec-a", f.all, parentOnly); !errors.Is(err, storage.ErrSystemForbidden) {
		t.Fatalf("unassigning with system:update on the parent alone = %v, want forbidden", err)
	}
	if err := f.gw.UnassignChildSystem(f.ctx, "", "room-101", "codecs", "codec-a", f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if got := f.rows(t, `select verb || ' ' || (coalesce(new, old)->>'child_system') from audit_log
		where resource = 'system_slot_assignment' and coalesce(new, old) ? 'child_system' order by seq`); strings.Join(got, ",") != "update codec-a,delete codec-a" {
		t.Fatalf("audit rows for one child's assign and unassign = %v, want update then delete, each naming codec-a", got)
	}
	if _, err := f.gw.MoveSystem(f.ctx, "", "codec-a", storage.SystemMove{ParentName: strptr("room-102")}, f.all, f.all, f.all); err != nil {
		t.Fatalf("moving the child once unassigned = %v, want moved", err)
	}
	if err := f.gw.DeleteSystem(f.ctx, "", "codec-a", f.all, f.all); err != nil {
		t.Fatalf("deleting the child once unassigned = %v, want deleted (id %s)", err, a)
	}
}

// A system rule reads a child system's calc output through a slot that
// holds systems, and a new output on the child marks the parent due.
// Reading the child's health through the slot is refused.
func TestASystemRuleReadsAChildsCalcOutputThroughItsSlot(t *testing.T) {
	t.Parallel()
	r := newSystemRig(t)
	all := scope.Set{All: true}
	child, err := r.gw.CreateSystem(r.ctx, "", storage.SystemSpec{Name: "sub-1", ParentName: strptr("sys-1")}, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.SetSystemSlot(r.ctx, "", "system", "sub-1", storage.SystemSlotSpec{Name: "left", Quorum: 1, Impact: "none"}); err != nil {
		t.Fatal(err)
	}
	r.assign("sub-1", "left", "m1")
	r.systemRule("sub-avg", []string{"sub-1"}, rules.CalcReduce{Expr: "avg(t)"})
	if _, err := r.gw.SetSystemSlot(r.ctx, "", "system", "sys-1", storage.SystemSlotSpec{Name: "subs", Quorum: 1, Impact: "none", Holds: "systems"}); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.AssignChildSystem(r.ctx, "", "sys-1", "subs", "sub-1", all, all); err != nil {
		t.Fatal(err)
	}
	for _, fire := range []string{`slot.subs["health"] == "outage"`, `any(slot.subs.members, #["health"] == "outage")`} {
		_, err := r.gw.CreateSystemEventRule(r.ctx, "", storage.SystemEventRuleSpec{ComponentRead: all, Name: "sub-down",
			FireCriteria: sp(fire), FireEventType: sp("rule-fired"), BindSystem: "sys-1", SystemRead: all, SystemUpdate: all, VariableRead: all}, all)
		if !errors.Is(err, storage.ErrSystemEventRuleInvalid) || !strings.Contains(err.Error(), "health may not be an input") {
			t.Errorf("a rule reading a child's health through %q = %v, want refused", fire, err)
		}
	}
	if _, err := r.gw.CreateSystemEventRule(r.ctx, "", storage.SystemEventRuleSpec{ComponentRead: all, Name: "sub-warm",
		FireCriteria: sp(`any(slot.subs.members, #["avg-temp"] > 30)`), Severity: sp("high"), FireEventType: sp("rule-fired"),
		BindSystem: "sys-1", SystemRead: all, SystemUpdate: all, VariableRead: all}, all); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.CalcTick(r.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.Exec(r.ctx, `delete from system_event_rule_due`); err != nil {
		t.Fatal(err)
	}
	r.temp("m1", "", 35)
	r.drain()
	if due := scalar(t, r.conn, `select count(*)::text from system_event_rule_due where system_id = '`+r.ids["sys-1"]+`'`); due != "1" {
		t.Fatalf("a new avg-temp on its child left %s due marks on sys-1, want one", due)
	}
	if _, err := r.gw.CalcTick(r.ctx); err != nil {
		t.Fatal(err)
	}
	got := scalar(t, r.conn, `select count(*)::text from alarm where system_id = '`+r.ids["sys-1"]+`' and cleared_at is null`)
	if got != "1" {
		t.Fatalf("sys-1 has %s open alarms, want the rule's one on its child %s's avg-temp of 35", got, child.ID)
	}
}

// Assigning a child to its parent's slot while a slotted child goes into
// outage never deadlocks, whichever goes first (#3657), because neither
// waits on the other. Both touch the parent and a child, but each takes one
// system's health lock, and a child's outage reaches its parent as a due mark,
// a row of its own that waits on no one (ADR-3650).
//
// Each race is made certain by holding a health lock from a third
// transaction, so one write is stopped part way while the other runs: first
// the parent's, with the assign stopped on it, and the outage must still
// finish; then the child's, with the outage stopped on it, and the unassign
// must still finish.
func TestAssigningAChildWhileAChildGoesDownNeverDeadlocks(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	a, b := f.childRoom(t)
	f.sweep(t)

	held := holdSystemHealthLock(t, f, f.sysID)
	assigned := make(chan error, 1)
	go func() {
		assigned <- f.gw.AssignChildSystem(f.ctx, "", "room-101", "codecs", "codec-b", f.all, f.all)
	}()
	held.waitFor(1, "assigning codec-b")
	down := make(chan error, 1)
	go func() {
		_, _, err := f.gw.ExportRaiseSystemAlarm(f.ctx, a, storage.SystemAlarmSpec{Severity: "high", Message: "down", DedupKey: "down"})
		down <- err
	}()
	finish(t, map[string]chan error{"codec-a going down while codec-b is assigned": down})
	held.release()
	finish(t, map[string]chan error{"assigning codec-b": assigned})
	f.sweep(t)

	// codec-b, now in the slot, goes down while it is taken out of it.
	heldChild := holdSystemHealthLock(t, f, b)
	bDown := make(chan error, 1)
	go func() {
		_, _, err := f.gw.ExportRaiseSystemAlarm(f.ctx, b, storage.SystemAlarmSpec{Severity: "high", Message: "down", DedupKey: "down"})
		bDown <- err
	}()
	heldChild.waitFor(1, "codec-b going down")
	unassigned := make(chan error, 1)
	go func() {
		unassigned <- f.gw.UnassignChildSystem(f.ctx, "", "room-101", "codecs", "codec-b", f.all, f.all)
	}()
	finish(t, map[string]chan error{"unassigning codec-b while it goes down": unassigned})
	heldChild.release()
	finish(t, map[string]chan error{"codec-b going down": bDown})
}

// The health report names a child in a slot by the reader's system read, as
// it names a component by its component read (#3657): a reader of the parent
// alone never learns the child's name, and a reader of every system sees it,
// with its alarms, however few components they may read.
func TestTheHealthReportNamesASlottedChildWithinSystemRead(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	a, _ := f.childRoom(t)
	f.downSystem(t, a)
	f.sweep(t)
	slot := func(read, compRead scope.Set) storage.HealthSlot {
		t.Helper()
		rep, err := f.gw.SystemHealth(f.ctx, "room-101", storage.HealthRange{Window: time.Hour}, read, compRead)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range rep.Slots {
			if s.Name == "codecs" {
				return s
			}
		}
		t.Fatal("the report has no codecs slot")
		return storage.HealthSlot{}
	}
	parentOnly, oneComponent := scope.Set{SelfIDs: []string{f.sysID}}, scope.Set{IDs: []string{f.projector}}
	if s := slot(parentOnly, f.all); len(s.AssignedTo) != 0 || len(s.Down) != 0 || len(s.Alarms) != 0 || s.Hidden != 1 {
		t.Errorf("a reader of room-101 alone sees assigned_to=%v down=%v alarms=%d hidden=%d, want no names and 1 hidden", s.AssignedTo, s.Down, len(s.Alarms), s.Hidden)
	}
	if s := slot(f.all, oneComponent); strings.Join(s.AssignedTo, ",") != "codec-a" || strings.Join(s.Down, ",") != "codec-a" ||
		s.Hidden != 0 || len(s.Alarms) != 1 || s.Alarms[0].Message != "down" {
		t.Errorf("a reader of every system sees assigned_to=%v down=%v alarms=%v hidden=%d, want codec-a and its alarm", s.AssignedTo, s.Down, s.Alarms, s.Hidden)
	}
}

// Criteria that read a child system's values are held to the writer's system
// read, as those reading a component's are to their component read (#3657):
// however many components they may read, a writer who cannot read the child
// cannot write a rule that would tell them its value.
func TestCriteriaReadingAChildAreHeldToSystemRead(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{
		Name: "codecs", Quorum: 1, Impact: "outage", Holds: "systems"}); err != nil {
		t.Fatal(err)
	}
	child, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: "codec-a", ParentName: strptr("room-101")}, f.all, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.gw.AssignChildSystem(f.ctx, "", "room-101", "codecs", "codec-a", f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: f.all, SystemRead: f.all, Name: "dark", FireCriteria: sp(darkFire)})
	childDark := storage.SystemEventRuleOverrides{FireCriteria: sp(`slot.codecs["signal-state"] == "absent"`)}
	parentOnly, both := self(f.sysID), scope.Set{SelfIDs: []string{f.sysID, child.ID}}
	for _, c := range []struct {
		what         string
		read, comp   scope.Set
		ov           storage.SystemEventRuleOverrides
		wantRefused  bool
		onTheBinding storage.SystemEventRuleBindingSpec
	}{
		{"the parent alone, every component", parentOnly, f.all, childDark, true, storage.SystemEventRuleBindingSpec{System: "room-101"}},
		{"the parent alone, one component", parentOnly, self(f.projector), childDark, true, storage.SystemEventRuleBindingSpec{System: "room-101"}},
		{"the parent alone, no component", parentOnly, scope.Set{}, childDark, true, storage.SystemEventRuleBindingSpec{System: "room-101"}},
		{"the parent alone, every component, on the standard", parentOnly, f.all, childDark, true, storage.SystemEventRuleBindingSpec{Standard: "classroom-std"}},
		{"the parent and the child, every component", both, f.all, childDark, false, storage.SystemEventRuleBindingSpec{System: "room-101"}},
		{"the parent and the child, one component", both, self(f.projector), childDark, false, storage.SystemEventRuleBindingSpec{System: "room-101"}},
		{"the parent and the child, no component", both, scope.Set{}, childDark, false, storage.SystemEventRuleBindingSpec{System: "room-101"}},
		{"the parent alone, criteria reading no child", parentOnly, f.all, storage.SystemEventRuleOverrides{FireCriteria: sp(`slot.projection["signal-state"] == "unknown"`)},
			false, storage.SystemEventRuleBindingSpec{System: "room-101"}},
	} {
		spec := c.onTheBinding
		spec.Overrides = c.ov
		b, err := f.gw.CreateSystemEventRuleBinding(f.ctx, "", "dark", spec, c.read, f.all, c.comp)
		if refused := errors.Is(err, storage.ErrSystemEventRuleCriteriaForbidden); refused != c.wantRefused || (!refused && err != nil) {
			t.Errorf("a writer reading %s: %v, want refused=%v", c.what, err, c.wantRefused)
		}
		if err == nil {
			if err := f.gw.DeleteSystemEventRuleBinding(f.ctx, "", "dark", b.ID, f.all, f.all); err != nil {
				t.Fatal(err)
			}
		}
	}
	// An edit of a binding is held as the bind is.
	b := f.bind(t, "dark", storage.SystemEventRuleBindingSpec{System: "room-101"})
	var patch storage.SystemEventRuleBindingPatch
	patch.FireCriteria.Set, patch.FireCriteria.Value = true, childDark.FireCriteria
	if _, err := f.gw.UpdateSystemEventRuleBinding(f.ctx, "", "dark", b.ID, patch, parentOnly, f.all, f.all); !errors.Is(err, storage.ErrSystemEventRuleCriteriaForbidden) {
		t.Errorf("a binding edited to read the child by a writer who cannot = %v, want refused", err)
	}
	// So is a rule's own criteria, which any later binding evaluates.
	spec := storage.SystemEventRuleSpec{ComponentRead: f.all, SystemRead: parentOnly, Name: "codec-dark", FireCriteria: childDark.FireCriteria, FireEventType: sp("rule-fired")}
	if _, err := f.gw.CreateSystemEventRule(f.ctx, "", spec, f.all); !errors.Is(err, storage.ErrSystemEventRuleCriteriaForbidden) {
		t.Errorf("a rule written by a writer who reads one system = %v, want refused", err)
	}
	if _, err := f.gw.UpdateSystemEventRule(f.ctx, "", "dark", storage.SystemEventRuleSpec{ComponentRead: f.all, SystemRead: parentOnly,
		FireCriteria: childDark.FireCriteria}, f.all); !errors.Is(err, storage.ErrSystemEventRuleCriteriaForbidden) {
		t.Errorf("a rule edited by a writer who reads one system = %v, want refused", err)
	}
}

// A preview evaluates a fill holding a child system for a reader who may read
// the child, however few components they may read, and not for one who may
// not (#3657).
func TestAPreviewEvaluatesAFillHoldingAChildWithinSystemRead(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	a, _ := f.childRoom(t)
	f.downSystem(t, a)
	perSlot := true
	codecs := func(read, compRead scope.Set) (storage.SystemEventRuleFill, storage.SystemEventRuleSlotReading) {
		t.Helper()
		set, err := f.gw.PreviewSystemEventRule(f.ctx, storage.SystemEventRulePreviewSpec{System: "room-101", PerSlot: &perSlot,
			FireCriteria: sp(`each.satisfying < each.quorum`)}, read, compRead, f.all)
		if err != nil {
			t.Fatal(err)
		}
		if len(set.Owners) != 1 || set.Owners[0].Error != "" {
			t.Fatalf("preview at room-101 = %+v, want one system and no error", set)
		}
		for _, fl := range set.Owners[0].Fills {
			for _, s := range fl.Slots {
				if s.Slot == "codecs" {
					return fl, s
				}
			}
		}
		t.Fatalf("no fill checks the codecs slot: %+v", set.Owners[0].Fills)
		return storage.SystemEventRuleFill{}, storage.SystemEventRuleSlotReading{}
	}
	for what, compRead := range map[string]scope.Set{"every component": f.all, "no component": {}} {
		if fl, s := codecs(f.all, compRead); !fl.Applies || fl.Would != "fire" || s.System != "codec-a" || s.SystemID != a || s.ComponentID != "" {
			t.Errorf("for a reader of every system and %s, the fill = applies %v (%q) would %s naming %+v, want it to fire naming codec-a", what, fl.Applies, fl.Missing, fl.Would, s)
		}
	}
	if fl, s := codecs(self(f.sysID), f.all); fl.Applies || fl.Would != "hold" || s.Component+s.ComponentID+s.System+s.SystemID != "" {
		t.Errorf("for a reader of room-101 alone, the fill = applies %v would %s naming %+v, want it not evaluated and the child unnamed", fl.Applies, fl.Would, s)
	}
}

// A rule's live state names the child system a firing read for a reader who
// may read it, and counts it as hidden for one who may not (#3657).
func TestARulesStateNamesTheChildItFiredOnWithinSystemRead(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "system", f.sysID, storage.SystemSlotSpec{Name: "codecs", Quorum: 1, Impact: "none", Holds: "systems"}); err != nil {
		t.Fatal(err)
	}
	child, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: "codec-a", ParentName: strptr("room-101")}, f.all, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.gw.AssignChildSystem(f.ctx, "", "room-101", "codecs", "codec-a", f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: f.all, SystemRead: f.all, Name: "codec-in", FireCriteria: sp(`slot.codecs.member != ""`)})
	f.bind(t, "codec-in", storage.SystemEventRuleBindingSpec{System: "room-101"})
	f.sweep(t)
	for what, c := range map[string]struct {
		read   scope.Set
		hidden int
	}{"every system": {f.all, 0}, "room-101 alone": {self(f.sysID), 1}} {
		st, err := f.gw.SystemEventRuleState(f.ctx, "codec-in", c.read, f.all)
		if err != nil {
			t.Fatal(err)
		}
		if len(st.Firings) != 1 || len(st.Firings[0].Members) != 1 {
			t.Fatalf("the rule's state = %+v, want one firing over one member", st)
		}
		if got := st.Firings[0].MembersHidden; got != c.hidden {
			t.Errorf("to a reader of %s the firing hides %d members, want %d (child %s)", what, got, c.hidden, child.ID)
		}
		if m := st.Firings[0].Members[0]; (m.SystemName == "codec-a" && m.SystemID == child.ID) != (c.hidden == 0) || m.ComponentID != "" {
			t.Errorf("to a reader of %s the firing's member reads %+v", what, m)
		}
	}
}

// A rule evaluated once per slot fires on the slot, not on a member of it, so
// its state names the slot and hides nothing (#3645). A member the reader may
// not read is still counted, and never named.
func TestAPerSlotFiringHidesNoMember(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	a, _ := f.childRoom(t)
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: f.all, SystemRead: f.all, Name: "codec-in", FireCriteria: sp(`slot.codecs.member != ""`), Severity: sp("warning")})
	f.bind(t, "codec-in", storage.SystemEventRuleBindingSpec{System: "room-101"})
	f.downSystem(t, a)
	f.sweep(t)
	state := func(rule string, read scope.Set) *storage.SystemEventRuleLive {
		t.Helper()
		st, err := f.gw.SystemEventRuleState(f.ctx, rule, read, f.all)
		if err != nil {
			t.Fatal(err)
		}
		if len(st.Firings) != 1 || len(st.Firings[0].Members) != 1 || len(st.Open) != 1 || len(st.Open[0].Members) != 1 {
			t.Fatalf("%s's state = %+v, want one firing and one open alarm, each over one slot", rule, st)
		}
		return st
	}
	want := storage.SystemRuleMember{Slot: "codecs"}
	for what, read := range map[string]scope.Set{"every system": f.all, "room-101 alone": self(f.sysID)} {
		st := state("slot-outage", read)
		if k := st.Firings[0]; k.MembersHidden != 0 || k.Members[0] != want {
			t.Errorf("to a reader of %s the per-slot firing reads %+v hiding %d members, want the codecs slot and none hidden", what, k.Members, k.MembersHidden)
		}
		if o := st.Open[0]; o.MembersHidden != 0 || o.Members[0] != want {
			t.Errorf("to a reader of %s its open alarm reads %+v hiding %d members, want the codecs slot and none hidden", what, o.Members, o.MembersHidden)
		}
	}
	st := state("codec-in", self(f.sysID))
	if k := st.Firings[0]; k.MembersHidden != 1 || k.Members[0] != want {
		t.Errorf("a firing on a child the reader may not read shows %+v hiding %d members, want 1 hidden and no name", k.Members, k.MembersHidden)
	}
	if o := st.Open[0]; o.MembersHidden != 1 || o.Members[0] != want {
		t.Errorf("its open alarm shows %+v hiding %d members, want 1 hidden and no name", o.Members, o.MembersHidden)
	}
}

// An assignment that has not committed holds what its slot holds (#3657): a
// declaration switching the slot to the other kind waits for it, then sees
// the member and is refused, so no member is left in a slot for the other
// kind. The assignment is kept open by holding its system's health lock.
func TestAnOpenAssignmentHoldsWhatItsSlotHolds(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		what, slot, to string
		assign         func(f *sysAlarmFixture) error
	}{
		{"a child system", "codecs", "components", func(f *sysAlarmFixture) error {
			return f.gw.AssignChildSystem(f.ctx, "", "room-101", "codecs", "codec-a", f.all, f.all)
		}},
		{"a component", "spare", "systems", func(f *sysAlarmFixture) error {
			return f.gw.AssignSlot(f.ctx, "", "room-101", "spare", "spare-1", f.all, f.all, f.all, f.all)
		}},
	} {
		t.Run(c.what, func(t *testing.T) {
			t.Parallel()
			f := newSysAlarmFixture(t)
			f.childRoom(t)
			if err := f.gw.UnassignChildSystem(f.ctx, "", "room-101", "codecs", "codec-a", f.all, f.all); err != nil {
				t.Fatal(err)
			}
			if _, err := f.gw.SetSystemSlot(f.ctx, "", "system", f.sysID, storage.SystemSlotSpec{Name: "spare", Quorum: 1, Impact: "none"}); err != nil {
				t.Fatal(err)
			}
			f.component(t, "spare-1")
			held := holdSystemHealthLock(t, f, f.sysID)
			assigned, switched := make(chan error, 1), make(chan error, 1)
			go func() { assigned <- c.assign(f) }()
			held.waitFor(1, "the assignment")
			go func() {
				_, err := f.gw.SetSystemSlot(f.ctx, "", "system", f.sysID, storage.SystemSlotSpec{Name: c.slot, Holds: c.to})
				switched <- err
			}()
			held.waitFor(2, "the declaration")
			held.release()
			finish(t, map[string]chan error{"the assignment": assigned})
			if err := <-switched; !errors.Is(err, storage.ErrSlotHoldsChange) {
				wrong := f.rows(t, `select r.name || ' holds ' || r.holds from system_slot r join system_slot_assignment a on a.slot_id = r.id where r.name = $1`, c.slot)
				t.Fatalf("switching a slot %s is being assigned to = %v, want refused; now %v", c.what, err, wrong)
			}
		})
	}
}

// Three levels of systems (#3657): a grandchild's only component dies, so the
// grandchild opens its slot alarm, so the child it fills a slot on does, so
// the top system does. The top system's outage is its own: the component is
// inside it, two systems down. The same outage with an outside power unit as
// its root is not the top system's own: it is impacted, as the two below are.
func TestAnOutageThreeSystemsDownIsTheTopSystemsOwnUnlessItsRootIsOutside(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ what, dies, want string }{
		{"its own component", "box-1", "outage own"},
		{"an outside power unit", "pdu-1", "outage impacted"},
	} {
		t.Run(c.what, func(t *testing.T) {
			t.Parallel()
			f := newSysAlarmFixture(t)
			child, _ := f.childRoom(t)
			if _, err := f.gw.SetSystemSlot(f.ctx, "", "system", child, storage.SystemSlotSpec{Name: "parts", Quorum: 1, Impact: "outage", Holds: "systems"}); err != nil {
				t.Fatal(err)
			}
			grand, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: "part-a", ParentName: strptr("codec-a")}, f.all, f.all, f.all)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.gw.AssignChildSystem(f.ctx, "", "codec-a", "parts", "part-a", f.all, f.all); err != nil {
				t.Fatal(err)
			}
			if _, err := f.gw.SetSystemSlot(f.ctx, "", "system", grand.ID, storage.SystemSlotSpec{Name: "box", Quorum: 1, Impact: "outage"}); err != nil {
				t.Fatal(err)
			}
			f.component(t, "box-1")
			if err := f.gw.AssignSlot(f.ctx, "", "part-a", "box", "box-1", f.all, f.all, f.all, f.all); err != nil {
				t.Fatal(err)
			}
			f.component(t, "pdu-1")
			f.powers(t, "pdu-1", "box-1", 1)
			f.sweep(t)
			root := f.down(t, c.dies)
			if c.dies != "box-1" {
				f.down(t, "box-1")
			}
			for range 4 {
				f.sweep(t) // one level a tick
			}
			for _, s := range []string{"part-a", "codec-a", "room-101"} {
				if got := f.healthOf(t, s); got != c.want {
					t.Errorf("%s = %q, want %q", s, got, c.want)
				}
			}
			if rep := f.healthReport(t, f.all); rep.RootAlarmID != root.ID {
				t.Errorf("room-101's root alarm = %q, want %s's", rep.RootAlarmID, c.dies)
			}
		})
	}
}
