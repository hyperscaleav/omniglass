package evalbench

import (
	"math"
	"time"
)

// The saturation mode (#3281, #3353): the check on the capacity model. At a
// fleet size it drives the server's queues harder and harder (the stream
// stepped more than one of its seconds each wall second, ingest on the
// server's four landing slots) and reads, each second, what each queue
// completed and how deep its backlog stood. A queue keeps up while its
// backlog holds; at the first level where its backlog grows it is busy all
// the time, and what it completes there is the most it can: its measured
// maximum. The model's 100 percent, priced from measured units, is held to it.

// The queues the saturation mode reads, by the capacity model's names.
const (
	// QueueEvaluation is the evaluation pipeline's one worker as a whole:
	// items are evaluations, its backlog the due and pending marks.
	QueueEvaluation = "evaluation"
	// QueueIngest is the landing slots: items are samples, its backlog the
	// samples handed to the slots and not yet landed.
	QueueIngest = "ingest"
	// QueueDatabase is the database: items are seconds of database time,
	// its backlog the sessions waiting on a lock.
	QueueDatabase = "database_pool"
)

// saturationQueues are the queues a level reads, in the report's order.
var saturationQueues = []string{QueueEvaluation, QueueIngest, QueueDatabase}

// backlogFloor is how many items a queue's backlog may grow by over a level
// and still count as holding: a batch's worth for the pipeline and ingest,
// two waiting sessions for the database. Under it the growth is items in
// flight, not a queue falling behind.
var backlogFloor = map[string]float64{QueueEvaluation: 200, QueueIngest: 500, QueueDatabase: 2}

// backlogShare is the share of what a queue completed over a level its
// backlog may grow by and still count as holding.
const backlogShare = 0.05

// defaultSaturationWarmup is the seconds of a level left out of its figures
// while the queues fill from the prime.
const defaultSaturationWarmup = 15

// SaturationLevel is one level of the drive: the stream at Pace of its
// seconds a wall second, and what each queue did.
type SaturationLevel struct {
	Pace    float64      `json:"pace"`
	Seconds float64      `json:"seconds"`
	Queues  []LevelQueue `json:"queues"`
	Aborted string       `json:"aborted,omitempty"`
}

// LevelQueue is one queue at one level: the items a second it completed,
// how fast its backlog grew, its mean depth, and whether it held.
type LevelQueue struct {
	Queue         string  `json:"queue"`
	CompletedPerS float64 `json:"completed_per_s"`
	BacklogPerS   float64 `json:"backlog_per_s"`
	BacklogMean   float64 `json:"backlog_mean"`
	Bounded       bool    `json:"bounded"`
}

// QueueMax is a queue's measured maximum at one fleet size. Reached is true
// when a level made its backlog grow; false, the queue kept up at every
// level, and it does at least PerS.
type QueueMax struct {
	Queue   string  `json:"queue"`
	Unit    string  `json:"unit"`
	PerS    float64 `json:"per_s"`
	Reached bool    `json:"reached"`
}

// SaturationFleet is the drive at one fleet size.
type SaturationFleet struct {
	Systems int               `json:"systems"`
	Levels  []SaturationLevel `json:"levels"`
	Max     []QueueMax        `json:"max"`
	Failed  string            `json:"failed,omitempty"`
}

// SaturationResult is one candidate's drive at each fleet size.
type SaturationResult struct {
	Candidate string            `json:"candidate"`
	Replicas  int               `json:"replicas"`
	Fleets    []SaturationFleet `json:"fleets"`
}

// queueUnits are what one item of each queue is.
var queueUnits = map[string]string{QueueEvaluation: "evaluations", QueueIngest: "samples", QueueDatabase: "database seconds"}

// probePoint is one second's reading during a level: at is seconds from the
// level's start; counts the items each queue had completed so far, backlogs
// each queue's depth then.
type probePoint struct {
	at       float64
	counts   map[string]float64
	backlogs map[string]float64
}

// slope is the least-squares slope of ys over xs, 0 with fewer than two.
func slope(xs, ys []float64) float64 {
	n := float64(len(xs))
	if len(xs) < 2 || len(xs) != len(ys) {
		return 0
	}
	var sx, sy float64
	for i := range xs {
		sx += xs[i]
		sy += ys[i]
	}
	mx, my := sx/n, sy/n
	var sxx, sxy float64
	for i := range xs {
		sxx += (xs[i] - mx) * (xs[i] - mx)
		sxy += (xs[i] - mx) * (ys[i] - my)
	}
	if sxx == 0 {
		return 0
	}
	return sxy / sxx
}

