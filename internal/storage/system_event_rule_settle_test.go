package storage_test

import (
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// openIDs is the ids of a system's open rule alarms, in order.
func (f *sysAlarmFixture) openIDs(t *testing.T, system string) string {
	t.Helper()
	return strings.Join(f.rows(t, `select a.id::text || ' ' || a.severity from alarm a join system s on s.id = a.system_id
		where s.name = $1 and a.cleared_at is null and a.system_event_rule_id is not null order by 1`, system), ",")
}

// Editing a system event rule evaluates it again in place, as a component
// event rule's edit does (#3333): an alarm whose condition still holds under
// the new criteria stays open, the same alarm, with no second fire event; a
// level change leaves the open alarm at the level it was raised at; one
// whose condition no longer holds clears, as resolved.
func TestEditingASystemEventRuleEvaluatesAgainInPlace(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	all := scope.Set{All: true}
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: all, Name: "dark", FireCriteria: sp(darkFire), ClearCriteria: sp(darkClear),
		Severity: sp("high"), ClearEventType: sp("rule-cleared")})
	f.bind(t, "dark", storage.SystemEventRuleBindingSpec{Standard: "classroom-std"})
	f.report(t, f.projectorN, "signal-state", "absent")
	f.sweep(t)
	raised := f.openIDs(t, "room-101")
	if raised == "" {
		t.Fatal("the rule raised nothing")
	}
	edit := func(spec storage.SystemEventRuleSpec) {
		t.Helper()
		spec.ComponentRead = all
		if _, err := f.gw.UpdateSystemEventRule(f.ctx, "", "dark", spec, f.all); err != nil {
			t.Fatal(err)
		}
	}
	edit(storage.SystemEventRuleSpec{FireCriteria: sp(`slot.projection["signal-state"] != "present"`)})
	if got := f.openIDs(t, "room-101"); got != raised {
		t.Fatalf("after a criteria edit that still holds, open = %q, want %q kept", got, raised)
	}
	f.sweep(t)
	if got := f.openIDs(t, "room-101"); got != raised {
		t.Fatalf("evaluated again under the new criteria, open = %q, want %q kept", got, raised)
	}
	edit(storage.SystemEventRuleSpec{Severity: sp("warning")})
	f.sweep(t)
	if got := f.openIDs(t, "room-101"); got != raised {
		t.Fatalf("after a level change, open = %q, want %q kept at the level it was raised at", got, raised)
	}
	if got := strings.Join(f.ruleEvents(t, "room-101"), ","); got != "rule-fired +alarm" {
		t.Fatalf("events = %s, want the one fire edge", got)
	}
	edit(storage.SystemEventRuleSpec{FireCriteria: sp(`slot.projection["signal-state"] == "flicker"`), ClearCriteria: sp(darkFire)})
	f.sweep(t)
	if got := f.openIDs(t, "room-101"); got != "" {
		t.Fatalf("after an edit whose condition no longer holds, open = %q, want it cleared", got)
	}
	if r := clearReason(t, f.ctx, f.dsn, strings.Fields(raised)[0]); r != storage.ClearReasonResolved {
		t.Fatalf("clear reason = %q, want resolved", r)
	}
}

// A severity turned off resolves the open alarm and keeps the firing; turned
// back on, the firing opens its alarm again; neither writes an edge, as on
// the component tier.
func TestASystemEventRuleSeverityTurnedOffAndOnCarriesToItsFirings(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	all := scope.Set{All: true}
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: all, Name: "dark", FireCriteria: sp(darkFire), ClearCriteria: sp(darkClear),
		Severity: sp("high"), ClearEventType: sp("rule-cleared")})
	f.bind(t, "dark", storage.SystemEventRuleBindingSpec{Standard: "classroom-std"})
	f.report(t, f.projectorN, "signal-state", "absent")
	f.sweep(t)
	for _, c := range []struct{ severity, want string }{{"", ""}, {"high", "dark high"}} {
		if _, err := f.gw.UpdateSystemEventRule(f.ctx, "", "dark", storage.SystemEventRuleSpec{ComponentRead: all, Severity: sp(c.severity)}, f.all); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(f.openOn(t, "room-101"), ","); got != c.want {
			t.Fatalf("severity %q: open = %q, want %q", c.severity, got, c.want)
		}
		f.sweep(t)
		if got := strings.Join(f.openOn(t, "room-101"), ","); got != c.want {
			t.Fatalf("severity %q, evaluated again: open = %q, want %q", c.severity, got, c.want)
		}
	}
	if got := strings.Join(f.ruleEvents(t, "room-101"), ","); got != "rule-fired +alarm" {
		t.Fatalf("events = %s, want the one fire edge", got)
	}
}

