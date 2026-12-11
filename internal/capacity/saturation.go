package capacity

import (
	"math"
	"sort"
)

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

// MaxCurve is a queue's maximum as the fleet grows: straight lines between
// its measured points, by fleet size. Outside the fleets measured it never
// promises more than it saw. Past the largest, a maximum that rose is held at
// its last value (a fuller batch is not assumed to keep paying) and one that
// fell keeps falling along its last line, never below zero. Under the
// smallest, a maximum that rises with the fleet falls in proportion to the
// fleet (the utilization stays what it was at the smallest), and one that
// falls is held.
type MaxCurve struct {
	// Points are the measurements, by fleet size ascending.
	Points []MaxPoint
}

// FitMax is the curve through points, leaving out any whose maximum is not
// above zero; a fleet measured twice keeps its later point. False when no
// point is left.
func FitMax(points []MaxPoint) (MaxCurve, bool) {
	by := map[int]MaxPoint{}
	for _, p := range points {
		if positive(p.PerSecond) && p.Systems >= 0 {
			by[p.Systems] = p
		}
	}
	if len(by) == 0 {
		return MaxCurve{}, false
	}
	c := MaxCurve{}
	for _, p := range by {
		c.Points = append(c.Points, p)
	}
	sort.Slice(c.Points, func(i, j int) bool { return c.Points[i].Systems < c.Points[j].Systems })
	return c, true
}

// At is the maximum at systems systems, never below zero.
func (c MaxCurve) At(systems int) float64 {
	ps := c.Points
	if len(ps) == 0 {
		return 0
	}
	x := float64(systems)
	line := func(a, b MaxPoint) float64 {
		return a.PerSecond + (b.PerSecond-a.PerSecond)*(x-float64(a.Systems))/float64(b.Systems-a.Systems)
	}
	first, last := ps[0], ps[len(ps)-1]
	switch {
	case len(ps) == 1:
		return first.PerSecond
	case x <= float64(first.Systems):
		if ps[1].PerSecond > first.PerSecond && first.Systems > 0 {
			return first.PerSecond * x / float64(first.Systems)
		}
		return first.PerSecond
	case x >= float64(last.Systems):
		prev := ps[len(ps)-2]
		if last.PerSecond < prev.PerSecond {
			return math.Max(0, line(prev, last))
		}
		return last.PerSecond
	}
	for i := 1; i < len(ps); i++ {
		if x <= float64(ps[i].Systems) {
			return line(ps[i-1], ps[i])
		}
	}
	return last.PerSecond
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

// StepPoint is one capacity step as one queue saw it: the fleet, the
// queue's utilization there (the model's, from the table's units on the
// bench's host), and its p99 delay over its deadline (1 or less met it).
type StepPoint struct {
	Systems     int
	Utilization float64
	DelayRatio  float64
	Met         bool
}

// TargetFromSteps is the busiest a queue ran while its delay met its
// deadline: the highest utilization among the steps that met it on a
// smaller fleet than any step that did not, so a step that fell late is
// never hidden by a busier one that held. The bound is the fleet, not the
// utilization a failing step read: a step cut short when it could not keep
// up landed less than its fleet put on it, and reads low (#3454). False when
// no step meets the rule, and when no step fell late: the bench has then not
// found where the queue does, and the busiest step it held is only a floor
// under that.
func TargetFromSteps(steps []StepPoint) (float64, bool) {
	late := math.MaxInt
	for _, s := range steps {
		if !s.Met {
			late = min(late, s.Systems)
		}
	}
	if late == math.MaxInt {
		return 0, false
	}
	best, ok := 0.0, false
	for _, s := range steps {
		u := s.Utilization
		if s.Met && positive(u) && s.Systems < late && u > best && !math.IsInf(u, 1) {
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
	// LateCause names what made the first step that fell late late (a
	// phase: calc_tick, sweep, ingest); empty when none did.
	LateCause string
	// Factors are, by fleet size, what the bench's capacity steps measured
	// of this resource (the database's time, the server's CPU) over what
	// the unit costs price for the same fleet: below 1 where bigger batches
	// make each item cheaper. See FleetFactorAt.
	Factors []FleetPoint
}

// FleetPoint is one figure at one fleet size.
type FleetPoint struct {
	Systems int
	Value   float64
}

// FleetFactorAt is the factor at systems systems: straight lines between the
// fleet sizes measured, each point raised to the largest factor measured at
// any larger fleet, held at the nearest end outside them (a cost that fell
// with the fleet is not assumed to keep falling). 1 with no points.
func FleetFactorAt(points []FleetPoint, systems int) float64 {
	var ps []FleetPoint
	for _, p := range points {
		if positive(p.Value) {
			ps = append(ps, p)
		}
	}
	if len(ps) == 0 {
		return 1
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i].Systems < ps[j].Systems })
	// The conservative envelope: a factor is never read below one measured
	// at a larger fleet, so a single run's dip at one size does not make
	// the model optimistic there.
	for i := len(ps) - 2; i >= 0; i-- {
		ps[i].Value = math.Max(ps[i].Value, ps[i+1].Value)
	}
	if systems <= ps[0].Systems {
		return ps[0].Value
	}
	for i := 1; i < len(ps); i++ {
		if systems <= ps[i].Systems {
			a, b := ps[i-1], ps[i]
			return a.Value + (b.Value-a.Value)*float64(systems-a.Systems)/float64(b.Systems-a.Systems)
		}
	}
	return ps[len(ps)-1].Value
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
