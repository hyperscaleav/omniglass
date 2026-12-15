package evalbench

import (
	"fmt"
	"math"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The capacity verdict (#3454): 100 percent means a queue cannot keep up, its
// backlog growing without end; how late an outcome comes is a separate limit,
// the one a person sees. A step holds when neither queue's backlog grew past
// what the saturation mode allows (backlogHolds, the one rule both modes
// read), every outcome came, the stream ran to its end, a scripted burst
// drained, and no kind's outcomes came late by lateFails: past their limit
// beyond their rule's sustain at a tick busier than the busiest step that
// held, or past one and a half times it. How long a calc tick, a sweep or a
// landing took is reported beside it, never a reason a step fails: a rare
// slow tick is a tail, not a queue that cannot keep up.

// lateTicks is how many of the evaluator's ticks an outcome may come past
// the pass that matures it before it counts as late.
const lateTicks = 2

// lateLimit is how late, beyond its rule's sustain, an outcome of kind may
// come: the cadence of the pass that matures it and two ticks more. A
// component event rule's streak matures on the sweep (5 s at the server's
// cadence, so 7 s); a system event rule's streak and a calc rule's value on
// the tick (1 s, so 3 s). An idle server already spends up to one cadence
// of it: a sample waits for the pass that evaluates it, and a streak for the
// pass after its sustain.
func lateLimit(kind storage.EvalKind, calcEvery, sweepEvery int) time.Duration {
	tick := time.Duration(max(calcEvery, 1)) * time.Second
	stage := tick
	if kind == storage.EvalComponentEvent {
		stage = time.Duration(max(sweepEvery, 1)) * time.Second
	}
	return stage + lateTicks*tick
}

// StepBacklog is one queue's backlog over a capacity step's stream, read
// once a second (the saturation mode's probe), the burst's seconds left out:
// where it started and ended, its deepest, how fast it grew, what the queue
// completed a second, and whether it grew past what holding allows.
type StepBacklog struct {
	Queue         string  `json:"queue"`
	Start         float64 `json:"start"`
	End           float64 `json:"end"`
	Max           float64 `json:"max"`
	SlopePerS     float64 `json:"slope_per_s"`
	CompletedPerS float64 `json:"completed_per_s"`
	// SpanS is the seconds read, and Allowed how far it may grow over them
	// and still hold.
	SpanS   float64 `json:"span_s"`
	Allowed float64 `json:"allowed"`
	Grew    bool    `json:"grew"`
}

// backlogQueues are the queues a capacity step reads a backlog of.
var backlogQueues = []string{QueueEvaluation, QueueIngest}

// stepBacklogs reads each of backlogQueues from a step's probes, those at
// seconds in [skipFrom, skipTo) left out (the burst's); none without probes.
func stepBacklogs(pts []probePoint, skipFrom, skipTo float64) []StepBacklog {
	var kept []probePoint
	for _, p := range pts {
		if p.at >= skipFrom && p.at < skipTo {
			continue
		}
		kept = append(kept, p)
	}
	if len(kept) < 2 {
		return nil
	}
	var out []StepBacklog
	for _, q := range backlogQueues {
		var xs, done, depth []float64
		b := StepBacklog{Queue: q}
		for _, p := range kept {
			xs, done, depth = append(xs, p.at), append(done, p.counts[q]), append(depth, p.backlogs[q])
			b.Max = math.Max(b.Max, p.backlogs[q])
		}
		span := xs[len(xs)-1] - xs[0]
		b.Start, b.End, b.SpanS = depth[0], depth[len(depth)-1], round2(span)
		b.SlopePerS, b.CompletedPerS = round4(slope(xs, depth)), round4(slope(xs, done))
		b.Allowed = round2(backlogAllowed(q, b.CompletedPerS, span))
		b.Grew = !backlogHolds(q, b.SlopePerS, b.CompletedPerS, span)
		out = append(out, b)
	}
	return out
}

// KindLateness is how late one kind's outcomes came beyond the sustain their
// rule asks (the latency from the sample's commit, less the sustain), its
// limit (lateLimit), the outcomes that never came, and whether it met it.
type KindLateness struct {
	Kind       storage.EvalKind `json:"kind"`
	Lateness   Latency          `json:"lateness"`
	LimitMs    float64          `json:"limit_ms"`
	Unresolved int              `json:"unresolved"`
	Met        bool             `json:"met"`
}

// latenessOf is each kind's lateness, read from late (each outcome's
// lateness by kind) and unresolved, against its limit.
func latenessOf(late map[storage.EvalKind][]time.Duration, unresolved map[storage.EvalKind]int, calcEvery, sweepEvery int) []KindLateness {
	var out []KindLateness
	for _, k := range storage.EvalKinds() {
		kl := KindLateness{Kind: k, Lateness: Summarize(late[k]), LimitMs: durMs(lateLimit(k, calcEvery, sweepEvery)), Unresolved: unresolved[k]}
		kl.Met = kl.Unresolved == 0 && kl.Lateness.P99Ms <= kl.LimitMs
		out = append(out, kl)
	}
	return out
}

// stepFacts are what a step's verdict reads: its backlogs, its lateness,
// its stream and burst, how busy its tick was, and how busy the busiest step
// that held before it in the same run was (0 when none did).
type stepFacts struct {
	backlogs []StepBacklog
	lateness []KindLateness
	aborted  string
	burst    *SweepBurst
	tickBusy float64
	heldBusy float64
}

// lateHardShare is how far past its limit, as a multiple of it, a kind's p99
// lateness fails a step however idle the tick was.
const lateHardShare = 1.5

// lateFails is whether kind l's outcomes fail a step whose tick was busy
// tickBusy, the busiest step that held before it heldBusy (#3454): an
// outcome that never came always does; a p99 past lateHardShare times the
// limit always does; a p99 past the limit only when the tick was busier
// than any step that held, since at no more load than that the miss is a
// rare tail of a worker that keeps up, not a queue falling behind.
func lateFails(l KindLateness, tickBusy, heldBusy float64) bool {
	switch {
	case l.Unresolved > 0:
		return true
	case l.Lateness.P99Ms > lateHardShare*l.LimitMs:
		return true
	}
	return l.Lateness.P99Ms > l.LimitMs && tickBusy > heldBusy
}

// stepFailure is why a step did not hold: the queue, kind or phase that gave
// out, how far past its limit (a ratio, 0 when there is none to read), and
// the words the report says it in.
type stepFailure struct {
	phase  string
	ratio  float64
	reason string
}

// stepVerdict is the stop rule over f: a stream cut short (ingest), a burst
// whose queue never drained (the outbox drain), else the queue or kind
// furthest past its limit, a backlog grown or outcomes late or never come.
func stepVerdict(f stepFacts) (bool, stepFailure) {
	if f.aborted != "" {
		return false, stepFailure{PhaseIngest.String(), 0, f.aborted}
	}
	if f.burst != nil && !f.burst.Drained {
		return false, stepFailure{PhaseDrain.String(), 0, fmt.Sprintf("the burst's queue had not drained %.0f s after it began", f.burst.DrainS)}
	}
	var worst stepFailure
	take := func(c stepFailure) {
		if worst.phase == "" || c.ratio > worst.ratio {
			worst = c
		}
	}
	for _, b := range f.backlogs {
		if b.Grew {
			ratio := 1.0
			if b.Allowed > 0 {
				ratio = math.Max(1, round2(b.SlopePerS*b.SpanS/b.Allowed))
			}
			take(stepFailure{b.Queue, ratio, fmt.Sprintf("the %s backlog grew %.1f a second over %.0f s, from %.0f to %.0f (%.0f holds)",
				b.Queue, b.SlopePerS, b.SpanS, b.Start, b.End, b.Allowed)})
		}
	}
	for _, l := range f.lateness {
		switch {
		case l.Unresolved > 0:
			take(stepFailure{string(l.Kind), math.Inf(1), fmt.Sprintf("%d %s outcomes never came", l.Unresolved, l.Kind)})
		case lateFails(l, f.tickBusy, f.heldBusy):
			take(stepFailure{string(l.Kind), round2(l.Lateness.P99Ms / l.LimitMs), fmt.Sprintf("%s outcomes p99 %.0f ms late against a limit of %.0f ms", l.Kind, l.Lateness.P99Ms, l.LimitMs)})
		}
	}
	if worst.phase == "" {
		return true, stepFailure{}
	}
	if math.IsInf(worst.ratio, 1) {
		worst.ratio = 0
	}
	return false, worst
}

// queueHeld is whether queue q kept up under f: the pipeline when its
// backlog held, every kind's outcomes came within their limits and a burst
// drained; ingest when its backlog held and the stream ran to its end.
func queueHeld(q string, f stepFacts) bool {
	for _, b := range f.backlogs {
		if b.Queue == q && b.Grew {
			return false
		}
	}
	switch q {
	case QueueEvaluation:
		for _, l := range f.lateness {
			if lateFails(l, f.tickBusy, f.heldBusy) {
				return false
			}
		}
		return f.burst == nil || f.burst.Drained
	case QueueIngest:
		return f.aborted == ""
	}
	return true
}

// burstSpan is the stream seconds [from, to) a scripted burst held the
// queues, left out of a step's backlogs: from its second until its outcomes
// came or its outbox drained, whichever is later, a second's margin after;
// nothing without a burst.
func burstSpan(sc StreamConfig, b *BurstFigures, sb *SweepBurst) (float64, float64) {
	if sc.BurstUnits <= 0 || b == nil {
		return 0, 0
	}
	drain := b.DrainMs / 1000
	if sb != nil {
		drain = math.Max(drain, sb.DrainS)
	}
	return float64(b.AtS), float64(b.AtS) + drain + 1
}