// A binding override's edit settles the same way: an override of the
// criteria that still holds keeps the alarm open.
func TestEditingASystemBindingOverrideEvaluatesAgainInPlace(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	all := scope.Set{All: true}
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: all, Name: "dark", FireCriteria: sp(darkFire), ClearCriteria: sp(darkClear), Severity: sp("high")})
	f.bind(t, "dark", storage.SystemEventRuleBindingSpec{Standard: "classroom-std"})
	f.report(t, f.projectorN, "signal-state", "absent")
	f.sweep(t)
	raised := f.openIDs(t, "room-101")
	f.bind(t, "dark", storage.SystemEventRuleBindingSpec{System: "room-101", Overrides: storage.SystemEventRuleOverrides{
		FireCriteria: sp(`slot.projection["signal-state"] != "present"`)}})
	f.sweep(t)
	if got := f.openIDs(t, "room-101"); got != raised || raised == "" {
		t.Fatalf("after an override that still holds, open = %q, want %q kept", got, raised)
	}
	if got := strings.Join(f.ruleEvents(t, "room-101"), ","); got != "rule-fired +alarm" {
		t.Fatalf("events = %s, want the one fire edge", got)
	}
}

// An edit that changes the slots a rule reads changes who each firing is
// about, so it ends what the rule held there as the rule's (reason rule), in
// the edit, the way a rule edit ended them before #3333: never as a member
// leaving its slot on the next sweep.
func TestAnEditThatChangesTheSlotsARuleReadsEndsItsFiringsAsTheRules(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	all := scope.Set{All: true}
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "audio", AcceptedTypes: []string{"projector"}}); err != nil {
		t.Fatal(err)
	}
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: all, Name: "dark", FireCriteria: sp(darkFire), ClearCriteria: sp(darkClear), Severity: sp("high")})
	f.bind(t, "dark", storage.SystemEventRuleBindingSpec{Standard: "classroom-std"})
	f.report(t, f.projectorN, "signal-state", "absent")
	f.sweep(t)
	raised := f.openIDs(t, "room-101")
	if raised == "" {
		t.Fatal("the rule raised nothing")
	}
	if _, err := f.gw.UpdateSystemEventRule(f.ctx, "", "dark", storage.SystemEventRuleSpec{ComponentRead: all,
		FireCriteria: sp(darkFire + ` && slot.audio["signal-state"] == "absent"`)}, f.all); err != nil {
		t.Fatal(err)
	}
	if got := f.openIDs(t, "room-101"); got != "" {
		t.Fatalf("after an edit reading another slot, open = %q, want it ended in the edit", got)
	}
	if r := clearReason(t, f.ctx, f.dsn, strings.Fields(raised)[0]); r != storage.ClearReasonRule {
		t.Fatalf("clear reason = %q, want rule", r)
	}
}

// An edit that turns a severity on and makes the condition false evaluates
// first, as the component tier's does: the firing the new criteria no longer
// hold ends, and no alarm is raised for it (#3333 review).
func TestAnEditTurningSeverityOnEvaluatesBeforeItRaises(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	all := scope.Set{All: true}
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: all, Name: "dark", FireCriteria: sp(darkFire), ClearCriteria: sp(darkClear),
		ClearEventType: sp("rule-cleared")})
	f.bind(t, "dark", storage.SystemEventRuleBindingSpec{Standard: "classroom-std"})
	f.report(t, f.projectorN, "signal-state", "absent")
	f.sweep(t)
	if got := strings.Join(f.ruleEvents(t, "room-101"), ","); got != "rule-fired" {
		t.Fatalf("events = %s, want the fire edge with no alarm", got)
	}
	if _, err := f.gw.UpdateSystemEventRule(f.ctx, "", "dark", storage.SystemEventRuleSpec{ComponentRead: all, Severity: sp("high"),
		FireCriteria: sp(`slot.projection["signal-state"] == "flicker"`), ClearCriteria: sp(darkFire)}, f.all); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	if n := f.rows(t, `select a.id::text from alarm a join system s on s.id = a.system_id where s.name = 'room-101' and a.system_event_rule_id is not null`); len(n) != 0 {
		t.Fatalf("the edit raised %d alarms for a firing its criteria no longer hold", len(n))
	}
	if got := strings.Join(f.ruleEvents(t, "room-101"), ","); got != "rule-fired,rule-cleared" {
		t.Fatalf("events = %s, want the fire edge and its clear", got)
	}
}
