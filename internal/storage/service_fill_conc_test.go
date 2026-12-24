package storage_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// What two writes at once leave in a slot a service fills (#3756).

// A link that ends while its system's slot comes to ask for the service leaves
// the slot empty, whichever goes first: an ended link fills nothing.
func TestALinkThatEndsAsItsSlotAsksForItFillsNothing(t *testing.T) {
	t.Parallel()
	r := newFillRig(t)
	r.system("briefing", "")
	link := r.manage("ucc", "R1", "briefing")
	gw := patientGateway(t, r.ctx, r.dsn)
	bothFinish(t, r.ctx, r.dsn, `select 1 from manages_relationship where id = $1 for update`, []any{link.ID},
		func(ctx context.Context) error { return gw.EndRelationship(ctx, "", link.ID, allRelScopes()) },
		func(ctx context.Context) error {
			_, err := gw.SetSystemSlot(ctx, "", "system", "briefing", storage.SystemSlotSpec{Name: "meetings", AcceptedTypes: []string{"ucc-service"}})
			return err
		})
	r.wantSlots("both done", "briefing", "")
}

// Many links made at once for one system: a service never takes two slots
// there, and a slot for one never holds two.
func TestLinksMadeAtOnceNeverFillASlotTwice(t *testing.T) {
	t.Parallel()
	r := newFillRig(t)
	r.system("single", "")
	r.system("shared", "")
	r.slot("single", "meetings", 1, "ucc-service")
	r.slot("shared", "meetings", 0, "ucc-service")
	var wg sync.WaitGroup
	for _, s := range []string{"single", "shared"} {
		for _, service := range []string{"ucc", "ucc-b"} {
			for _, record := range []string{"a", "b", "c"} {
				wg.Go(func() {
					_, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: service, DownstreamKind: "system",
						Downstream: s, Key: "ucc-room-id", Value: s + record}, allRelScopes())
					if err != nil {
						t.Errorf("link %s of %s to %s: %v", record, service, s, err)
					}
				})
			}
		}
	}
	wg.Wait()
	for s, want := range map[string]int{"single": 1, "shared": 2} {
		if n := r.count(`select count(*) from slot_fill where system_id = $1`, r.ids[s]); n != want {
			t.Errorf("%s holds %d fills (%s), want %d", s, n, r.inSlots(s), want)
		}
	}
}

// Two platforms approved at once for one slot: one fills it, and the other's
// item is refused as changed, since what it showed is no longer so.
func TestTwoApprovalsForOneSlot(t *testing.T) {
	t.Parallel()
	r := newFillRig(t)
	r.room("briefing", "R1")
	r.slot("briefing", "meetings", 1, "ucc-service")
	// Each platform's own component in the room says its ID there.
	r.hears("ucc", "ucc-room-id", "R1")
	r.match()
	item := r.only("R1 fits briefing")
	var approved error
	var wg sync.WaitGroup
	wg.Go(func() { approved = r.approve(item.ID, "").Err })
	wg.Go(func() { r.manage("ucc-b", "B1", "briefing") })
	wg.Wait()
	if approved != nil && !errors.Is(approved, storage.ErrApprovalChanged) {
		t.Fatalf("the approval: %v", approved)
	}
	want := "meetings: ucc"
	if approved != nil {
		want = "meetings: ucc-b"
	}
	r.wantSlots("both done", "briefing", want)
}
