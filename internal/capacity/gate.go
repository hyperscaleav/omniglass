package capacity

import "math"

// The gate (#3621): the evaluation queue's forecast is the install's catalog
// priced as a range by the phase model (#3619), and a reader sees it only
// when that model was measured on the evaluation code the binary was built
// from (#3620, the hash the build stamps),
// passed its held-out check (the verdict capacitygen writes) and the range
// could be priced. The old single figure, the bench's
// evaluations per system times a unit cost, no longer drives the evaluation
// row: not its forecast, not where it fills, not the bottleneck.
//
// Pure: no I/O, no clock.

// ForecastNotPriced is why the evaluation queue's forecast is left out when
// there is no range to show: the cost table has no phase model, the model
// has no rate bounds to price at, the install's catalog was not read or
// could not be priced, or the install has a system built to no standard,
// whose own slots and rules the range does not price yet (#4227). It is the reason the API and the page show in its
// place, as ForecastNotProven is for a model that failed its check.
const ForecastNotPriced = "not priced: the cost model could not price this install's rules"

// ForecastStale is why the evaluation queue's forecast is left out when the
// phase model was measured on other evaluation code than the binary was built
// from, or the binary does not know its own (#3620): a speedup or a slowdown
// since would price the forecast wrong, so it is hidden until the bench
// measures the code again.
const ForecastStale = "not current: measured on older evaluation code"

// EvaluationCatalog is what the range prices: the install's catalog as the
// capacity read sees it, how many systems are built to each standard, and
// how many to none. A system built to no standard has slots and rules of its
// own the range does not price yet (#4227), so while any exists the range is
// not priced.
type EvaluationCatalog struct {
	Snapshot               CatalogSnapshot
	SystemsByStandard      map[string]int
	SystemsWithoutStandard int
}

// EvaluationGate is why the evaluation forecast is left out, empty when it is
// shown. build is the evaluator hash the binary was stamped with
// (BuildEvaluatorHash). In order: no phase model, or one with no rate bounds
// to price at, is "not priced"; a model not measured on build's evaluation
// code (MeasuredOnBuild, never true for an unstamped binary) is "not
// current", whatever its verdict; a model whose verdict is not proven
// (failed, or never written) is "not proven"; a proven model whose range
// could not be priced is "not priced".
func EvaluationGate(m *PhaseModel, priced bool, build string) string {
	switch {
	case m == nil || len(m.RateBounds) == 0:
		return ForecastNotPriced
	case !MeasuredOnBuild(m, build):
		return ForecastStale
	case m.HeldOut.Verdict != VerdictProven:
		return ForecastNotProven
	case !priced:
		return ForecastNotPriced
	}
	return ""
}

