package storage_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// secondRoom adds a second standard, lecture-std, declaring a projection
// slot, and a system on it, room-202, with its own projector proj-9.
func (f *sysAlarmFixture) secondRoom(t *testing.T) {
	t.Helper()
	if err := f.gw.UpsertStandard(f.ctx, storage.Standard{Name: "lecture-std", Label: "Lecture"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "lecture-std", storage.SystemSlotSpec{
		Name: "projection", Quorum: 1, AcceptedTypes: []string{"projector"}, Impact: "outage", ExpectedInput: "hdmi1"}); err != nil {
		t.Fatal(err)
	}
	std := "lecture-std"
	if _, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: "room-202", StandardID: &std, LocationName: strptr("hq")}, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	prod := storagetest.MintProduct(t, f.ctx, f.gw, "projector").Name
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "proj-9", ProductName: &prod}, f.all, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.AssignSlot(f.ctx, "", "room-202", "projection", "proj-9", f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
}

// openOn is the system's open alarms raised by a rule, by rule name.
func (f *sysAlarmFixture) openOn(t *testing.T, system string) []string {
	t.Helper()
	return f.rows(t, `select r.name || ' ' || a.severity from alarm a join system_event_rule r on r.id = a.system_event_rule_id
		join system s on s.id = a.system_id where s.name = $1 and a.cleared_at is null order by 1`, system)
}

// ruleEvents is the events rules wrote owned by a system, oldest first: the
// event type, and whether it names an alarm.
func (f *sysAlarmFixture) ruleEvents(t *testing.T, system string) []string {
	t.Helper()
	return f.rows(t, `select t.name || case when e.alarm_id is null then '' else ' +alarm' end
		from event e join event_type t on t.id = e.event_type_id join system s on s.id = e.system_id
		where e.owner_kind = 'system' and s.name = $1 and e.source = 'rule' order by e.id`, system)
}

func (f *sysAlarmFixture) rows(t *testing.T, sql string, args ...any) []string {
	t.Helper()
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	rows, err := conn.Query(f.ctx, sql, args...)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *sysAlarmFixture) bind(t *testing.T, rule string, spec storage.SystemEventRuleBindingSpec) *storage.SystemEventRuleBinding {
	t.Helper()
	b, err := f.gw.CreateSystemEventRuleBinding(f.ctx, "", rule, spec, f.all, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (f *sysAlarmFixture) catalogRule(t *testing.T, spec storage.SystemEventRuleSpec) {
	t.Helper()
	if spec.FireEventType == nil {
		spec.FireEventType = sp("rule-fired")
	}
	if _, err := f.gw.CreateSystemEventRule(f.ctx, "", spec, f.all); err != nil {
		t.Fatal(err)
	}
}

const darkFire, darkClear = `slot.projection["signal-state"] == "absent"`, `slot.projection["signal-state"] == "present"`

// One system rule bound to two standards evaluates on both standards'
// systems, written once (#3253 acceptance).
func TestARuleBoundToTwoStandardsEvaluatesOnBoth(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.secondRoom(t)
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "dark", FireCriteria: sp(darkFire), ClearCriteria: sp(darkClear), Severity: sp("high")})
	f.bind(t, "dark", storage.SystemEventRuleBindingSpec{Standard: "classroom-std"})
	f.bind(t, "dark", storage.SystemEventRuleBindingSpec{Standard: "lecture-std"})
	f.report(t, f.projectorN, "signal-state", "absent")
	f.report(t, "proj-9", "signal-state", "absent")
	f.sweep(t)
	if a, b := f.openOn(t, "room-101"), f.openOn(t, "room-202"); len(a) != 1 || len(b) != 1 {
		t.Fatalf("room-101 holds %v and room-202 %v, want one dark alarm on each", a, b)
	}
}

// Binding to a standard that lacks a slot the rule reads is refused, naming
// the slot (#3253 acceptance); so is a system binding on such a system.
func TestBindingToAStandardMissingASlotIsRefusedNamingIt(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.secondRoom(t)
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "routing", FireCriteria: sp(routingFire), ClearCriteria: sp(routingClear)})
	for what, spec := range map[string]storage.SystemEventRuleBindingSpec{
		"the standard": {Standard: "lecture-std"},
		"a system":     {System: "room-202"},
	} {
		_, err := f.gw.CreateSystemEventRuleBinding(f.ctx, "", "routing", spec, f.all, f.all, f.all)
		if !errors.Is(err, storage.ErrSystemEventRuleBindingUnfit) || !strings.Contains(err.Error(), `"control-system"`) {
			t.Errorf("binding to %s = %v, want unfit naming control-system", what, err)
		}
	}
	if _, err := f.gw.CreateSystemEventRuleBinding(f.ctx, "", "routing", storage.SystemEventRuleBindingSpec{Standard: "classroom-std"}, f.all, f.all, f.all); err != nil {
		t.Fatalf("binding to a standard declaring both slots = %v", err)
	}
}

