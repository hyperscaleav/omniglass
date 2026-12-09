package capacity

import (
	"math"
	"testing"
)

func approx(a, b float64) bool { return math.Abs(a-b) <= 1e-6*math.Max(1, math.Abs(b)) }

func TestFitMaxIsALineThroughThePoints(t *testing.T) {
	// The pipeline's worker loses time to the sweep as the fleet grows, so
	// its maximum falls in a straight line: 150 at none, 5 fewer a thousand.
	pts := []MaxPoint{{Systems: 3000, PerSecond: 135, Reached: true}, {Systems: 6000, PerSecond: 120, Reached: true}, {Systems: 12000, PerSecond: 90, Reached: true}}
	c, ok := FitMax(pts)
	if !ok {
		t.Fatal("three points fit no line")
	}
	if !approx(c.Intercept, 150) || !approx(c.PerSystem, -0.005) {
		t.Fatalf("line %+v, want 150 - 0.005 a system", c)
	}
	for _, p := range pts {
		if !approx(c.At(p.Systems), p.PerSecond) {
			t.Errorf("at %d systems %.3f, want %.3f", p.Systems, c.At(p.Systems), p.PerSecond)
		}
	}
	if got := c.At(40000); got != 0 {
		t.Errorf("past where the line crosses zero it reads %.3f, want 0", got)
	}
}

func TestFitMaxHoldsOneMeasurementFlat(t *testing.T) {
	c, ok := FitMax([]MaxPoint{{Systems: 3000, PerSecond: 80, Reached: true}})
	if !ok || c.At(100) != 80 || c.At(50000) != 80 {
		t.Fatalf("one point: %+v ok %v, want 80 at every size", c, ok)
	}
	if _, ok := FitMax(nil); ok {
		t.Error("no points fit a line")
	}
	if _, ok := FitMax([]MaxPoint{{Systems: 3000, PerSecond: 0}}); ok {
		t.Error("a maximum of zero is no measurement")
	}
}

func TestFitMaxNeverPromisesMoreThanItMeasured(t *testing.T) {
	// A line that rises with the fleet (noise, or a queue whose batches fill)
	// is not carried past the largest fleet measured, nor below the smallest
	// where it falls: outside the measured sizes it holds the end it had.
	c, _ := FitMax([]MaxPoint{{Systems: 3000, PerSecond: 2000}, {Systems: 6000, PerSecond: 2300}})
	if got, want := c.At(12000), c.At(6000); !approx(got, want) {
		t.Errorf("past the largest fleet %.1f, want it held at %.1f", got, want)
	}
	if got := c.At(1000); got >= c.At(3000) || got <= 0 {
		t.Errorf("under the smallest fleet a rising line reads %.1f: it may fall there, as it did", got)
	}
	f, _ := FitMax([]MaxPoint{{Systems: 3000, PerSecond: 135}, {Systems: 6000, PerSecond: 120}})
	if got, want := f.At(100), f.At(3000); !approx(got, want) {
		t.Errorf("under the smallest fleet a falling line reads %.1f, want it held at %.1f", got, want)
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

func TestMeasuredTargetIsTheBusiestStepThatMetItsDeadline(t *testing.T) {
	c, _ := FitMax([]MaxPoint{{Systems: 3000, PerSecond: 100, Reached: true}})
	steps := []StepLoad{
		{Systems: 3000, ArrivalPerSecond: 25, DelayRatio: 0.3},
		{Systems: 6000, ArrivalPerSecond: 55, DelayRatio: 0.8},
		{Systems: 12000, ArrivalPerSecond: 95, DelayRatio: 1.4},
	}
	got, ok := MeasuredTarget(steps, c)
	if !ok || !approx(got, 0.55) {
		t.Fatalf("target %v ok %v, want 0.55: the busiest step whose p99 delay met its deadline", got, ok)
	}
	// A step that fell late at a lower utilization than one that held caps
	// the target under it: a busier step that held does not hide it.
	steps = append(steps, StepLoad{Systems: 4000, ArrivalPerSecond: 40, DelayRatio: 1.1})
	if got, _ := MeasuredTarget(steps, c); got >= 0.4 || got < 0.25 {
		t.Errorf("target %v with a late step at 0.40, want the busiest held step under it (0.25)", got)
	}
	if _, ok := MeasuredTarget([]StepLoad{{Systems: 3000, ArrivalPerSecond: 90, DelayRatio: 2}}, c); ok {
		t.Error("no step met its deadline, yet a target was measured")
	}
	if _, ok := MeasuredTarget(steps, MaxCurve{}); ok {
		t.Error("no maximum measured, yet a target was")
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
	c := MaxCurve{Intercept: 150, PerSystem: -0.005, lo: 0, hi: 1e9}
	falls := func(n float64) float64 { return StepUtilization(0.01*n, c.At(int(n))) }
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
