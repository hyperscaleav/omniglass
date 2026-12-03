package labfootprint

import (
	"fmt"
	"math"
	"time"
)

// BacklogTrend is the telemetry stream's backlog across a window (#1896): at
// each report the server gauged the stream in, its last sequence less its ack
// floor, the batches published and not yet landed. A lane that keeps up holds
// the backlog to what is in flight, rising and falling; a lane behind its
// arrivals grows it at every report, which is the 3,000 soak's saturation
// read before any lag or loss figure moved.
type BacklogTrend struct {
	// Measured is false when the window held fewer than three whole reports,
	// too few to say whether consecutive reports rose; Reason then says why.
	Measured bool   `json:"measured"`
	Reason   string `json:"reason,omitempty"`
	// Reads is the whole reports in the window; First, Last and Max the
	// backlog at the first, the last and the largest of them.
	Reads int     `json:"reads"`
	First float64 `json:"first"`
	Last  float64 `json:"last"`
	Max   float64 `json:"max"`
	// Growth is Last less First when the backlog grew: it rose at every
	// report and ended more than Slack above where it began. 0 otherwise.
	Growth float64 `json:"growth"`
	// Slack is the most a backlog may rise across the window and still be in
	// flight (BacklogSlack).
	Slack float64 `json:"slack"`
}

// minBacklogReads is the fewest reports a trend reads: two rises.
const minBacklogReads = 3

// BacklogTrendOf reads the trend of the reports inside [from, to] that gauged
// both the stream's last sequence and its ack floor. Pure.
func BacklogTrendOf(b Backlog, from, to time.Time, slack float64) BacklogTrend {
	t := BacklogTrend{Slack: slack}
	var held []float64
	for _, s := range b {
		if s.At.Before(from) || s.At.After(to) || !s.SeenHead || !s.SeenFloor {
			continue
		}
		held = append(held, max(s.Head-s.Floor, 0))
	}
	t.Reads = len(held)
	if t.Reads < minBacklogReads {
		t.Reason = fmt.Sprintf("the server gauged the stream in %d reports from the window's start, %d are needed to read a trend", t.Reads, minBacklogReads)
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
	state := "in flight"
	if t.Growth > 0 {
		state = "growing"
	}
	return fmt.Sprintf("%s to %s batches over %d reports, at most %s (%s)", count(t.First), count(t.Last), t.Reads, count(t.Max), state)
}

// backlogSlackSeconds is how many seconds of the fleet's batches a backlog in
// flight may hold: the reading counts every batch published since the oldest
// unlanded one, so a lane holding one batch for a few seconds reads all that
// arrived meanwhile. The 3,000 lab read up to 71 at 36 batches a second with
// every lane keeping up.
const backlogSlackSeconds = 10

// BacklogSlack is the most a backlog in flight may rise across a window:
// backlogSlackSeconds of the fleet's batches, rounded up, and never under one
// batch an outpost. Pure.
func BacklogSlack(outposts int, batchesPerSecond float64) float64 {
	return max(float64(outposts), math.Ceil(math.Round(batchesPerSecond*backlogSlackSeconds*1e6)/1e6))
}