// With no severity a rule writes its events alone, owned by the system; with
// one it opens the system's alarm too, its events naming it (#3253
// acceptance).
func TestARuleWithNoSeverityWritesEventsOnly(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "dark", FireCriteria: sp(darkFire), ClearCriteria: sp(darkClear), ClearEventType: sp("rule-cleared")})
	f.bind(t, "dark", storage.SystemEventRuleBindingSpec{Standard: "classroom-std"})
	f.report(t, f.projectorN, "signal-state", "absent")
	f.sweep(t)
	if got := f.openOn(t, "room-101"); len(got) != 0 {
		t.Fatalf("a rule with no severity opened %v", got)
	}
	f.report(t, f.projectorN, "signal-state", "present")
	f.sweep(t)
	if got := strings.Join(f.ruleEvents(t, "room-101"), ","); got != "rule-fired,rule-cleared" {
		t.Fatalf("events = %s, want rule-fired then rule-cleared", got)
	}
	if _, err := f.gw.UpdateSystemEventRule(f.ctx, "", "dark", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Severity: sp("high")}, f.all); err != nil {
		t.Fatal(err)
	}
	f.report(t, f.projectorN, "signal-state", "absent")
	f.sweep(t)
	if got := f.openOn(t, "room-101"); len(got) != 1 {
		t.Fatalf("with a severity, open = %v, want the dark alarm", got)
	}
	f.report(t, f.projectorN, "signal-state", "present")
	f.sweep(t)
	if got := strings.Join(f.ruleEvents(t, "room-101"), ","); got != "rule-fired,rule-cleared,rule-fired +alarm,rule-cleared +alarm" {
		t.Fatalf("events = %s, want the second pair naming the alarm", got)
	}
}

// A system's own binding overrides its standard's, field by field, on that
// system alone, and a system reached through both evaluates once and raises
// one alarm; disabling it there ends what it held there.
func TestASystemBindingOverridesItsStandardsOnThatSystemAlone(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.secondRoom(t)
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "dark", FireCriteria: sp(darkFire), ClearCriteria: sp(darkClear), Severity: sp("high")})
	f.bind(t, "dark", storage.SystemEventRuleBindingSpec{Standard: "classroom-std"})
	f.bind(t, "dark", storage.SystemEventRuleBindingSpec{Standard: "lecture-std"})
	b := f.bind(t, "dark", storage.SystemEventRuleBindingSpec{System: "room-101", Overrides: storage.SystemEventRuleOverrides{Severity: sp("warning")}})
	f.report(t, f.projectorN, "signal-state", "absent")
	f.report(t, "proj-9", "signal-state", "absent")
	f.sweep(t)
	if a, c := strings.Join(f.openOn(t, "room-101"), ","), strings.Join(f.openOn(t, "room-202"), ","); a != "dark warning" || c != "dark high" {
		t.Fatalf("room-101 holds %q and room-202 %q, want dark at warning on room-101 alone", a, c)
	}
	eff, err := local(f.gw.EffectiveSystemEventRulesForSystem(f.ctx, "room-101", f.all))
	if err != nil || len(eff) != 1 || eff[0].Fields["severity"] != (storage.EffectiveField{From: "system", BindingID: b.ID}) ||
		eff[0].Fields["fire_criteria"].From != "rule" || strings.Join(eff[0].BoundVia, ",") != "standard,system" {
		t.Fatalf("room-101's effective rules = %+v, %v", eff, err)
	}
	off := false
	if _, err := f.gw.UpdateSystemEventRuleBinding(f.ctx, "", "dark", "system:room-101",
		storage.SystemEventRuleBindingPatch{Enabled: storage.PatchField[bool]{Set: true, Value: &off}}, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if a, c := f.openOn(t, "room-101"), f.openOn(t, "room-202"); len(a) != 0 || len(c) != 1 {
		t.Fatalf("disabled on room-101: it holds %v and room-202 %v, want room-101's ended and room-202's kept", a, c)
	}
	f.sweep(t)
	if a := f.openOn(t, "room-101"); len(a) != 0 {
		t.Fatalf("a rule disabled on room-101 raised there again: %v", a)
	}
}