// ShowEvaluationRange is f (already through Proven) with the evaluation
// queue's forecast replaced by the gate's answer, for a binary stamped with
// the evaluator hash build. The range is priced from
// cat by m on dep's per-core speed and carried on the row whenever it was
// priced. Withheld, the row keeps Proven's empty figures and takes the gate's
// reason. Shown, the row reads the range:
//
//   - Forecast is the high end, and the headroom, the scale action and the
//     bottleneck are read from it, since the high end is the busiest the
//     install may be at the rates the bench saw.
//   - Full at and late at are the fewest systems, grown at the install's own
//     mix of standards, at which the high end reaches 100 percent and the
//     target: the earliest the queue may fill or fall late. A size past the
//     largest fleet the bench measured is capped at it and marked "at least".
//   - The plan names the gap the high end makes past the target.
//   - The reference ceiling, which reads the old figure's arrival, is left
//     out when the evaluation queue is the bottleneck.
//
// The database pool and the server CPU still lean on the old unit costs and
// stay as Proven left them. It never changes its input.
func ShowEvaluationRange(f Forecast, m *PhaseModel, build string, cat *EvaluationCatalog, dep Deployment) Forecast {
	i := -1
	for n, r := range f.Queues {
		if r.Queue == QueueEvaluation {
			i = n
		}
	}
	if i < 0 {
		return f
	}
	var p rangePricer
	var r EvaluationRange
	priced := false
	if m != nil && cat != nil && cat.SystemsWithoutStandard == 0 {
		if pr, err := newRangePricer(cat.Snapshot, m.RateBounds, *m, dep.Speed.Ratio); err == nil {
			if rr, err := pr.price(systemCounts(cat.SystemsByStandard, 1)); err == nil {
				p, r, priced = pr, rr, true
			}
		}
	}
	out := f
	out.Queues = append([]QueueResult(nil), f.Queues...)
	e := &out.Queues[i]
	if priced {
		e.ForecastLow, e.ForecastHigh, e.HasRange = r.LowBusy, r.HighBusy, true
	}
	if reason := EvaluationGate(m, priced, build); reason != "" {
		// Proven has already left out what a calibrated row's forecast
		// drives; only the reason changes. An uncalibrated row forecasts
		// nothing to withhold.
		if e.Calibrated {
			e.Withheld = reason
		}
		return out
	}

	e.Withheld, e.Calibrated = "", true
	if !positive(e.Target) {
		e.Target, e.ScaleAt = FallbackTargetFor(QueueEvaluation), FallbackScaleThresholdFor(QueueEvaluation)
	}
	e.Forecast = r.HighBusy
	e.Headroom = HeadroomTo(r.HighBusy, e.Target)
	e.Action = ScaleNone
	if r.HighBusy >= e.ScaleAt {
		e.Action = ScaleOut
	}
	e.FullAtSystems, e.LateAtSystems, e.FullAtLeast, e.LateAtLeast = 0, 0, false, false
	total := 0
	for _, n := range cat.SystemsByStandard {
		total += max(n, 0)
	}
	if total > 0 {
		high := func(n float64) float64 {
			rr, err := p.price(systemCounts(cat.SystemsByStandard, n/float64(total)))
			if err != nil {
				return math.Inf(1)
			}
			return rr.HighBusy
		}
		e.FullAtSystems, e.LateAtSystems = reachAt(1, high), reachAt(e.Target, high)
		if up := out.MeasuredUpTo; up > 0 {
			if e.FullAtSystems > up || e.FullAtSystems < 0 {
				e.FullAtSystems, e.FullAtLeast = up, true
			}
			if e.LateAtSystems > up || e.LateAtSystems < 0 {
				e.LateAtSystems, e.LateAtLeast = up, true
			}
		}
	}

	// The bottleneck is the queue whose forecast is shown that is nearest
	// its target, as Proven reads it, now with the high end in the race.
	prev := out.Bottleneck
	bi := -1
	for n, q := range out.Queues {
		if q.Withheld == "" && q.Calibrated && q.CountedIn == "" && q.Forecast > 0 &&
			(bi < 0 || q.Forecast/q.Target > out.Queues[bi].Forecast/out.Queues[bi].Target) {
			bi = n
		}
	}
	out.Bottleneck = ""
	for n := range out.Queues {
		out.Queues[n].Bottleneck = n == bi
	}
	if bi >= 0 {
		out.Bottleneck = out.Queues[bi].Queue
	}
	if out.Bottleneck != prev || out.Bottleneck == QueueEvaluation {
		out.EvaluationsPerSecondCeiling, out.ReferencePerSecond, out.ReferenceUnit = 0, 0, ""
	}

	out.Plan.Gaps = nil
	for _, g := range f.Plan.Gaps {
		if g.Queue != QueueEvaluation {
			out.Plan.Gaps = append(out.Plan.Gaps, g)
		}
	}
	if r.HighBusy > e.Target {
		out.Plan.Gaps = append(out.Plan.Gaps, pipelineGap(QueueEvaluation, r.HighBusy, e.Target, dep))
	}
	out.Plan.Fits = len(out.Plan.Gaps) == 0
	return out
}

// systemCounts is each standard's systems times scale.
func systemCounts(systems map[string]int, scale float64) map[string]float64 {
	out := make(map[string]float64, len(systems))
	for name, n := range systems {
		out[name] = float64(n) * scale
	}
	return out
}
