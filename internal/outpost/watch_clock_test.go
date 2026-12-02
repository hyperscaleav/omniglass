package outpost

import (
	"slices"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
)

// A delivered settle watch (#2912) runs for its window on the outpost's own
// clock, whatever that clock says against the server's. The server issued the
// command, and the outpost's clock is ahead (+5 min) or behind (-5 min) of it:
// the fast reads still start at once and still stop one window later.
func TestASettleWatchRunsItsWindowWhateverTheOutpostClockSays(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		offset time.Duration
	}{
		{"outpost clock 5 minutes ahead", 5 * time.Minute},
		{"outpost clock 5 minutes behind", -5 * time.Minute},
		{"clocks agree", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			task := everyPoll("p-skew", "ep-1", "30s")
			start := aligned(schedT0.Add(tc.offset), task.ID, 30*time.Second)
			h := newSchedHarness(t, start, 4, 30*time.Second)
			h.d.sync(wl(task), start)
			h.runUntil(start)
			// The command is delivered 2 s into the slot, per the outpost's clock.
			delivered := start.Add(2 * time.Second)
			h.set(delivered)
			h.d.armWatch(deliveredWatch(task.ID, time.Second, 5*time.Second))
			h.runUntil(start.Add(65 * time.Second))
			want := []time.Duration{0, 2 * time.Second, 3 * time.Second, 4 * time.Second, 5 * time.Second, 6 * time.Second, 7 * time.Second, 30 * time.Second, 60 * time.Second}
			if got := h.offsets(task.ID, start); !slices.Equal(got, want) {
				t.Fatalf("a 5 s watch at 1 s on a 30 s poll, outpost clock %v off the server's, ran at %v, want %v", tc.offset, got, want)
			}
		})
	}
}

// deliveredWatch is the watch as a pull delivers it: the window left when the
// server answers, which no clock moves.
func deliveredWatch(task string, every, window time.Duration) collection.SettleWatch {
	return collection.SettleWatch{TaskID: task, EveryMs: every.Milliseconds(), ForMs: window.Milliseconds()}
}
