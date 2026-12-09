package capacity

import "math"

// Measured capacity (#3281, #3353): what 100 percent and the target mean,
// read from the evaluation bench rather than estimated.
//
// A queue's maximum is the most items a second it completes when the bench
// drives it flat out at one fleet size. Past it, work arrives faster than the
// queue finishes it, its backlog grows without end, and it cannot keep up: a
// utilization of 1 (100 percent) is an arrival rate equal to the maximum.
// The maximum can fall as the fleet grows (the evaluation pipeline's one
// worker spends more of each second on the sweep), so it is measured at
// several fleet sizes and read between them along a straight line.
//
// A queue's target is the busiest it ran on the bench while its delay still
// met its deadline: the highest utilization among the bench's capacity steps
// whose p99 delay stayed within the queue's tick. Past the target the queue
// still keeps up, but its work starts to land late.

// MaxPoint is a queue's measured maximum at one fleet size: the items a
// second it completed when driven flat out. Reached is true when a level of
// the drive made its backlog grow, so the queue was busy all the time and the
// figure is its maximum; false, no level did, and the queue can do at least
// this much.
type MaxPoint struct {
	Systems   int
	PerSecond float64
	Reached   bool
}

// MaxCurve is a queue's maximum as the fleet grows: the least-squares line
// through its measured points. Outside the fleet sizes measured it never
// promises more than it measured: a line that rises with the fleet is held
// flat past the largest fleet, and one that falls is held flat under the
// smallest.
type MaxCurve struct {
	// Intercept is the line's items a second at no systems, PerSystem its
	// change for each system more (below zero when a larger fleet takes the
	// worker's time).
	Intercept float64
	PerSystem float64
	// Points are the measurements the line was fitted to.
	Points []MaxPoint
	// lo and hi are the smallest and largest fleet measured.
	lo, hi float64
}

// FitMax fits the line through points, leaving out any whose maximum is not
// above zero. One point gives a flat line; none gives false.
func FitMax(points []MaxPoint) (MaxCurve, bool) {
	var pts []MaxPoint
	for _, p := range points {
		if positive(p.PerSecond) && p.Systems >= 0 {
			pts = append(pts, p)
		}
	}
	if len(pts) == 0 {
		return MaxCurve{}, false
	}
	c := MaxCurve{Points: pts, lo: math.Inf(1), hi: math.Inf(-1)}
	var sx, sy float64
	for _, p := range pts {
		x := float64(p.Systems)
		sx += x
		sy += p.PerSecond
		c.lo, c.hi = math.Min(c.lo, x), math.Max(c.hi, x)
	}
	n := float64(len(pts))
	mx, my := sx/n, sy/n
	var sxx, sxy float64
	for _, p := range pts {
		dx := float64(p.Systems) - mx
		sxx += dx * dx
		sxy += dx * (p.PerSecond - my)
	}
	if sxx > 0 {
		c.PerSystem = sxy / sxx
	}
	c.Intercept = my - c.PerSystem*mx
	return c, true
}

// At is the maximum at systems systems, never below zero.
func (c MaxCurve) At(systems int) float64 {
	x := float64(systems)
	switch {
	case c.PerSystem > 0 && x > c.hi:
		x = c.hi
	case c.PerSystem < 0 && x < c.lo:
		x = c.lo
	}
	return math.Max(0, c.Intercept+c.PerSystem*x)
}

// Known reports whether the curve was fitted to a measurement.
func (c MaxCurve) Known() bool { return len(c.Points) > 0 }

// StepUtilization is arrival over the queue's maximum: 1 is the most it can
// complete, above 1 it cannot keep up. A maximum of zero is +Inf for any
// arrival, and 0 for none.
func StepUtilization(arrivalPerSecond, maxPerSecond float64) float64 {
	a := nonNegative(arrivalPerSecond)
	if !positive(maxPerSecond) {
		if a == 0 {
			return 0
		}
		return math.Inf(1)
	}
	return a / maxPerSecond
}

// StepLoad is one capacity step as one queue saw it: the fleet, the items a
// second that arrived, and its p99 delay over its deadline (1 or less met
// it).
type StepLoad struct {
	Systems          int
	ArrivalPerSecond float64
	DelayRatio       float64
}

// Met reports whether the step's p99 delay stayed within its deadline.
func (s StepLoad) Met() bool { return s.DelayRatio <= 1 }

