package profile

import (
	"github.com/hyperscaleav/omniglass/sim/behave"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/surface"
)

// peopleCountBlock is a camera counting its room (behave.PeopleCount): who came
// to the meeting, less the one it misses now and then, and nobody outside one.
// In a room with no calendar it counts the call the component is in.
var peopleCountBlock = block{
	takes: []setting{{name: "count", is: pathOfNumber}, {name: "active", is: pathOfFlag}, {name: "participants", is: pathOfNumber}},
	make: func(s settings) part {
		count, active, participants := s.text("count"), s.text("active"), s.text("participants")
		return part{writes: []string{count}, run: func(d spec.Component, c spec.TickContext) []surface.Change {
			peers := 0
			if spec.Bool(d, active) {
				peers = spec.Int(d, participants)
			}
			next := behave.PeopleCount(behave.OccupancyState{Count: spec.Int(d, count)}, c.Room, peers, behave.CallCount, c.Rand)
			return changes(count, int64(next.Count))
		}}
	},
}
