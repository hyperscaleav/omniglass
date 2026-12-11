package capacity

import (
	"math"
	"testing"
)

func approx(a, b float64) bool { return math.Abs(a-b) <= 1e-6*math.Max(1, math.Abs(b)) }

func TestFitMaxRunsThroughEveryMeasuredPoint(t *testing.T) {
	// The bench's pipeline: its batches fill as the fleet grows, so the
	// most it completes rises with the fleet.
	pts := []MaxPoint{{Systems: 12000, PerSecond: 316}, {Systems: 3000, PerSecond: 108}, {Systems: 6000, PerSecond: 228}}
	c, ok := FitMax(pts)
	if !ok {
		t.Fatal("three points gave no curve")
	}
	for _, p := range pts {
		if !approx(c.At(p.Systems), p.PerSecond) {
			t.Errorf("at %d systems %.3f, want the measured %.3f", p.Systems, c.At(p.Systems), p.PerSecond)
		}
	}
	if got := c.At(9000); !approx(got, 272) {
		t.Errorf("between 6,000 and 12,000 it reads %.2f, want 272 on the straight line between them", got)
	}
}

func TestFitMaxHoldsOneMeasurementFlat(t *testing.T) {
	c, ok := FitMax([]MaxPoint{{Systems: 3000, PerSecond: 80, Reached: true}})
	if !ok || c.At(5000) != 80 || c.At(50000) != 80 {
		t.Fatalf("one point: %+v ok %v, want 80 at and past it", c, ok)
	}
	if _, ok := FitMax(nil); ok {
		t.Error("no points fit a curve")
	}
	if _, ok := FitMax([]MaxPoint{{Systems: 3000, PerSecond: 0}}); ok {
		t.Error("a maximum of zero is no measurement")
	}
}

// Outside the fleets measured the curve never promises more than it saw:
// past the largest a rising maximum is held at its last value (a fuller
// batch is not assumed to keep paying), a falling one keeps falling; under
// the smallest a rising maximum falls in proportion to the fleet (the same
// utilization as at the smallest), a falling one is held.
func TestFitMaxNeverPromisesMoreThanItMeasured(t *testing.T) {
	rising, _ := FitMax([]MaxPoint{{Systems: 3000, PerSecond: 108}, {Systems: 12000, PerSecond: 316}})
	if got := rising.At(36000); got != 316 {
		t.Errorf("past the largest fleet a rising maximum reads %.1f, want it held at 316", got)
	}
	if got := rising.At(1500); !approx(got, 54) {
		t.Errorf("under the smallest fleet a rising maximum reads %.1f, want 54, in proportion", got)
	}
	falling, _ := FitMax([]MaxPoint{{Systems: 3000, PerSecond: 135}, {Systems: 6000, PerSecond: 120}})
	if got := falling.At(100); got != 135 {
		t.Errorf("under the smallest fleet a falling maximum reads %.1f, want it held at 135", got)
	}
	if got := falling.At(9000); !approx(got, 105) {
		t.Errorf("past the largest fleet a falling maximum reads %.1f, want 105, still falling", got)
	}
	if got := falling.At(100000); got != 0 {
		t.Errorf("far past it the maximum reads %.1f, want 0, never below", got)
	}
}

func TestStepUtilizationIsArrivalOverTheMaximum(t *testing.T) {
	if u := StepUtilization(50, 100); u != 0.5 {
		t.Errorf("50 of 100: %v", u)
	}
	if u := StepUtilization(150, 100); u != 1.5 {
		t.Errorf("150 of 100: %v, want over 1 (it cannot keep up)", u)
	}
	if u := StepUtilization(1, 0); !math.IsInf(u, 1) {
		t.Errorf("any arrival at a maximum of zero: %v, want +Inf", u)
	}
	if u := StepUtilization(0, 0); u != 0 {
		t.Errorf("nothing at nothing: %v", u)
	}
}

func TestTargetIsTheBusiestStepThatMetItsDeadline(t *testing.T) {
	steps := []StepPoint{
		{Systems: 3000, Utilization: 0.25, Met: true},
		{Systems: 6000, Utilization: 0.55, Met: true},
		{Systems: 12000, Utilization: 0.95, Met: false},
	}
	got, ok := TargetFromSteps(steps)
	if !ok || !approx(got, 0.55) {
		t.Fatalf("target %v ok %v, want 0.55: the busiest step whose p99 delay met its deadline", got, ok)
	}
	// A step that fell late at a lower utilization than one that held caps
	// the target under it: a busier step that held does not hide it.
	steps = append(steps, StepPoint{Systems: 4000, Utilization: 0.40, Met: false})
	if got, _ := TargetFromSteps(steps); !approx(got, 0.25) {
		t.Errorf("target %v with a late step at 0.40, want the busiest held step under it (0.25)", got)
	}
	// A step cut short when it could not keep up reads a lower utilization
	// than the fleet put on it (it landed less): it bounds the target by
	// its fleet, not by that reading (#3454). The corporate curve held its
	// ingest to 24,000 and fell behind at 36,000, which read 0.23.
	cut := []StepPoint{
		{Systems: 12000, Utilization: 0.17, Met: true},
		{Systems: 18000, Utilization: 0.26, Met: true},
		{Systems: 24000, Utilization: 0.37, Met: true},
		{Systems: 36000, Utilization: 0.23, Met: false},
	}
	if got, ok := TargetFromSteps(cut); !ok || !approx(got, 0.37) {
		t.Errorf("target %v with a cut-short step, want the busiest step under its fleet (0.37)", got)
	}
	if _, ok := TargetFromSteps([]StepPoint{{Systems: 3000, Utilization: 0.9}}); ok {
		t.Error("no step met its deadline, yet a target was measured")
	}
	// Every step held: where the queue falls late is not found yet, and
	// the busiest step is only a floor, not a target.
	if _, ok := TargetFromSteps(steps[:2]); ok {
		t.Error("no step fell late, yet a target was measured")
	}
}

func TestSystemsReachingFindsWhereAQueueCrossesItsMark(t *testing.T) {
	// u(n) = n / 10000: 0.5 at 5000 systems, 1 at 10000.
	lin := func(n float64) float64 { return n / 10000 }
	if n := SystemsReaching(0.5, lin); n != 5000 {
		t.Errorf("0.5 at %d, want 5000", n)
	}
	// A maximum that falls as the fleet grows brings the crossing nearer:
	// arrival 0.01 a system over 150 - 0.005 a system reaches 1 at 10000.
	c, _ := FitMax([]MaxPoint{{Systems: 0, PerSecond: 150}, {Systems: 30000, PerSecond: 0.0001}})
	falls := func(n float64) float64 { return StepUtilization(0.01*n, 150-0.005*n) }
	_ = c
	if n := SystemsReaching(1, falls); n < 9999 || n > 10000 {
		t.Errorf("1 at %d, want 10000", n)
	}
	if n := SystemsReaching(0.5, func(float64) float64 { return 0.6 }); n != 0 {
		t.Errorf("a fixed load past the mark reaches it at %d, want 0", n)
	}
	if n := SystemsReaching(0.5, func(float64) float64 { return 0.1 }); n != 0 {
		t.Errorf("a load that never grows to the mark reaches it at %d, want 0 (cannot be said)", n)
	}
}
