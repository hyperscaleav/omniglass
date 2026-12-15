package storage_test

import (
	"errors"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Lowering a slot's capacity below a system's quorum override is refused,
// naming the system, as lowering it below what a system holds is: else the
// system reads incomplete for good, and its slot rule fires on the first
// failure (#3656).
func TestLoweringCapacityBelowAQuorumOverrideIsRefused(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "projection", Capacity: intp(4)}); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.SetSlotOverride(f.ctx, "", "room-101", "projection", storage.SlotOverrideSpec{Quorum: intp(3)}, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	_, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "projection", Capacity: intp(2)})
	var short *storage.QuorumOverrideShortfall
	if !errors.As(err, &short) {
		t.Fatalf("lowering capacity to 2 under a quorum override of 3 = %v, want refused", err)
	}
	if short.System != "room-101" || short.Quorum != 3 || short.Want != 2 || len(short.Exceeding) != 1 {
		t.Fatalf("refusal = %+v, want room-101 with quorum 3 over capacity 2", short)
	}
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "projection", Capacity: intp(3)}); err != nil {
		t.Fatalf("capacity 3 under a quorum override of 3 = %v, want it set", err)
	}
}
