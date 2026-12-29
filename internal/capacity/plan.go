package capacity

import (
	"fmt"
	"math"
)

// Plan is the deployment that brings every calibrated server and database
// queue under its target (QueueResult.Target: measured on the bench, else the
// named fallback), the answer to a queue the forecast marks for
// scaling. It names the servers, the cores each needs, the database's cores
// and the pool each server opens. A queue that more servers cannot bring
// under is a Gap, with the reason in plain words, never a size that hides it.
type Plan struct {
	// Servers is how many servers carry the ingest at its target; at
	// least 1.
	Servers int
	// ServerCores is the cores each server needs: its share of the ingest,
	// plus the evaluation pipeline, which one server runs whole.
	ServerCores int
	// ServerCoresWithheld is the reason ServerCores is left out (0), empty
	// when it is shown: it leans on the evaluation forecast, which is not
	// proven (see Proven).
	ServerCoresWithheld string
	// DatabaseCores is the database host's cores for its time a second at
	// CPUTargetUtilization (an estimate); 0 while the database costs are not measured.
	DatabaseCores int
	// DatabaseWithheld is the reason DatabaseCores and DatabasePoolPerServer
	// are left out (0), empty when they are shown: the database's time leans
	// on the evaluation costs, whose forecast is not proven (see Proven).
	DatabaseWithheld string
	// DatabasePoolPerServer is the connections each server's pool opens, so
	// the servers together can keep every database core busy: at least the
	// deployment's own pool.
	DatabasePoolPerServer int
	// Fits is true when the plan brings every calibrated queue under
	// its target, so there is no Gap.
	Fits bool
	// Gaps are the queues the plan cannot bring under by adding servers.
	Gaps []PlanGap
}

// PlanGap is one queue more servers do not bring under its target.
type PlanGap struct {
	Queue Queue
	// Forecast is the queue's utilization under the deployment asked about.
	Forecast float64
	// WorkersNeeded is the workers that would serve it at its target; WorkersNow is the workers it has.
	WorkersNeeded int
	WorkersNow    int
	// Why says, in plain words, why adding servers does not help.
	Why string
}

// PipelineOneServerWhy is why the evaluation queue and the calc tick are a
// Gap rather than a server count, under a target of target: the pipeline
// runs on one worker, and more servers do not split it yet.
func PipelineOneServerWhy(target float64) string {
	return fmt.Sprintf("Rule evaluation runs on one worker on one server, and more servers do not split it until evaluation is held per system (#3218), so adding servers does not bring it under its target of %s.", percent(target))
}

// SweepOneServerWhy is why the sweep is a Gap: one pass at a time, on one
// server, every SweepTickSeconds.
func SweepOneServerWhy(target float64) string {
	return fmt.Sprintf("The sweep runs one pass every 5 seconds on one server, and more servers do not split it until evaluation is held per system (#3218), so adding servers does not bring it under its target of %s.", percent(target))
}

// percent is a utilization in whole percent, "60%".
func percent(u float64) string { return fmt.Sprintf("%.0f%%", 100*u) }

// PlanFor is the deployment that brings each calibrated queue under
// its target (QueueResult.Target), from the queues' forecasts under dep and the load
// behind them: ingestCores and pipelineCores are the server CPU, in cores,
// of landing the samples and of the evaluation pipeline (its evaluations and
// calc tick); databaseSeconds is the database's time a second, 0 while it is
// not measured.
//
// The ingest is split between servers, so the servers are the ingest's
// forecast over the target, rounded up. The evaluation pipeline and the
// sweep are not: one server runs all of each (the pipeline on
// dep.EvaluatorConcurrency workers, the sweep one pass at a time), so either
// over the target is a Gap that names the workers it needs. The
// database is one host: its cores are its time over the target, and each
// server's pool is large enough that the servers' pools together reach every
// core. Pure.
func PlanFor(queues []QueueResult, ingestCores, pipelineCores, databaseSeconds float64, dep Deployment) Plan {
	p := Plan{Servers: 1, DatabasePoolPerServer: max(dep.DatabasePoolMax, 0)}
	for _, q := range queues {
		if !q.Calibrated || q.CountedIn != "" {
			continue
		}
		if !positive(q.Target) {
			q.Target = FallbackTargetFor(q.Queue)
		}
		switch q.Queue {
		case QueueIngest:
			p.Servers = max(p.Servers, roundUp(q.Forecast/q.Target))
		case QueueEvaluation, QueueCalcTick:
			if q.Forecast <= q.Target {
				continue
			}
			p.Gaps = append(p.Gaps, pipelineGap(q.Queue, q.Forecast, q.Target, dep))
		case QueueSweep:
			if q.Forecast <= q.Target {
				continue
			}
			p.Gaps = append(p.Gaps, PlanGap{
				Queue: q.Queue, Forecast: q.Forecast, WorkersNow: 1,
				WorkersNeeded: max(2, roundUp(q.Forecast/q.Target)),
				Why:           SweepOneServerWhy(q.Target),
			})
		case QueueDatabasePool:
			p.DatabaseCores = coresFor(databaseSeconds)
		}
	}
	p.ServerCores = coresFor(nonNegative(ingestCores)/float64(p.Servers) + nonNegative(pipelineCores))
	if p.DatabaseCores > 0 {
		p.DatabasePoolPerServer = max(p.DatabasePoolPerServer, roundUp(float64(p.DatabaseCores)/float64(p.Servers)))
	}
	p.Fits = len(p.Gaps) == 0
	return p
}

// pipelineGap is the Gap of a pipeline queue (the evaluation queue or the
// calc tick) whose forecast is over its target: the workers it has on its one
// server, and the workers that would bring it under.
func pipelineGap(q Queue, forecast, target float64, dep Deployment) PlanGap {
	now := max(dep.EvaluatorConcurrency, 1)
	return PlanGap{
		Queue: q, Forecast: forecast, WorkersNow: now,
		WorkersNeeded: max(now+1, roundUp(forecast*float64(now)/target)),
		Why:           PipelineOneServerWhy(target),
	}
}

// roundUp is the whole number at or above v, at least 1; a tiny float error
// over a whole number does not add one.
func roundUp(v float64) int {
	if !positive(v) {
		return 1
	}
	return max(1, int(math.Ceil(v-1e-9)))
}
