package profile

import (
	"github.com/hyperscaleav/omniglass/sim/behave"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/surface"
)

// driftBlock is a reading that wanders between low and high, at most step each
// turn, kept to that many decimals (behave.Drift). A decimals of -1 is tens.
var driftBlock = block{
	takes: []setting{{name: "path", is: pathOfNumber}, {name: "low", is: aNumber}, {name: "high", is: aNumber}, {name: "step", is: aNumber}, {name: "decimals", is: aNumber}},
	check: func(s settings) string {
		decimals, whole := s["decimals"].(int)
		switch {
		case s.number("low") >= s.number("high"):
			return "low should be under high"
		case s.number("step") <= 0:
			return "step should be more than 0"
		case !whole || decimals < -1 || decimals > 9:
			return "decimals should be a whole number from -1 to 9"
		}
		return ""
	},
	make: func(s settings) part {
		path := s.text("path")
		band, round := behave.Band{Lo: s.number("low"), Hi: s.number("high"), Step: s.number("step")}, behave.Places(int(s.number("decimals")))
		return part{writes: []string{path}, run: func(d spec.Component, c spec.TickContext) []surface.Change {
			return changes(path, behave.Drift(spec.Float(d, path), band, c.Rand, round))
		}}
	},
}
