package storage_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/expression"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

const (
	noPictureFire  = `slot.projection["power-state"] == "on" && slot.projection["video-input"] == slot.projection.expected_input && slot.projection["signal-state"] == "absent"`
	noPictureClear = `slot.projection["signal-state"] == "present" || slot.projection["video-input"] != slot.projection.expected_input`
	routingFire    = `slot["control-system"]["selected-source"][slot.projection.route_instance] != slot.projection["video-input"]`
	routingClear   = `slot["control-system"]["selected-source"][slot.projection.route_instance] == slot.projection["video-input"]`
)

func sp(s string) *string { return &s }

// newRuleFixture is the classroom fixture with its standard's projection slot
// expecting hdmi1, a control-system slot staffed by a processor, and the
// projector fed by the processor's out1.
func newRuleFixture(t *testing.T) *sysAlarmFixture {
	t.Helper()
	f := newSysAlarmFixture(t)
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "projection", ExpectedInput: "hdmi1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{
		Name: "control-system", Quorum: 1, AcceptedTypes: []string{"control-processor"}, Impact: "outage"}); err != nil {
		t.Fatal(err)
	}
	prod := storagetest.MintProduct(t, f.ctx, f.gw, "control-processor").Name
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "core-1", ProductName: &prod}, f.all, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.AssignSlot(f.ctx, "", "room-101", "control-system", "core-1", f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.SetAssignmentRoute(f.ctx, "", "room-101", "projection", f.projectorN, "out1", f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	return f
}

// report lands property readings on a component, now.
func (f *sysAlarmFixture) report(t *testing.T, comp string, kv ...string) {
	t.Helper()
	var evs []storage.PropertySampleWrite
	for i := 0; i < len(kv); i += 2 {
		key, inst, _ := strings.Cut(kv[i], "#")
		evs = append(evs, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: comp, Key: key, Instance: inst, Value: kv[i+1], TS: time.Now().UTC()})
	}
	if err := insertProperties(f.ctx, f.gw, evs); err != nil {
		t.Fatal(err)
	}
}

// A system event rule is a catalog entry (#3253): its criteria compiled at
// save against the slots they name and the catalog, an unknown key refused
// naming the field, line and column, the saved rule recording the slots and
// keys it reads. It evaluates nowhere until bound; bound to a standard, the
// standard's effective rules list it.
func TestASystemEventRuleIsACatalogEntryBoundToAStandard(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	r, err := f.gw.CreateSystemEventRule(f.ctx, "", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "no-picture",
		FireCriteria: sp(noPictureFire), ClearCriteria: sp(noPictureClear), Severity: sp("high"), FireEventType: sp("rule-fired")}, f.all)
	if err != nil {
		t.Fatal(err)
	}
	var reads []string
	for _, x := range r.Reads {
		reads = append(reads, x.Slot+"/"+x.Key)
	}
	if strings.Join(reads, " ") != "projection/power-state projection/signal-state projection/video-input" || strings.Join(r.Slots, ",") != "projection" ||
		r.Namespace != storage.NamespaceLocal {
		t.Fatalf("reads = %v, slots = %v, namespace %s", reads, r.Slots, r.Namespace)
	}
	_, err = f.gw.CreateSystemEventRule(f.ctx, "", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "typo", FireEventType: sp("rule-fired"),
		FireCriteria: sp("slot.projection[\"power-state\"] == \"on\" &&\n  slot.projection[\"signal_state\"] == \"absent\""), Severity: sp("high")}, f.all)
	var ce *rules.CriteriaError
	var ee *expression.Error
	if !errors.Is(err, storage.ErrSystemEventRuleInvalid) || !errors.As(err, &ce) || !errors.As(err, &ee) || ce.Field != "fire_criteria" || ee.Line != 2 || ee.Column != 19 {
		t.Fatalf("a snake_case key = %v (%+v), want refused at fire_criteria line 2 column 19", err, ee)
	}
	if _, err := f.gw.CreateSystemEventRule(f.ctx, "", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "no-picture", FireEventType: sp("rule-fired"),
		FireCriteria: sp(noPictureFire)}, f.all); !errors.Is(err, storage.ErrSystemEventRuleExists) {
		t.Fatalf("a second rule of the same name = %v, want exists", err)
	}
	if _, err := f.gw.CreateSystemEventRule(f.ctx, "", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "unsaid", FireCriteria: sp(noPictureFire)}, f.all); !errors.Is(err, storage.ErrSystemEventRuleInvalid) {
		t.Fatalf("a rule naming no fire event type = %v, want invalid", err)
	}
	if _, err := f.gw.CreateSystemEventRule(f.ctx, "", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "scoped", FireEventType: sp("rule-fired"),
		FireCriteria: sp(noPictureFire)}, scope.Set{}); !errors.Is(err, storage.ErrSystemEventRuleForbidden) {
		t.Fatalf("a rule written without an all-scope grant = %v, want forbidden", err)
	}
	if got, err := local(f.gw.EffectiveSystemEventRulesForStandard(f.ctx, "classroom-std")); err != nil || len(got) != 0 {
		t.Fatalf("an unbound rule reads on the standard: %+v, %v", got, err)
	}
	if _, err := f.gw.CreateSystemEventRuleBinding(f.ctx, "", "no-picture", storage.SystemEventRuleBindingSpec{Standard: "classroom-std"}, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	got, err := local(f.gw.EffectiveSystemEventRulesForStandard(f.ctx, "classroom-std"))
	if err != nil || len(got) != 1 || got[0].Rule.ClearCriteria != noPictureClear || got[0].Fields["severity"].From != "rule" || got[0].BoundVia[0] != "standard" {
		t.Fatalf("effective rules = %+v, %v", got, err)
	}
}

