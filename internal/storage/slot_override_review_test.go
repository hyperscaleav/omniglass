package storage_test

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Lowering a slot's capacity below a system's quorum override is refused,
// naming the system, as lowering it below what a system holds is: else the
// system is short for good, and its rules fire on the first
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

// A system alarm raised by a batch that began before its root opened still
// opens no earlier than its root: the cap is the wall clock, and the floor
// applies after it (#3656).
func TestAnAlarmRaisedLateNeverOpensBeforeItsRoot(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	var root *storage.Alarm
	before := time.Now().Add(-time.Minute)
	a, err := f.gw.ExportRaiseSystemAlarmLate(f.ctx, f.sysID, func() storage.SystemAlarmSpec {
		time.Sleep(20 * time.Millisecond)
		root = f.down(t, f.projectorN)
		return storage.SystemAlarmSpec{Severity: "high", Message: "late", DedupKey: "late", RootAlarmID: root.ID, OpensAt: &before}
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := f.openedAt(t, a.ID), f.openedAt(t, root.ID); got < want {
		t.Fatalf("alarm opened at %s, before its root at %s", got, want)
	}
}

// assignedAt is when a component was put into a slot of a system.
func (f *sysAlarmFixture) assignedAt(t *testing.T, component string) string {
	t.Helper()
	return f.rows(t, `select to_char(a.created_at, 'YYYY-MM-DD HH24:MI:SS.US') from slot_fill a
		join membership_relationship am on am.id = a.membership_relationship_id
		join component c on c.id = am.upstream_component_id where c.name = $1`, component)[0]
}

// A projector dead since Monday, put into an empty slot on Wednesday, opens
// its slot alarm on Wednesday: the alarm never opens before the change that
// made its rule read the member (#3656).
func TestASlotAlarmNeverOpensBeforeItsMemberWasAssigned(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	std := "classroom-std"
	if _, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: "room-102", StandardID: &std, LocationName: strptr("hq")}, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "proj-late", ProductName: f.productOf(t, f.projectorN)}, f.all, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.down(t, "proj-late")
	time.Sleep(20 * time.Millisecond)
	if err := f.gw.AssignSlot(f.ctx, "", "room-102", "projection", "proj-late", f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.settle(t)
	ids := f.slotAlarmIDs(t, "room-102")
	if len(ids) != 1 {
		t.Fatalf("slot alarms on room-102 = %v, want one", ids)
	}
	if got, want := f.openedAt(t, ids[0]), f.assignedAt(t, "proj-late"); got < want {
		t.Fatalf("slot alarm opened at %s, before its member was assigned at %s", got, want)
	}
}

// The same for a quorum override: a slot made optional, then needed again,
// opens its alarm no earlier than the override that made it needed.
func TestASlotAlarmNeverOpensBeforeTheQuorumOverrideThatArmedIt(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	if err := f.gw.SetSlotOverride(f.ctx, "", "room-101", "projection", storage.SlotOverrideSpec{Quorum: new(0)}, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	f.down(t, f.projectorN)
	f.settle(t)
	if got := f.shipped(t, "room-101"); got != "" {
		t.Fatalf("shipped alarms at quorum 0 = %q, want none", got)
	}
	time.Sleep(20 * time.Millisecond)
	if err := f.gw.SetSlotOverride(f.ctx, "", "room-101", "projection", storage.SlotOverrideSpec{Quorum: new(1)}, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.settle(t)
	ids := f.slotAlarmIDs(t, "room-101")
	if len(ids) != 1 {
		t.Fatalf("shipped alarms after the override = %v, want one", ids)
	}
	overridden := f.rows(t, `select to_char(updated_at, 'YYYY-MM-DD HH24:MI:SS.US') from system_slot_override where system_id = $1::uuid`, f.sysID)[0]
	if got := f.openedAt(t, ids[0]); got < overridden {
		t.Fatalf("alarm opened at %s, before the override at %s", got, overridden)
	}
}

// The same for a component joining the system in no slot: one dead since
// Monday and added on Wednesday opens the alarm on Wednesday.
func TestAnAlarmNeverOpensBeforeItsComponentJoined(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.component(t, "rack-fan")
	f.down(t, "rack-fan")
	time.Sleep(20 * time.Millisecond)
	if err := f.gw.AddMember(f.ctx, "", "room-101", "rack-fan", f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.settle(t)
	ids := f.slotAlarmIDs(t, "room-101")
	if len(ids) != 1 {
		t.Fatalf("shipped alarms = %v, want one", ids)
	}
	joined := f.rows(t, `select to_char(m.created_at, 'YYYY-MM-DD HH24:MI:SS.US') from membership_relationship m join component c on c.id = m.upstream_component_id where c.name = 'rack-fan'`)[0]
	if got := f.openedAt(t, ids[0]); got < joined {
		t.Fatalf("alarm opened at %s, before its component joined at %s", got, joined)
	}
}

// Two first overrides of one slot, one setting the expected input and one the quorum, both
// survive: the second waits for the first rather than reading the empty row
// beside it (#3656).
func TestTwoFirstOverridesOfASlotKeepBothFields(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "projection", Capacity: intp(3)}); err != nil {
		t.Fatal(err)
	}
	// Each write, once it has read the row, waits a moment for the other to
	// read it too: without a lock before the read, both read none.
	var reads sync.WaitGroup
	reads.Add(2)
	f.gw.ExportOnSlotOverrideRead(func() {
		reads.Done()
		done := make(chan struct{})
		go func() { reads.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(300 * time.Millisecond):
		}
	})
	errs := make(chan error, 2)
	go func() {
		errs <- f.gw.SetSlotOverride(f.ctx, "", "room-101", "projection", storage.SlotOverrideSpec{ExpectedInput: new("hdmi3")}, f.all, f.all)
	}()
	go func() {
		errs <- f.gw.SetSlotOverride(f.ctx, "", "room-101", "projection", storage.SlotOverrideSpec{Quorum: intp(2)}, f.all, f.all)
	}()
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if got := effectiveSlot(t, f, "projection"); got.ExpectedInput != "hdmi3" || !got.ExpectedInputOverridden || got.Quorum != 2 || !got.QuorumOverridden {
		t.Fatalf("after two first overrides = expected input %q (%v), quorum %d (%v), want both kept", got.ExpectedInput, got.ExpectedInputOverridden, got.Quorum, got.QuorumOverridden)
	}
}
