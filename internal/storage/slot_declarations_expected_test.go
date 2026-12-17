package storage_test

import (
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

func effectiveSlot(t *testing.T, f *sysAlarmFixture, name string) storage.EffectiveSlot {
	t.Helper()
	slots, err := f.gw.EffectiveSlots(f.ctx, "room-101", f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range slots {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("no slot %s in %+v", name, slots)
	return storage.EffectiveSlot{}
}

// A standard's slot declares the input it expects; a system overrides it, and
// the override survives a change of the standard's default (#3206).
func TestASlotExpectsAnInputAndASystemOverridesIt(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "projection", ExpectedInput: "hdmi1"}); err != nil {
		t.Fatal(err)
	}
	if got := effectiveSlot(t, f, "projection"); got.ExpectedInput != "hdmi1" || got.ExpectedInputOverridden {
		t.Fatalf("declared expected input = %q (overridden %v), want hdmi1 from the standard", got.ExpectedInput, got.ExpectedInputOverridden)
	}
	v := "hdmi3"
	if err := f.gw.SetSlotOverride(f.ctx, "", "room-101", "projection", storage.SlotOverrideSpec{ExpectedInput: &v}, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "projection", ExpectedInput: "hdmi2"}); err != nil {
		t.Fatal(err)
	}
	got := effectiveSlot(t, f, "projection")
	if got.ExpectedInput != "hdmi3" || !got.ExpectedInputOverridden || got.ExpectedInputDefault != "hdmi2" {
		t.Fatalf("after the standard moved to hdmi2 the system reads %q (default %q, overridden %v), want its hdmi3 override", got.ExpectedInput, got.ExpectedInputDefault, got.ExpectedInputOverridden)
	}
	if err := f.gw.SetSlotOverride(f.ctx, "", "room-101", "projection", storage.SlotOverrideSpec{Withdraw: []string{"expected_input"}}, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if got := effectiveSlot(t, f, "projection"); got.ExpectedInput != "hdmi2" || got.ExpectedInputOverridden {
		t.Fatalf("after withdrawing the override = %q, want the standard's hdmi2", got.ExpectedInput)
	}
	// An override outside the caller's update scope is refused.
	if err := f.gw.SetSlotOverride(f.ctx, "", "room-101", "projection", storage.SlotOverrideSpec{ExpectedInput: &v}, f.all, scope.Set{}); err == nil {
		t.Fatal("an override outside system:update was accepted")
	}
}

// The control processor output feeding a member is set on its assignment
// (#3206), read back beside it, and cleared with an empty value.
func TestAnAssignmentCarriesItsRouteInstance(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	out1 := "out1"
	if err := f.gw.AssignSlotWith(f.ctx, "", "room-101", "projection", f.projectorN, storage.AssignOptions{RouteInstance: &out1}, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if got := effectiveSlot(t, f, "projection"); len(got.RouteInstances) != 1 || got.RouteInstances[0] != "out1" {
		t.Fatalf("route instances = %v, want [out1]", got.RouteInstances)
	}
	// A plain re-assign leaves it alone.
	if err := f.gw.AssignSlot(f.ctx, "", "room-101", "projection", f.projectorN, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if got := effectiveSlot(t, f, "projection"); got.RouteInstances[0] != "out1" {
		t.Fatalf("a plain re-assign moved the route to %q", got.RouteInstances[0])
	}
	empty := ""
	if err := f.gw.AssignSlotWith(f.ctx, "", "room-101", "projection", f.projectorN, storage.AssignOptions{RouteInstance: &empty}, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if got := effectiveSlot(t, f, "projection"); got.RouteInstances[0] != "" {
		t.Fatalf("a cleared route reads %q", got.RouteInstances[0])
	}
}