// MeasuredTarget is the busiest the queue ran while its delay met its
// deadline: the highest utilization (arrival over the curve's maximum at the
// step's fleet) among the steps that met it, kept under the lowest
// utilization of any step that did not, so a step that fell late is never
// hidden by a busier one that held. False when the curve is not measured or
// no step meets the rule.
func MeasuredTarget(steps []StepLoad, c MaxCurve) (float64, bool) {
	if !c.Known() {
		return 0, false
	}
	late := math.Inf(1)
	for _, s := range steps {
		if !s.Met() {
			late = math.Min(late, StepUtilization(s.ArrivalPerSecond, c.At(s.Systems)))
		}
	}
	best, ok := 0.0, false
	for _, s := range steps {
		u := StepUtilization(s.ArrivalPerSecond, c.At(s.Systems))
		if s.Met() && positive(u) && u < late && u > best && !math.IsInf(u, 1) {
			best, ok = u, true
		}
	}
	return math.Min(best, 1), ok
}

// SystemsReaching is the systems at which a queue's utilization, as u says
// it grows with the systems, reaches mark, rounded down to a whole system. 0 when it is there at no
// systems, or never gets there (it cannot be said). u must not fall as the
// systems grow.
func SystemsReaching(mark float64, u func(systems float64) float64) int {
	if !positive(mark) || u(0) >= mark {
		return 0
	}
	hi := 1.0
	for u(hi) < mark {
		hi *= 2
		if hi > 1e9 {
			return 0
		}
	}
	lo := hi / 2
	if hi == 1 {
		lo = 0
	}
	for range 200 {
		mid := (lo + hi) / 2
		if u(mid) >= mark {
			hi = mid
		} else {
			lo = mid
		}
		if hi-lo < 1e-7*math.Max(1, hi) {
			break
		}
	}
	return int(math.Floor(hi + 1e-6))
}

// QueueBasis says what a queue's 100 percent is.
type QueueBasis string

const (
	// BasisSerial: one worker that more cores do not help (the evaluation
	// pipeline, its calc tick and sweep). Its items' measured wall time on
	// one worker, scaled to this host by its per-core speed; 100 percent is
	// the worker busy for the whole of every second.
	BasisSerial QueueBasis = "serial"
	// BasisResource: a resource that grows with the host (the server's CPU,
	// the database's cores). The measured cost per item over what this host
	// has; 100 percent is all of it used.
	BasisResource QueueBasis = "resource"
	// BasisEstimated: a figure that is not yet a clean unit of either kind
	// (ingest's wall time a sample holds a landing slot includes its waits
	// on the database). Shown, marked estimated.
	BasisEstimated QueueBasis = "estimated"
)

// QueueServerCPU is the server's CPU as a queue: the cores' worth of work a
// second the load's measured CPU takes, against the server's cores.
const QueueServerCPU Queue = "server_cpu"

// HostSpeed is how much slower one core of this host is than one of the
// bench's: 2 means each item takes twice the bench's time. From says where
// it was read ("" when it was not: the bench's times are used as they are).
type HostSpeed struct {
	Ratio float64
	From  string
}

func (s HostSpeed) ratio() float64 {
	if positive(s.Ratio) {
		return s.Ratio
	}
	return 1
}

// HostFacts are the facts about the deployment's hosts a forecast read.
type HostFacts struct {
	ServerCores    int
	DatabaseCores  int
	ServerRAMBytes int64
	Speed          HostSpeed
}

// QueueCapacity is what the bench measured of one queue: its maximum as the
// fleet grows, measured flat out (the check the model's own 100 percent is
// held to, never read in its place), and its target. TargetMeasured is false
// when no capacity step gave a target, and Target is then unused (the
// fallback stands).
type QueueCapacity struct {
	Max            MaxCurve
	Target         float64
	TargetMeasured bool
}

// targetFor is q's target and the forecast at which it gets a scale action:
// the bench's measured target for both when it has one, else the named
// fallbacks (FallbackTargetFor, FallbackScaleThresholdFor). A per-kind
// evaluation row reads the pipeline's.
func (c SizingCosts) targetFor(q Queue) (target, scaleAt float64, measured bool) {
	key := q
	if IsPipeline(q) && q != QueueCalcTick && q != QueueSweep {
		key = QueueEvaluation
	}
	if m, ok := c.Queues[key]; ok && m.TargetMeasured && positive(m.Target) {
		return m.Target, m.Target, true
	}
	return FallbackTargetFor(q), FallbackScaleThresholdFor(q), false
}
