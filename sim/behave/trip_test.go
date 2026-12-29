package behave_test

import (
	"testing"

	"github.com/hyperscaleav/omniglass/sim/behave"
)

// A reading trips once as it crosses the upper line, holds between the two, and
// clears once it is at or under the lower one.
func TestTripStartsAboveOneLineAndEndsAtOrUnderTheOther(t *testing.T) {
	was := false
	for i, c := range []struct {
		reading float64
		now     bool
		edge    behave.TripEdge
	}{
		{0.03, false, behave.TripHolds}, {0.031, true, behave.TripStarts}, {0.05, true, behave.TripHolds},
		{0.021, true, behave.TripHolds}, {0.02, false, behave.TripEnds}, {0.02, false, behave.TripHolds},
	} {
		now, edge := behave.Trip(was, c.reading, 0.03, 0.02)
		if now != c.now || edge != c.edge {
			t.Fatalf("reading %d (%v): tripped %v edge %v, want %v %v", i, c.reading, now, edge, c.now, c.edge)
		}
		was = now
	}
}