// A standard binding reaches systems past any one scope, so it takes an
// all-scope grant; a system binding takes the caller's update scope on the
// system.
func TestBindingWritesHoldTheirScope(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "dark", FireCriteria: sp(darkFire)})
	none := scope.Set{}
	if _, err := f.gw.CreateSystemEventRuleBinding(f.ctx, "", "dark", storage.SystemEventRuleBindingSpec{Standard: "classroom-std"}, f.all, none, f.all); !errors.Is(err, storage.ErrSystemEventRuleForbidden) {
		t.Errorf("a standard binding without an all-scope grant = %v, want forbidden", err)
	}
	if _, err := f.gw.CreateSystemEventRuleBinding(f.ctx, "", "dark", storage.SystemEventRuleBindingSpec{System: "room-101"}, f.all, none, f.all); !errors.Is(err, storage.ErrSystemForbidden) {
		t.Errorf("a system binding outside update scope = %v, want forbidden", err)
	}
	if _, err := f.gw.CreateSystemEventRuleBinding(f.ctx, "", "dark", storage.SystemEventRuleBindingSpec{System: "room-101"}, none, none, f.all); !errors.Is(err, storage.ErrSystemNotFound) {
		t.Errorf("a system binding outside read scope = %v, want not found", err)
	}
	f.bind(t, "dark", storage.SystemEventRuleBindingSpec{System: "room-101"})
	if bs, err := f.gw.ListSystemEventRuleBindings(f.ctx, "dark", none); err != nil || len(bs) != 0 {
		t.Errorf("a reader outside the system lists %+v (%v), want its binding withheld", bs, err)
	}
	if err := f.gw.DeleteSystemEventRuleBinding(f.ctx, "", "dark", "system:room-101", f.all, none); !errors.Is(err, storage.ErrSystemForbidden) {
		t.Errorf("an unbind outside update scope = %v, want forbidden", err)
	}
}

// A rule edit is held to its bindings: criteria reading a slot a bound
// standard does not declare are refused, naming the binding; an official
// rule is never edited, though its bindings take overrides.
func TestARuleEditIsHeldToItsBindings(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.secondRoom(t)
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "dark", FireCriteria: sp(darkFire)})
	f.bind(t, "dark", storage.SystemEventRuleBindingSpec{Standard: "lecture-std"})
	_, err := f.gw.UpdateSystemEventRule(f.ctx, "", "dark", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, FireCriteria: sp(routingFire)}, f.all)
	if !errors.Is(err, storage.ErrSystemEventRuleInvalid) || !strings.Contains(err.Error(), "standard lecture-std") {
		t.Fatalf("an edit reading a slot lecture-std lacks = %v, want refused naming the binding", err)
	}
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	if _, err := conn.Exec(f.ctx, `update system_event_rule set namespace = 'builtin', official = true where name = 'dark'`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.UpdateSystemEventRule(f.ctx, "", "dark", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Label: sp("x")}, f.all); !errors.Is(err, storage.ErrSystemEventRuleOfficial) {
		t.Fatalf("an edit of an official rule = %v, want refused", err)
	}
	if _, err := f.gw.UpdateSystemEventRuleBinding(f.ctx, "", "dark", "standard:lecture-std",
		storage.SystemEventRuleBindingPatch{Severity: storage.PatchField[string]{Set: true, Value: sp("high")}}, f.all, f.all, f.all); err != nil {
		t.Fatalf("an override on an official rule's binding = %v, want it taken", err)
	}
}

