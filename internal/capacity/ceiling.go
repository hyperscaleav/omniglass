package capacity

import "fmt"

// Labels the page shows verbatim next to the figures they qualify.
const (
	// NotEnoughLoadLabel is the Ceiling message below the utilization floor.
	NotEnoughLoadLabel = "not enough load to estimate"
	// CalibratedReferenceLabel marks a figure taken from the calibrated unit
	// costs rather than measured on this install.
	CalibratedReferenceLabel = "calibrated reference"
	// UpperBoundLabel qualifies evaluations per second when no rate was
	// measured: every sample counted as an evaluation, so the real figure is
	// at most this.
	UpperBoundLabel = "upper bound, every sample counted"
	// MeasuredLabel qualifies evaluations per second read from this
	// install's own evaluation pipeline.
	MeasuredLabel = "measured on this install"
	// ProjectedLabel qualifies evaluations per second a what-if scales from
	// this install's measured rate per system to a fleet that is not the
	// install's own.
	ProjectedLabel = "projected from this install's rate per system"
	// BenchRateLabel qualifies evaluations per second priced at the bench's
	// rate per system, for an install with no rate of its own.
	BenchRateLabel = "at the bench's rate per system"
)

// CeilingResult is the live ceiling for one install.
type CeilingResult struct {
	// Bottleneck is the queue that limits the install first.
	Bottleneck Queue
	// RatePerSecond is the arrival rate at which the bottleneck saturates:
	// actual rate / utilization. Valid only when Withheld is false.
	RatePerSecond float64
	// Withheld is true when utilization is below UtilizationFloor, or no rate
	// can be derived; the ceiling is not reported.
	Withheld bool
	// Message says why the ceiling is withheld ("not enough load to
	// estimate"); empty otherwise.
	Message string
	// Reference is the calibrated reference rate, shown when the ceiling is
	// withheld; ReferenceLabel names what it is. HasReference is false when
	// no calibrated reference exists.
	Reference      float64
	HasReference   bool
	ReferenceLabel string
	// ReferenceUnit names what Reference counts a second: the unit of the
	// bottleneck queue's own arrival (see QueueUnit).
	ReferenceUnit string
}

// Ceiling derives the live ceiling from the bottleneck: the actual arrival
// rate divided by the bottleneck's utilization, the rate at which it would
// reach 1. Below UtilizationFloor the ceiling is withheld and the calibrated
// reference (the Model's upper bound for a deployment of this size, when
// hasReference) is carried instead, labelled as such.
func Ceiling(actualRate float64, bottleneck Queue, utilization float64, reference float64, hasReference bool) CeilingResult {
	r := CeilingResult{Bottleneck: bottleneck}
	if hasReference {
		r.Reference, r.HasReference, r.ReferenceLabel = reference, true, CalibratedReferenceLabel
	}
	if !(utilization >= UtilizationFloor) || !positive(actualRate) {
		r.Withheld = true
		r.Message = NotEnoughLoadLabel
		return r
	}
	r.RatePerSecond = actualRate / utilization
	// The reference is only a fallback; do not carry it beside a live figure.
	r.Reference, r.HasReference, r.ReferenceLabel = 0, false, ""
	return r
}

// String renders the ceiling as one plain line.
func (c CeilingResult) String() string {
	if c.Withheld {
		s := c.Message
		if c.HasReference {
			s += fmt.Sprintf("; %s: %.1f %s/s (%s)", CalibratedReferenceLabel, c.Reference, c.ReferenceUnit, c.Bottleneck)
		}
		return s
	}
	return fmt.Sprintf("%.1f/s, limited by %s", c.RatePerSecond, c.Bottleneck)
}
