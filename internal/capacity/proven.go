package capacity

import "strings"

// ForecastNotProven is why the evaluation queue's forecast is left out: a
// review found a unit-cost forecast of the rule evaluation worker can be 3 to
// 5 times wrong on a small fleet, and none has passed an accuracy check yet
// (#3612). It is the reason the API and the page show in its place.
const ForecastNotProven = "not proven: the forecast has not passed its accuracy check"

// ForecastWithheld reports whether the forecast of q is hidden until it is
// proven (#3613): the evaluation queue and its per-kind rows. Every other
// queue's forecast stands.
func ForecastWithheld(q Queue) bool {
	return q == QueueEvaluation || strings.HasPrefix(string(q), string(QueueEvaluation)+":")
}

// Proven is the model's answer with what is not proven left out. The model
// still prices the evaluation queue, because the bench reads that price to
// check it (#3612); what a reader sees leaves out the forecast, how many
// systems it says fit (full at, late at, systems per server), the scale
// action and the bottleneck it drives, its gap in the plan, and the server
// cores that lean on it, each with the reason. A measured figure (the
// actual utilization, the backlog, the target the bench measured) is not
// touched, and neither is any other queue. It never changes its input.
func Proven(f Forecast) Forecast {
	at := -1
	for i, r := range f.Queues {
		if r.Queue == QueueEvaluation && r.Calibrated {
			at = i
		}
	}
	if at < 0 {
		return f
	}
	out := f
	out.Queues = append([]QueueResult(nil), f.Queues...)
	e := &out.Queues[at]
	e.Withheld = ForecastNotProven
	e.FullAtSystems, e.LateAtSystems, e.FullAtLeast, e.LateAtLeast = 0, 0, false, false
	e.Action = ScaleNone

	// The bottleneck is the queue whose forecast is shown that is nearest
	// its target.
	bi := -1
	for i, r := range out.Queues {
		if r.Withheld == "" && r.Calibrated && r.CountedIn == "" && r.Forecast > 0 &&
			(bi < 0 || r.Forecast/r.Target > out.Queues[bi].Forecast/out.Queues[bi].Target) {
			bi = i
		}
	}
	out.Bottleneck, out.EvaluationsPerSecondCeiling = "", 0
	for i := range out.Queues {
		out.Queues[i].Bottleneck = i == bi
	}
	if bi >= 0 {
		out.Bottleneck = out.Queues[bi].Queue
		out.EvaluationsPerSecondCeiling = out.EvaluationsPerSecond / out.Queues[bi].Forecast
	}

	out.SystemsPerServer, out.SystemsPerServerAtLeast = 0, false

	out.Plan.Gaps = nil
	for _, g := range f.Plan.Gaps {
		if !ForecastWithheld(g.Queue) {
			out.Plan.Gaps = append(out.Plan.Gaps, g)
		}
	}
	out.Plan.Fits = len(out.Plan.Gaps) == 0
	out.Plan.ServerCores, out.Plan.ServerCoresWithheld = 0, ForecastNotProven

	out.Roles = append([]RoleSize(nil), f.Roles...)
	for i := range out.Roles {
		if r := &out.Roles[i]; r.Role == RoleServer && r.CoresState == FigureCalibrated {
			r.Cores, r.CoresState, r.CoresReason = 0, FigureNotProven, ForecastNotProven
		}
	}
	return out
}