// A binding write and a system's standard change serialize on the rows the
// binding's reach turns on (#3253, the lesson of #3252's review): a standard
// binding takes its standard's row FOR UPDATE before it reads the systems
// built to it, a system moving standards holds its old and new standards'
// rows FOR SHARE, and a system binding takes its system's row. Without it a
// system moving onto a standard as its binding lands is marked by neither.
func TestABindingWriteAndAStandardChangeSerializeOnTheirRows(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.secondRoom(t)
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "dark", FireCriteria: sp(darkFire)})
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	std := "classroom-std"
	if !waitsOn(t, conn, `select 1 from standard where name = 'lecture-std' for update`, nil, func() error {
		_, err := f.gw.UpdateSystem(f.ctx, "", "room-202", storage.SystemPatch{StandardID: &std}, f.all, f.all)
		return err
	}) {
		t.Error("a system moving off a standard did not wait for a write holding the standard")
	}
	std = "lecture-std"
	if !waitsOn(t, conn, `select 1 from standard where name = 'lecture-std' for update`, nil, func() error {
		_, err := f.gw.UpdateSystem(f.ctx, "", "room-202", storage.SystemPatch{StandardID: &std}, f.all, f.all)
		return err
	}) {
		t.Error("a system moving onto a standard did not wait for a write holding the standard")
	}
	if !waitsOn(t, conn, `select 1 from standard where name = 'lecture-std' for share`, nil, func() error {
		_, err := f.gw.CreateSystemEventRuleBinding(f.ctx, "", "dark", storage.SystemEventRuleBindingSpec{Standard: "lecture-std"}, f.all, f.all, f.all)
		return err
	}) {
		t.Error("a standard binding did not wait for a system move holding its standard")
	}
	if !waitsOn(t, conn, `select 1 from system where name = 'room-202' for no key update`, nil, func() error {
		_, err := f.gw.CreateSystemEventRuleBinding(f.ctx, "", "dark", storage.SystemEventRuleBindingSpec{System: "room-202"}, f.all, f.all, f.all)
		return err
	}) {
		t.Error("a system binding did not wait for a write holding its system")
	}
}

// A firing the upgrade recorded from an alarm open before rules wrote events
// ends with no clear event: its episode has no fire event to close (#3253
// review).
func TestAFiringFromAnUpgradedAlarmClearsWithNoEvent(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "dark", FireCriteria: sp(darkFire), ClearCriteria: sp(darkClear),
		Severity: sp("high"), ClearEventType: sp("rule-cleared")})
	f.bind(t, "dark", storage.SystemEventRuleBindingSpec{Standard: "classroom-std"})
	f.report(t, f.projectorN, "signal-state", "absent")
	f.sweep(t)
	// As the upgrade leaves it: the alarm and its firing, no fire event.
	f.rows(t, `with u as (update system_event_rule_firing set from_alarm = true returning 1),
		d as (delete from event where system_id = $1::uuid and source = 'rule' returning 1)
		select 'x' from u, d`, f.sysID)
	f.report(t, f.projectorN, "signal-state", "present")
	f.sweep(t)
	if got := f.openOn(t, "room-101"); len(got) != 0 {
		t.Fatalf("open = %v, want the alarm resolved", got)
	}
	if got := f.ruleEvents(t, "room-101"); len(got) != 0 {
		t.Fatalf("events = %v, want no clear event for a firing the upgrade recorded", got)
	}
}

// An overriding criteria is an evaluation over members' keys, so writing one
// is reading them (#3256 review, one guard with calc's reduce): on a standard
// binding it reaches every member of every system built to the standard, so
// it takes an all-scope component read; on a system binding a component read
// over the members of the slots it reads, and no others.
func TestAnOverridingCriteriaIsHeldToTheMembersItReads(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "dark", FireCriteria: sp(darkFire)})
	conn := connectDSN(t, f.dsn)
	projector := self(f.projector)
	core := self(scalar(t, conn, `select id::text from component where name = 'core-1'`))
	over := storage.SystemEventRuleOverrides{FireCriteria: sp(`slot.projection["signal-state"] == "unknown"`)}
	if _, err := f.gw.CreateSystemEventRuleBinding(f.ctx, "", "dark", storage.SystemEventRuleBindingSpec{Standard: "classroom-std", Overrides: over},
		f.all, f.all, projector); !errors.Is(err, storage.ErrSystemEventRuleCriteriaForbidden) {
		t.Errorf("a standard binding's criteria with a scoped component read = %v, want forbidden", err)
	}
	if _, err := f.gw.CreateSystemEventRuleBinding(f.ctx, "", "dark", storage.SystemEventRuleBindingSpec{System: "room-101", Overrides: over},
		f.all, f.all, core); !errors.Is(err, storage.ErrSystemEventRuleCriteriaForbidden) {
		t.Errorf("a system binding's criteria over a slot the caller does not read = %v, want forbidden", err)
	}
	if _, err := f.gw.CreateSystemEventRuleBinding(f.ctx, "", "dark", storage.SystemEventRuleBindingSpec{System: "room-101", Overrides: over},
		f.all, f.all, projector); err != nil {
		t.Errorf("a system binding's criteria over the one slot the caller reads = %v, want allowed", err)
	}
	if _, err := f.gw.CreateSystemEventRuleBinding(f.ctx, "", "dark", storage.SystemEventRuleBindingSpec{Standard: "classroom-std", Overrides: over},
		f.all, f.all, f.all); err != nil {
		t.Errorf("a standard binding's criteria with an all-scope component read = %v, want allowed", err)
	}
}
