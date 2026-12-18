package bus

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
)

// TestAFannedValueIsObservedOnlyWhenDelivered (#3091): an observing component's room list
// stamps each bound owner's value observed when the list carries it, so a
// room that drops out of the list keeps its last time while a room still in
// it advances, though neither value changed and no sample row lands. The
// outpost poll and the observing component's webhook push stamp alike.
func TestAFannedValueIsObservedOnlyWhenDelivered(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	for _, lane := range []string{"outpost", "webhook"} {
		f := newFanIngest(t)
		send := func(ids ...string) {
			t.Helper()
			subject, ev := f.outpostLane(rooms(ids...))
			if lane == "webhook" {
				subject, ev = f.webhookLane(rooms(ids...))
			}
			f.deliver(t, subject, ev, "")
		}
		observed := func(system string) *time.Time {
			t.Helper()
			effs, err := f.gw.EffectiveProperties(f.ctx, "system", system, scope.Set{All: true})
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range effs {
				if e.PropertyTypeName == "call-state" {
					return e.ObservedAt
				}
			}
			return nil
		}
		rowsOn := func(system string) int {
			return f.count(t, `select count(*) from property p join system s on s.id = p.system_id
				join property_type k on k.id = p.property_type_id where s.name = $1 and k.name = 'call-state'`, system)
		}

		send("zr-a", "zr-b")
		if observed("room-a") == nil || observed("room-b") == nil {
			t.Fatalf("%s: room-a %v, room-b %v, want both observed", lane, observed("room-a"), observed("room-b"))
		}
		// Age every stamp and row past the coalescing window, as a later
		// list would find them.
		if _, err := f.conn.Exec(f.ctx, `update property_observed set observed_at = observed_at - interval '1 minute';
			update property set ts = ts - interval '1 minute' where system_id is not null`); err != nil {
			t.Fatal(err)
		}
		heldB := *observed("room-b")
		agedA := *observed("room-a")

		send("zr-a") // room-b dropped out of the list
		if got := observed("room-a"); got == nil || !got.After(agedA) {
			t.Errorf("%s: room-a, still in the list, observed at %v, want past %v", lane, got, agedA)
		}
		if got := observed("room-b"); got == nil || !got.Equal(heldB) {
			t.Errorf("%s: room-b, gone from the list, observed at %v, want held at %v", lane, got, heldB)
		}
		if a, b := rowsOn("room-a"), rowsOn("room-b"); a != 1 || b != 1 {
			t.Errorf("%s: %d and %d call-state rows on room-a and room-b, want one each (no change, no row)", lane, a, b)
		}
	}
}
