// Package freshness is the one idea of missing data (#3564, ADR-3556): a
// value that is overdue against how often it is due reads missing, whether
// its device went silent or its cloud stopped naming it. It is pure: the
// caller reads the last sample time and the interval, and passes the clock.
package freshness

import "time"

// DefaultMissingIntervals is how many intervals overdue a value reads missing
// when nothing says otherwise.
const DefaultMissingIntervals = 3

// Due is when a value is next due: one interval after its last sample. A
// source with no interval pushes to us, has no due time, and returns the zero
// time.
func Due(last time.Time, every time.Duration) time.Time {
	if every <= 0 {
		return time.Time{}
	}
	return last.Add(every)
}

// Missing reports whether more than count intervals have passed since a value's last sample at
// now (count of three at a 30 second interval: silent past 90 seconds). A push-only source (no interval) and a value never seen (zero last)
// are never missing on their own. A count under one reads as one.
func Missing(now, last time.Time, every time.Duration, count int) bool {
	due := Due(last, every)
	if due.IsZero() || last.IsZero() {
		return false
	}
	count = max(count, 1)
	return now.Sub(due) > time.Duration(count-1)*every
}