// A preview evaluates a rule against a system as it reads now, writing
// nothing, naming a member only within the reader's component read.
func TestASystemEventRuleIsPreviewedAgainstASystem(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.report(t, f.projectorN, "power-state", "on", "video-input", "hdmi3", "signal-state", "present")
	f.report(t, "core-1", "selected-source#out1", "hdmi1", "selected-source#out2", "hdmi1")
	if _, err := f.gw.CreateSystemEventRule(f.ctx, "", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "routing", FireEventType: sp("rule-fired"),
		FireCriteria: sp(`slot.projection["video-input"] == "never"`)}, f.all); err != nil {
		t.Fatal(err)
	}
	draft := storage.SystemEventRulePreviewSpec{Name: "routing", System: "room-101", FireCriteria: sp(routingFire), ClearCriteria: sp(routingClear)}
	set, err := f.gw.PreviewSystemEventRule(f.ctx, draft, f.all, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	if set.Rule != "routing" || len(set.Owners) != 1 || set.OwnersTotal != 1 || set.OwnersJudged != 1 {
		t.Fatalf("preview at room-101 = %+v, want the one system", set)
	}
	pv := set.Owners[0]
	if pv.System != "room-101" || pv.Bound || len(pv.Fills) != 1 || pv.Fills[0].Would != "fire" {
		t.Fatalf("preview = %+v, want one unbound fill that would fire", pv)
	}
	b := pv.Fills[0]
	if b.Slots[0].Slot != "control-system" || b.Slots[0].Instances["selected-source"]["out1"] != "hdmi1" || b.Slots[1].Values["video-input"] != "hdmi3" {
		t.Fatalf("preview readings = %+v", b.Slots)
	}
	hidden, err := f.gw.PreviewSystemEventRule(f.ctx, draft, f.all, scope.Set{}, f.all)
	if err != nil {
		t.Fatal(err)
	}
	if s := hidden.Owners[0].Fills[0].Slots[1]; s.Component != "" || s.Values != nil {
		t.Fatalf("a member outside component read reads %+v, want unnamed and its values withheld", s)
	}
	if _, err := f.gw.PreviewSystemEventRule(f.ctx, draft, scope.Set{}, f.all, f.all); !errors.Is(err, storage.ErrSystemEventRuleInvalid) {
		t.Fatalf("a preview outside system read = %v, want the invalid point a missing one is (#3333)", err)
	}
	// With no point it judges where the rule is bound: nowhere yet (#3329).
	draft.System = ""
	if nowhere, err := f.gw.PreviewSystemEventRule(f.ctx, draft, f.all, f.all, f.all); err != nil || nowhere.OwnersTotal != 0 {
		t.Fatalf("an unbound rule's preview by its bindings = %+v (%v), want no system", nowhere, err)
	}
	// Nothing was raised.
	if rep := f.healthReport(t, f.all); len(rep.Alarms) != 0 {
		t.Fatalf("a preview raised %+v", rep.Alarms)
	}
}

// A rule a slot withdrawal broke on a standard reads, on the standard, why it
// does not compile there, and can be disabled; only a changed criteria is
// compiled again (review of #3205).
func TestARuleBrokenByASlotWithdrawalCanBeDisabled(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	if _, err := createBoundRule(f.ctx, f.gw, "classroom-std", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "routing",
		FireCriteria: sp(routingFire), ClearCriteria: sp(routingClear), Severity: sp("high")}); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.UnassignSlot(f.ctx, "", "room-101", "control-system", "core-1", f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.DeleteSystemSlot(f.ctx, "", "standard", "classroom-std", "control-system"); err != nil {
		t.Fatal(err)
	}
	got, err := local(f.gw.EffectiveSystemEventRulesForStandard(f.ctx, "classroom-std"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Rule.CriteriaError == nil || !strings.Contains(got[0].Rule.CriteriaError.Message, "control-system") {
		t.Fatalf("a broken rule reads %+v, want a compile error naming the withdrawn slot", got)
	}
	off := false
	if _, err := f.gw.UpdateSystemEventRule(f.ctx, "", "routing", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Enabled: &off}, f.all); err != nil {
		t.Fatalf("disabling a broken rule = %v, want it disabled", err)
	}
}

// An alarm moves health, so a rule reading it could feed back through its own
// alarm: a system event rule refuses a slot read of health at save and at
// preview (#3593), with the calc rules' reason.
func TestASystemEventRuleRefusesHealthAsAnInput(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	const reads = `slot.projection["health"] == "critical"`
	_, err := f.gw.CreateSystemEventRule(f.ctx, "", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "health-loop",
		FireEventType: sp("rule-fired"), FireCriteria: sp(reads)}, f.all)
	if !errors.Is(err, storage.ErrSystemEventRuleInvalid) || !strings.Contains(err.Error(), "health may not be an input") ||
		!strings.Contains(err.Error(), "computed from alarms") {
		t.Fatalf("save err = %v, want the health refusal", err)
	}
	_, err = f.gw.PreviewSystemEventRule(f.ctx, storage.SystemEventRulePreviewSpec{System: "room-101", FireCriteria: sp(reads)}, f.all, f.all, f.all)
	if !errors.Is(err, storage.ErrSystemEventRuleInvalid) || !strings.Contains(err.Error(), "health may not be an input") {
		t.Fatalf("preview err = %v, want the health refusal", err)
	}
}
