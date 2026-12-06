package labfootprint

import (
	"fmt"
	"math"
	"time"
)

// BacklogTrend is the telemetry requests the server turned away across a
// window (#1896, #3302): at each report the server gauged its landing pool in,
// the requests it answered busy over the report window because every landing
// slot was taken. The outposts keep those batches in their spools and send them
// again, so the count is the backlog's growth read at the server. A pool that
// keeps up answers busy rarely and not more at every report; one behind its
// arrivals turns away more at every report, which is the 3,000 soak's
// saturation read before any lag or loss figure moved.
type BacklogTrend struct {
	// Measured is false when the window held fewer than three whole reports,
	// too few to say whether consecutive reports rose; Reason then says why.
	Measured bool   `json:"measured"`
	Reason   string `json:"reason,omitempty"`
	// Reads is the whole reports in the window; First, Last and Max the busy
	// replies at the first, the last and the largest of them.
	Reads int     `json:"reads"`
	First float64 `json:"first"`
	Last  float64 `json:"last"`
	Max   float64 `json:"max"`
	// Growth is Last less First when the count grew: it rose at every
	// report and ended more than Slack above where it began. 0 otherwise.
	Growth float64 `json:"growth"`
	// Slack is the most a count may rise across the window and still be
	// transient (BacklogSlack).
	Slack float64 `json:"slack"`
}

// minBacklogReads is the fewest reports a trend reads: two rises.
const minBacklogReads = 3

// BacklogTrendOf reads the trend of the reports inside [from, to] that counted
// the server's busy replies. Pure.
func BacklogTrendOf(b Backlog, from, to time.Time, slack float64) BacklogTrend {
	t := BacklogTrend{Slack: slack}
	var held []float64
	for _, s := range b {
		if s.At.Before(from) || s.At.After(to) {
			continue
		}
		held = append(held, max(s.Busy, 0))
	}
	t.Reads = len(held)
	if t.Reads < minBacklogReads {
		t.Reason = fmt.Sprintf("the server counted its busy replies in %d reports from the window's start, %d are needed to read a trend", t.Reads, minBacklogReads)
		return t
	}
	t.Measured = true
	t.First, t.Last = held[0], held[len(held)-1]
	rising := true
	for i, h := range held {
		t.Max = max(t.Max, h)
		if i > 0 && h <= held[i-1] {
			rising = false
		}
	}
	if rising && t.Last-t.First > slack {
		t.Growth = t.Last - t.First
	}
	return t
}

// describe is the trend's table cell.
func (t BacklogTrend) describe() string {
	if !t.Measured {
		return "not measured"
	}
	state := "transient"
	if t.Growth > 0 {
		state = "growing"
	}
	return fmt.Sprintf("%s to %s busy replies over %d reports, at most %s (%s)", count(t.First), count(t.Last), t.Reads, count(t.Max), state)
}

// backlogSlackSeconds is how many seconds of the fleet's batches a count of
// busy replies may rise by across a window and still be transient: a burst of
// outposts arriving together fills the pool for a moment and is answered busy,
// then sent again and landed.
const backlogSlackSeconds = 10

// BacklogSlack is the most the busy replies may rise across a window:
// backlogSlackSeconds of the fleet's batches, rounded up, and never under one
// batch an outpost. Pure.
func BacklogSlack(outposts int, batchesPerSecond float64) float64 {
	return max(float64(outposts), math.Ceil(math.Round(batchesPerSecond*backlogSlackSeconds*1e6)/1e6))
}
