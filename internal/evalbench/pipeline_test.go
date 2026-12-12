package evalbench

import (
	"testing"
	"time"
)

// A step that fell behind keeps its ticks running through the drain, long
// after the stream ended. The busy share is the time inside the measured
// window over its length, so it never passes 1 (it read 2.2 to 6.8 when the
// whole run's pass time was divided by the stream's seconds); the time the
// passes ran on after the window is reported apart.
func TestBusyShareCountsOnlyTheWindowAndNeverPassesOne(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	at := func(s float64) time.Time { return t0.Add(time.Duration(s * float64(time.Second))) }
	from, to := at(0), at(60)
	// One replica whose tick is never idle: a pass from the window's start to
	// 200 s, 140 s of it in the drain, and the sweep busy 6 s in the window.
	tick := [][]span{{{at(0), at(200)}}}
	sweep := [][]span{{{at(10), at(13)}, {at(20), at(23)}}}
	b := busyOf(tick, sweep, from, to)
	if b.Tick != 1 || b.Sweep != 0.1 {
		t.Errorf("busy %v / %v, want 1 and 0.1", b.Tick, b.Sweep)
	}
	if b.TickAfterS != 140 || b.SweepAfterS != 0 {
		t.Errorf("after the window: %v s / %v s, want 140 and 0", b.TickAfterS, b.SweepAfterS)
	}
	// Passes before the window (a warm-up) do not count, and the share is the
	// busiest replica's.
	b = busyOf([][]span{{{at(-30), at(-10)}, {at(0), at(15)}}, {{at(0), at(30)}}}, nil, from, to)
	if b.Tick != 0.5 || b.Sweep != 0 {
		t.Errorf("busy %v / %v, want 0.5 (the busiest replica) and 0", b.Tick, b.Sweep)
	}
	if b := busyOf(nil, nil, from, from); b.Tick != 0 || b.Sweep != 0 {
		t.Errorf("an empty window is busy %+v", b)
	}
}
