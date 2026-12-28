package storage

import (
	"testing"
	"time"
)

var plannedAt = time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)

const plannedMost = time.Second / plannedSlack

// A pass takes the newest tick due when it starts: its own when it starts late
// by less than a tick, the one just due when the ticks before were missed.
func TestALatePassTakesTheNewestTickDue(t *testing.T) {
	t.Parallel()
	s := tickSchedule{start: plannedAt, every: time.Second}
	for _, c := range []struct{ at, want time.Duration }{
		{3 * time.Second, 0},
		{3*time.Second + 40*time.Millisecond, 40 * time.Millisecond},
		{3*time.Second + 999*time.Millisecond, 999 * time.Millisecond},
		{7*time.Second + 200*time.Millisecond, 200 * time.Millisecond}, // ticks 4, 5 and 6 missed
		{-time.Second, 0},
	} {
		if got := s.sinceDue(plannedAt.Add(c.at)); got != c.want {
			t.Errorf("a pass at %s is %s past the newest tick, want %s", c.at, got, c.want)
		}
	}
}

// However long each read of the database's clock takes, planned starts are
// whole ticks apart, at or before the time read and no more than the slack
// before the tick.
func TestPlannedStartsAreWholeTicksApart(t *testing.T) {
	t.Parallel()
	reads := []time.Duration{3, 1, 9, 0, 450, 2, 1, 1400, 0, 5}
	var last time.Time
	for k, ms := range reads {
		took := ms * time.Millisecond
		due := plannedAt.Add(time.Duration(k) * time.Second)
		// The database read its clock when the request arrived, at the end of
		// the read: the estimate runs from the true due time to took after it.
		p := plannedStart(last, due, due.Add(took), time.Second)
		if !last.IsZero() && p.Sub(last)%time.Second != 0 {
			t.Fatalf("tick %d is planned %s after the one before, want whole ticks", k, p.Sub(last))
		}
		if p.After(due.Add(took)) {
			t.Fatalf("tick %d is planned %s after the time read", k, p.Sub(due.Add(took)))
		}
		if p.Before(due.Add(-plannedMost)) {
			t.Fatalf("tick %d is planned %s before it was due", k, due.Sub(p))
		}
		last = p
	}
}

// The host's clock and the database's do not run at one speed, and either can
// be set. The planned starts follow the database's: never after it, never more
// than the slack behind the tick, and moved seldom while the drift is small.
func TestPlannedStartsFollowTheDatabasesClock(t *testing.T) {
	t.Parallel()
	for name, drift := range map[string]time.Duration{
		"the database's runs slow": -50 * time.Microsecond,
		"the database's runs fast": 50 * time.Microsecond,
	} {
		t.Run(name, func(t *testing.T) {
			var last time.Time
			moved := 0
			const ticks = 10_000
			for k := range ticks {
				due := plannedAt.Add(time.Duration(k) * (time.Second + drift))
				p := plannedStart(last, due.Add(-time.Millisecond), due, time.Second)
				if p.After(due) || p.Before(due.Add(-plannedMost-time.Millisecond)) {
					t.Fatalf("tick %d is planned %s from when it was due", k, p.Sub(due))
				}
				if !last.IsZero() && p.Sub(last) != time.Second {
					moved++
				}
				last = p
			}
			// Half the slack, 20 ms, is 400 ticks of 50 us.
			if most := ticks/350 + 1; moved > most {
				t.Fatalf("the planned starts moved off whole ticks %d times in %d, want at most %d", moved, ticks, most)
			}
		})
	}
	for name, step := range map[string]time.Duration{
		"the database's is set back":    -time.Hour,
		"the database's is set forward": time.Hour + 300*time.Millisecond,
	} {
		t.Run(name, func(t *testing.T) {
			last := plannedStart(time.Time{}, plannedAt, plannedAt, time.Second)
			due := plannedAt.Add(time.Second + step)
			p := plannedStart(last, due, due, time.Second)
			if p.After(due) || p.Before(due.Add(-plannedMost)) {
				t.Fatalf("after the clock was set the tick is planned %s from when it was due", p.Sub(due))
			}
		})
	}
}
