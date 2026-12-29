package capacity

import "strings"

// ForecastNotProven is why a forecast is left out because it has not passed
// an accuracy check: a review found the unit-cost forecast of the rule
// evaluation worker can be 3 to 5 times wrong on a small fleet (#3612), so
// that figure, and the database pool's and the server CPU's that lean on its
// costs, are never shown. The evaluation queue's range takes its place only
// when the phase model's held-out verdict is proven (EvaluationGate). It is
// the reason the API and the page show in its place.
const ForecastNotProven = "not proven: the forecast has not passed its accuracy check"

// ForecastWithheld reports whether the forecast of q is hidden until it is
// proven (#3613): the evaluation queue and its per-kind rows, and the two
// resource queues that lean on the evaluation unit costs, the database pool
// and the server CPU. The ingest queue, the calc tick, the sweep and the
// outbox keep theirs.
func ForecastWithheld(q Queue) bool {
	return q == QueueEvaluation || q == QueueDatabasePool || q == QueueServerCPU ||
		strings.HasPrefix(string(q), string(QueueEvaluation)+":")
}

// Proven is the model's answer with what is not proven left out. The model
// still prices the evaluation queue, because the bench reads that price to
// check it (#3612); what a reader sees leaves out the forecast, how many
// systems it says fit (full at, late at, systems per server), the scale
// action and the bottleneck it drives,
// the reference ceiling, its gap in the plan, and the server
// cores that lean on it, each with the reason. A measured figure (the
// actual utilization, the backlog, the target the bench measured) is not
// touched, and neither is any other queue. It never changes its input.
func Proven(f Forecast) Forecast {
	hidden := false
	for _, r := range f.Queues {
		hidden = hidden || (ForecastWithheld(r.Queue) && r.Calibrated)
	}
	if !hidden {
		return f
	}
	out := f
	out.Queues = append([]QueueResult(nil), f.Queues...)
	for i := range out.Queues {
		if e := &out.Queues[i]; ForecastWithheld(e.Queue) && e.Calibrated {
			e.Withheld = ForecastNotProven
			e.FullAtSystems, e.LateAtSystems, e.FullAtLeast, e.LateAtLeast = 0, 0, false, false
			e.Action = ScaleNone
		}
	}

	// The bottleneck is the queue whose forecast is shown that is nearest
	// its target.
	bi := -1
	for i, r := range out.Queues {
		if r.Withheld == "" && r.Calibrated && r.CountedIn == "" && r.Forecast > 0 &&
			(bi < 0 || r.Forecast/r.Target > out.Queues[bi].Forecast/out.Queues[bi].Target) {
			bi = i
		}
	}
	// The calibrated reference ceiling is the arrival a second at which
	// the bottleneck fills, read from a forecast: it is left out too. The
	// live ceiling, from a measured utilization, stands.
	out.Bottleneck, out.EvaluationsPerSecondCeiling = "", 0
	out.ReferencePerSecond, out.ReferenceUnit = 0, ""
	for i := range out.Queues {
		out.Queues[i].Bottleneck = i == bi
	}
	if bi >= 0 {
		out.Bottleneck = out.Queues[bi].Queue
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
	// The database's cores and each server's pool come from its time a
	// second, which leans on the evaluation costs.
	if f.Plan.DatabaseCores > 0 {
		out.Plan.DatabaseCores, out.Plan.DatabasePoolPerServer, out.Plan.DatabaseWithheld = 0, 0, ForecastNotProven
	}

	out.Roles = append([]RoleSize(nil), f.Roles...)
	for i := range out.Roles {
		if r := &out.Roles[i]; (r.Role == RoleServer || r.Role == RoleDatabase) && r.CoresState == FigureCalibrated {
			r.Cores, r.CoresState, r.CoresReason = 0, FigureNotProven, ForecastNotProven
		}
	}
	return out
}
