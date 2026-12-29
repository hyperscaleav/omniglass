package behave

// TripEdge is what one tick of a tripped reading did.
type TripEdge int

const (
	TripHolds TripEdge = iota
	// TripStarts is the reading crossing above the upper line.
	TripStarts
	// TripEnds is the reading back at or under the lower one.
	TripEnds
)

// Trip is a reading that trips above one line and clears at or under a lower
// one, so a value that sits near a line does not flap: whether it is tripped
// now, and the edge this reading made.
func Trip(was bool, reading, above, below float64) (bool, TripEdge) {
	switch {
	case reading > above && !was:
		return true, TripStarts
	case reading <= below && was:
		return false, TripEnds
	}
	return was, TripHolds
}
