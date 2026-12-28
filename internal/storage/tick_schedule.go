package storage

import (
	"context"
	"time"
)

// A tick's planned start (#3534). The system event rules time a wait (a
// sustain) from tick to tick, and a tick's system pass runs a little after
// the tick was due to start, by an amount that changes with the work before
// it. Timed from the moment the pass ran, a wait started by a busy tick was
// not over for the quiet tick exactly one wait later, by a few milliseconds,
// and the rule acted a whole tick late. So both the start of a wait and the
// check that it is over read the time the tick was due to start.
//
// The caller says when its ticks are due (WithTickSchedule), on its own clock.
// The times rules store and compare are the database's: the host's clock is
// only used to measure how long ago the tick was due, never as a time of day.

// TickEvery is how often a server runs a pass of the evaluation pipeline.
const TickEvery = time.Second

// maxPlannedLag is the furthest one server's planned start can be behind
// another's reading of the time: a tick, and what plannedStart holds back.
const maxPlannedLag = TickEvery + TickEvery/plannedSlack

// plannedSlack is the part of a tick (one over it) that the planned starts
// may drift behind the ticks before they are set again.
const plannedSlack = 25

// tickSchedule is when a caller's ticks are due: every every from start, on
// the caller's clock.
type tickSchedule struct {
	start time.Time
	every time.Duration
}

type tickScheduleKey struct{}

// WithTickSchedule tells the passes run under ctx when their ticks are due:
// the first at start plus every, then each every after it. start carries the
// monotonic reading time.Now gives it, so a host clock that is set does not
// move the ticks.
func WithTickSchedule(ctx context.Context, start time.Time, every time.Duration) context.Context {
	return context.WithValue(ctx, tickScheduleKey{}, tickSchedule{start: start, every: every})
}

// sinceDue is how long before at the newest tick was due. A pass that starts
// more than a tick late stands in for the ticks missed meanwhile, so it takes
// the newest one's start: never more than a tick ago.
func (s tickSchedule) sinceDue(at time.Time) time.Duration {
	return max(at.Sub(s.start), 0) % s.every
}

// tickScheduleOf is ctx's schedule, and whether it has one.
func tickScheduleOf(ctx context.Context) (tickSchedule, bool) {
	s, ok := ctx.Value(tickScheduleKey{}).(tickSchedule)
	return s, ok && s.every > 0
}

// TickLateness is how long before at the newest tick of ctx's schedule was due,
// and whether ctx has one.
func TickLateness(ctx context.Context, at time.Time) (time.Duration, bool) {
	s, ok := tickScheduleOf(ctx)
	if !ok {
		return 0, false
	}
	return s.sinceDue(at), true
}

// plannedStart is the planned start, on the database's clock, of the tick a
// pass runs in. last is the planned start of the pass before (zero for none).
// The tick was due between earliest and latest: how long ago it was due taken
// from the database's time, with and without the time the read of it took.
//
// Two planned starts must be a whole number of ticks apart, or a wait of that
// many ticks is over or not by chance. A fresh estimate each time would be off
// by the time each read took, so a planned start is last's plus whole ticks
// for as long as that stays inside the estimate, or behind it by no more than
// a small slack. When the two clocks drift out of that, or the database's is
// set, the planned starts begin again from the estimate, half the slack
// behind it. A planned start is never after latest, so never in the future.
func plannedStart(last, earliest, latest time.Time, every time.Duration) time.Time {
	slack := every / plannedSlack
	if !last.IsZero() && !latest.Before(last) {
		p := last.Add(latest.Sub(last) / every * every)
		if !p.Before(earliest.Add(-slack)) {
			return p
		}
	}
	return earliest.Add(-slack / 2).Truncate(time.Microsecond)
}

// tickTimes are a system pass's two times, both on the database's clock.
type tickTimes struct {
	// planned is when the pass's tick was due to start: what a wait is
	// started and checked at.
	planned time.Time
	// now is when the pass ran.
	now time.Time
}

// readTickTimes reads the database's clock and works out the planned start of
// the tick this pass runs in from ctx's schedule. With no schedule the pass is
// its own tick, due when it ran.
func (pl *Pipeline) readTickTimes(ctx context.Context) (tickTimes, error) {
	before := pl.e.now()
	now, err := dbNow(ctx, pl.e.p.pool)
	if err != nil {
		return tickTimes{}, err
	}
	s, ok := tickScheduleOf(ctx)
	if !ok {
		return tickTimes{planned: now, now: now}, nil
	}
	took := pl.e.now().Sub(before)
	latest := now.Add(-s.sinceDue(before))
	pl.lastPlanned = plannedStart(pl.lastPlanned, latest.Add(-took), latest, s.every)
	return tickTimes{planned: pl.lastPlanned, now: now}, nil
}
