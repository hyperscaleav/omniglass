package capacity

import "math"

// Queue names one place work waits for a bounded set of workers. Its string
// value is the stable key used in platform metrics, the API and the page.
type Queue string

// The five queues measured first (epic #3281 ruling, 2026-12-07).
const (
	// QueueIngest is the telemetry ingest path: samples arriving from drivers
	// and outposts. Arrival is samples per second; service time is the time to
	// accept one sample into storage.
	QueueIngest Queue = "ingest"
	// QueueEvaluation is rule evaluation. It is reported once per rule kind
	// (see EvaluationQueue), because a window rule and a threshold rule cost
	// very different amounts. Arrival is evaluations per second; workers are
	// the evaluation goroutines held by the partitions this node holds.
	QueueEvaluation Queue = "evaluation"
	// QueueCalcTick is the calculation tick: derived values recomputed on a
	// timer. Arrival is ticks per second; service time is one tick's duration.
	QueueCalcTick Queue = "calc_tick"
	// QueueSweep is the sweep: every SweepTickSeconds one pass over the
	// component event rules' streaks held for their sustain, promoting the
	// ones that came due. Arrival is passes per second; service time is one
	// pass, which grows with the systems it covers. It runs on one server and
	// is not split between servers today (#3218). The model forecasts it; it
	// has no live reporter yet.
	QueueSweep Queue = "sweep"
	// QueueOutbox is the outbox and notification worker: rows waiting to be
	// delivered outward. Arrival is rows enqueued per second.
	QueueOutbox Queue = "outbox"
	// QueueDatabasePool is the database connection pool. Workers are the pool's
	// connection limit; service time is how long a connection is held per use.
	QueueDatabasePool Queue = "database_pool"
)

// Queues named on the capacity page but not measured yet. They are constants
// so the page can list them as "not measured yet" rather than omit them; a
// reading of one of these is never produced until its slice lands.
const (
	// QueueWorklistPool is the worklist pool. Not measured yet.
	QueueWorklistPool Queue = "worklist_pool"
	// QueueOutpostPoll is the outpost poll pools. Not measured yet; outposts
	// belong to #3263.
	QueueOutpostPoll Queue = "outpost_poll"
)

// Measured returns the queues that have a reporter, in the order the page
// lists them. Evaluation appears once; per-kind readings carry the kind in
// their own key (EvaluationQueue).
func Measured() []Queue {
	return []Queue{QueueIngest, QueueEvaluation, QueueCalcTick, QueueOutbox, QueueDatabasePool}
}

// NotMeasured returns the queues the page lists as not measured yet.
func NotMeasured() []Queue {
	return []Queue{QueueWorklistPool, QueueOutpostPoll}
}

// EvaluationQueue is the evaluation queue for one rule kind, for example
// "evaluation:threshold". An empty kind yields QueueEvaluation itself.
func EvaluationQueue(ruleKind string) Queue {
	if ruleKind == "" {
		return QueueEvaluation
	}
	return QueueEvaluation + ":" + Queue(ruleKind)
}

// UtilizationFloor is the lowest utilization at which a live reading may be
// used to extrapolate a ceiling (ruled 2026-12-05: 10 percent). Below it the
// measured service time is dominated by noise and idle gaps, so the model
// falls back to the calibrated reference table instead of dividing a tiny
// number.
const UtilizationFloor = 0.10

// QueueReading is one queue measured over one window.
//
// The three inputs are the whole of queueing arithmetic the model needs:
// work arrives, each item takes service time on one worker, and a fixed
// number of workers drain the queue in parallel.
type QueueReading struct {
	Queue Queue
	// ArrivalPerSecond is items entering the queue per second over the window.
	ArrivalPerSecond float64
	// ServiceSeconds is the mean time one worker spends on one item, queueing
	// time excluded.
	ServiceSeconds float64
	// Workers is how many items can be served at once. It bounds throughput at
	// Workers / ServiceSeconds items per second.
	Workers int
}

// Utilization is ArrivalPerSecond x ServiceSeconds / Workers: the fraction of
// worker time the queue is busy. See Utilization.
func (r QueueReading) Utilization() float64 {
	return Utilization(r.ArrivalPerSecond, r.ServiceSeconds, r.Workers)
}

// AboveFloor reports whether the reading is busy enough to extrapolate a
// ceiling from (Utilization >= UtilizationFloor).
func (r QueueReading) AboveFloor() bool {
	return r.Utilization() >= UtilizationFloor
}

// Utilization returns arrival x service / workers.
//
//   - 0 means idle; 1 means every worker is busy all the time; above 1 means
//     work arrives faster than the workers can serve it and the queue grows
//     without bound (saturation). Values above 1 are returned as they are, so
//     a forecast can say how far over it would be.
//   - Negative or NaN arrival or service is treated as 0 (nothing measured).
//   - With no workers, any load is saturated beyond measure and returns +Inf;
//     no load returns 0.
func Utilization(arrivalPerSecond, serviceSeconds float64, workers int) float64 {
	a, s := nonNegative(arrivalPerSecond), nonNegative(serviceSeconds)
	load := a * s
	if workers <= 0 {
		if load == 0 {
			return 0
		}
		return math.Inf(1)
	}
	return load / float64(workers)
}

// Headroom returns the unused fraction of a queue's capacity, 1 - utilization,
// floored at 0: a saturated queue has no headroom, not negative headroom. A
// NaN utilization returns 0, the conservative answer.
func Headroom(utilization float64) float64 {
	if math.IsNaN(utilization) {
		return 0
	}
	return math.Max(0, 1-utilization)
}

// HeadroomTo is the room a queue has before its target: target -
// utilization, floored at 0. A NaN utilization returns 0.
func HeadroomTo(utilization, target float64) float64 {
	if math.IsNaN(utilization) {
		return 0
	}
	return math.Max(0, target-utilization)
}

// IsPipeline reports whether q is one of the evaluation pipeline's queues:
// evaluation (and its per-kind rows), the calc tick and the sweep. They
// share one worker on one server.
func IsPipeline(q Queue) bool {
	switch {
	case q == QueueEvaluation, q == QueueCalcTick, q == QueueSweep:
		return true
	}
	return len(q) > len(QueueEvaluation)+1 && q[:len(QueueEvaluation)+1] == QueueEvaluation+":"
}

// FallbackTargetFor is the target q is sized to while the bench has measured
// no target for it: FallbackPipelineTarget for the pipeline's queues,
// FallbackTarget for every other. These are hand-picked, not measured; a
// measured target replaces them (SizingCosts.targetFor).
func FallbackTargetFor(q Queue) float64 {
	if IsPipeline(q) {
		return FallbackPipelineTarget
	}
	return FallbackTarget
}

// FallbackScaleThresholdFor is the forecast at which q gets a scale action
// while it has no measured target: FallbackPipelineScaleThreshold for the
// pipeline's queues, ScaleThreshold for every other.
func FallbackScaleThresholdFor(q Queue) float64 {
	if IsPipeline(q) {
		return FallbackPipelineScaleThreshold
	}
	return ScaleThreshold
}

func nonNegative(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	return v
}
