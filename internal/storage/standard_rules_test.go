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

// A standard declares rules over its slots, compiled at save against what the
// standard declares (#3205): an unknown slot or key is refused naming the
// field, line and column, and the saved rule records the keys it reads.
func TestAStandardDeclaresRulesOverItsSlots(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	r, err := f.gw.CreateStandardRule(f.ctx, "", "classroom-std", storage.StandardRuleSpec{Name: "no-picture",
		FireCriteria: sp(noPictureFire), ClearCriteria: sp(noPictureClear), Severity: sp("high")})
	if err != nil {
		t.Fatal(err)
	}
	var reads []string
	for _, x := range r.Reads {
		reads = append(reads, x.Slot+"/"+x.Key)
	}
	if strings.Join(reads, " ") != "projection/power-state projection/signal-state projection/video-input" {
		t.Fatalf("reads = %v", reads)
	}
	_, err = f.gw.CreateStandardRule(f.ctx, "", "classroom-std", storage.StandardRuleSpec{Name: "typo",
		FireCriteria: sp("slot.projection[\"power-state\"] == \"on\" &&\n  slot.projection[\"signal_state\"] == \"absent\""), Severity: sp("high")})
	var ce *rules.CriteriaError
	var ee *expression.Error
	if !errors.Is(err, storage.ErrStandardRuleInvalid) || !errors.As(err, &ce) || !errors.As(err, &ee) || ce.Field != "fire_criteria" || ee.Line != 2 || ee.Column != 19 {
		t.Fatalf("a snake_case key = %v (%+v), want refused at fire_criteria line 2 column 19", err, ee)
	}
	if _, err := f.gw.CreateStandardRule(f.ctx, "", "classroom-std", storage.StandardRuleSpec{Name: "no-picture",
		FireCriteria: sp(noPictureFire), Severity: sp("high")}); !errors.Is(err, storage.ErrStandardRuleExists) {
		t.Fatalf("a second rule of the same name = %v, want exists", err)
	}
	got, err := f.gw.ListStandardRules(f.ctx, "classroom-std")
	if err != nil || len(got) != 1 || got[0].ClearCriteria != noPictureClear {
		t.Fatalf("rules = %+v, %v", got, err)
	}
}

// A preview evaluates a rule against a conforming system as it reads now,
// writing nothing, naming a member only within the reader's component read.
func TestAStandardRuleIsPreviewedAgainstASystem(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.report(t, f.projectorN, "power-state", "on", "video-input", "hdmi3", "signal-state", "present")
	f.report(t, "core-1", "selected-source#out1", "hdmi1", "selected-source#out2", "hdmi1")
	draft := &storage.StandardRuleSpec{Name: "routing", FireCriteria: sp(routingFire), ClearCriteria: sp(routingClear)}
	pv, err := f.gw.PreviewStandardRules(f.ctx, "classroom-std", "room-101", draft, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	if len(pv) != 1 || len(pv[0].Bindings) != 1 || pv[0].Bindings[0].Would != "fire" {
		t.Fatalf("preview = %+v, want one binding that would fire", pv)
	}
	b := pv[0].Bindings[0]
	if b.Slots[0].Slot != "control-system" || b.Slots[0].Instances["selected-source"]["out1"] != "hdmi1" || b.Slots[1].Values["video-input"] != "hdmi3" {
		t.Fatalf("preview readings = %+v", b.Slots)
	}
	hidden, err := f.gw.PreviewStandardRules(f.ctx, "classroom-std", "room-101", draft, f.all, scope.Set{})
	if err != nil {
		t.Fatal(err)
	}
	if s := hidden[0].Bindings[0].Slots[1]; s.Component != "" || s.Values != nil {
		t.Fatalf("a member outside component read reads %+v, want unnamed and its values withheld", s)
	}
	if _, err := f.gw.PreviewStandardRules(f.ctx, "classroom-std", "room-101", draft, scope.Set{}, f.all); !errors.Is(err, storage.ErrSystemNotFound) {
		t.Fatalf("a preview outside system read = %v, want not found", err)
	}
	// Nothing was raised.
	if rep := f.healthReport(t, f.all); len(rep.Alarms) != 0 {
		t.Fatalf("a preview raised %+v", rep.Alarms)
	}
}

// A rule a slot withdrawal broke still reads (naming why it does not
// compile) and can be disabled; only a changed criteria is compiled again
// (review of #3205).
func TestARuleBrokenByASlotWithdrawalCanBeDisabled(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	if _, err := f.gw.CreateStandardRule(f.ctx, "", "classroom-std", storage.StandardRuleSpec{Name: "routing",
		FireCriteria: sp(routingFire), ClearCriteria: sp(routingClear), Severity: sp("high")}); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.UnassignSlot(f.ctx, "", "room-101", "control-system", "core-1", f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.DeleteSystemSlot(f.ctx, "", "standard", "classroom-std", "control-system"); err != nil {
		t.Fatal(err)
	}
	got, err := f.gw.GetStandardRule(f.ctx, "classroom-std", "routing")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.CompileError, "control-system") {
		t.Fatalf("a broken rule reads compile error %q, want it naming the withdrawn slot", got.CompileError)
	}
	off := false
	if _, err := f.gw.UpdateStandardRule(f.ctx, "", "classroom-std", "routing", storage.StandardRuleSpec{Enabled: &off}); err != nil {
		t.Fatalf("disabling a broken rule = %v, want it disabled", err)
	}
}
