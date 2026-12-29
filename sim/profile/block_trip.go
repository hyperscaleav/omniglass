package profile

import (
	"github.com/hyperscaleav/omniglass/sim/behave"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/surface"
)

// tripBlock watches a reading and says once when it goes above one line and
// once when it is back at or under a lower one (behave.Trip). starts and ends
// name the two, for the change's events. name keeps one trip's notes apart from
// another's: a trip named uplink that starts degraded notes uplink_degraded.
var tripBlock = block{
	takes: []setting{{name: "name", is: aName}, {name: "of", is: pathOfNumber}, {name: "above", is: aNumber}, {name: "below", is: aNumber}, {name: "starts", is: aName}, {name: "ends", is: aName}},
	check: func(s settings) string {
		switch {
		case s.number("below") > s.number("above"):
			return "below should not be over above"
		case s.text("starts") == s.text("ends"):
			return "starts and ends should be two different names"
		case s.text("starts") == "event":
			return "starts cannot be event: the block keeps a note of that name"
		}
		return ""
	},
	make: func(s settings) part {
		of, above, below := s.text("of"), s.number("above"), s.number("below")
		tripped, event := s.text("name")+"_"+s.text("starts"), s.text("name")+"_event"
		said := map[behave.TripEdge]string{behave.TripStarts: s.text("starts"), behave.TripEnds: s.text("ends")}
		return part{
			writes: notes(event, tripped), keeps: map[string]any{tripped: false, event: ""},
			run: func(d spec.Component, _ spec.TickContext) []surface.Change {
				now, edge := behave.Trip(spec.Bool(d, note(tripped)), spec.Float(d, of), above, below)
				return changes(note(tripped), now, note(event), said[edge])
			},
			happens:  []string{s.text("starts"), s.text("ends")},
			happened: func(d spec.Component) string { return spec.String(d, note(event)) },
		}
	},
}
