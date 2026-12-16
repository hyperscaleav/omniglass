package perfab

import (
	"strconv"
	"strings"
	"time"
)

// The fixed load every comparison runs, so two comparisons are of the same
// thing. Change these only with a note in the developer guide: a number from
// before the change is no longer comparable.
const (
	// Scenario and Standard are the fleet: medium classroom systems of the
	// university scenario.
	Scenario = "university"
	Standard = "medium-classroom"
	// Warmup runs the stream unmeasured; Steady is the measured window.
	Warmup = 2 * time.Minute
	Steady = 5 * time.Minute
	// DefaultRepeats runs of each ref; two is the least that gives an
	// interval, three a usable one.
	DefaultRepeats = 3
)

// Points are the fleet sizes, in systems: a small fleet, a middle one, and
// one near saturation. Measured on a 12-core host on 2026-12-16: the tick was
// 6 percent busy at 100, 19 at 1000 and 44 at 2000, and at 3000 (74 percent)
// alarms came late, so the largest sits between the last two.
var Points = []int{100, 1000, 2500}

// PointsArg is Points as the bench's -capacity-steps value.
func PointsArg(points []int) string {
	s := make([]string, len(points))
	for i, p := range points {
		s[i] = strconv.Itoa(p)
	}
	return strings.Join(s, ",")
}

// The correctness run, one a ref: the bench on the simulated clock at the
// small point, production held to the reference evaluator.
const CorrectnessSystems = 100

// CorrectnessDuration is the simulated stream's length.
const CorrectnessDuration = 2 * time.Minute