// levelQueue reads queue q from a level's probes, the first skip left out:
// the items a second it completed (the slope of its count), how fast its
// backlog grew, and whether it held (grew by no more than its floor or
// backlogShare of what it completed over the span).
func levelQueue(q string, pts []probePoint, skip int) LevelQueue {
	if skip >= len(pts) {
		skip = 0
	}
	pts = pts[skip:]
	var xs, done, depth []float64
	mean := 0.0
	for _, p := range pts {
		xs = append(xs, p.at)
		done = append(done, p.counts[q])
		depth = append(depth, p.backlogs[q])
		mean += p.backlogs[q]
	}
	lq := LevelQueue{Queue: q}
	if len(pts) == 0 {
		return lq
	}
	span := xs[len(xs)-1] - xs[0]
	lq.CompletedPerS, lq.BacklogPerS = round4(slope(xs, done)), round4(slope(xs, depth))
	lq.BacklogMean = round2(mean / float64(len(pts)))
	lq.Bounded = backlogHolds(q, lq.BacklogPerS, lq.CompletedPerS, span)
	return lq
}

// backlogAllowed is how many items queue q's backlog may grow by over span
// seconds, completing completedPerS a second, and still hold: its floor or
// backlogShare of what it completed, whichever is more. The saturation and
// capacity modes both read a backlog by it.
func backlogAllowed(q string, completedPerS, span float64) float64 {
	return math.Max(backlogFloor[q], backlogShare*completedPerS*span)
}

// backlogHolds is whether a backlog growing slopePerS a second over span
// seconds holds (backlogAllowed).
func backlogHolds(q string, slopePerS, completedPerS, span float64) bool {
	return slopePerS*span <= backlogAllowed(q, completedPerS, span)
}

// maximumOf is queue q's measured maximum over the levels, in order: the
// most it completed at any level up to and including the first whose backlog
// grew (reached), or over them all when none did.
func maximumOf(q string, levels []SaturationLevel) (float64, bool) {
	most := 0.0
	for _, l := range levels {
		for _, lq := range l.Queues {
			if lq.Queue != q {
				continue
			}
			most = math.Max(most, lq.CompletedPerS)
			if !lq.Bounded {
				return most, true
			}
		}
	}
	return most, false
}

// everyQueueGaveOut reports whether the pipeline's and ingest's backlogs
// have each grown at some level: driving harder says no more about them.
func everyQueueGaveOut(levels []SaturationLevel) bool {
	for _, q := range []string{QueueEvaluation, QueueIngest} {
		if _, reached := maximumOf(q, levels); !reached {
			return false
		}
	}
	return true
}

// streamSecondsAt is the stream seconds, [from, to), wall second w lands at
// pace stream seconds a wall second.
func streamSecondsAt(pace float64, w int) [2]int {
	if pace <= 0 {
		pace = 1
	}
	return [2]int{int(math.Floor(pace*float64(w) + 1e-9)), int(math.Floor(pace*float64(w+1) + 1e-9))}
}

// StepQueue is one capacity step as one queue saw it: the items a second
// that arrived, its p99 delay against its deadline (the phase furthest past
// its own, for the pipeline), reported, and whether it kept up under the
// step's verdict (queueHeld, #3454): Met reads the backlog and the outcomes,
// not the delay.
type StepQueue struct {
	Queue       string  `json:"queue"`
	ArrivalPerS float64 `json:"arrival_per_s"`
	Phase       string  `json:"phase"`
	DelayP99Ms  float64 `json:"delay_p99_ms"`
	DeadlineMs  float64 `json:"deadline_ms"`
	DelayRatio  float64 `json:"delay_ratio"`
	Met         bool    `json:"met"`
}

// stepQueues reads a capacity step's queues: the pipeline (its evaluations
// a second, and the calc tick's or the steady sweep's p99, whichever is
// further past its tick) and ingest (its samples a second, and its start's
// p99 against its second).
func stepQueues(c Candidate, cfg Config, f stepFacts) []StepQueue {
	sq := func(q string, arrival float64, lags ...phaseLag) StepQueue {
		var worst phaseLag
		for _, l := range lags {
			if l.budget > 0 && (worst.budget == 0 || l.ratio() > worst.ratio()) {
				worst = l
			}
		}
		out := StepQueue{Queue: q, ArrivalPerS: arrival, Phase: worst.phase, DelayP99Ms: round2(durMs(worst.p99)), DeadlineMs: durMs(worst.budget)}
		if worst.budget > 0 {
			out.DelayRatio = round4(worst.ratio())
		}
		out.Met = queueHeld(q, f)
		return out
	}
	lags := lagsOf(c, cfg)
	return []StepQueue{
		sq(QueueEvaluation, c.EvalsPerS, lags[0], lags[1]),
		sq(QueueIngest, c.SamplesPerS, lags[2]),
	}
}

// durMs is d in milliseconds.
func durMs(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
