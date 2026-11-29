package outpost

import (
	"slices"
	"testing"
	"time"
)

// A settle watch (#2891, the architect's ruling of 2026-11-29) reads the poll
// that emits a delivered command's target at its interval until it ends, one
// run at a time and never twice at one instant, then the poll's own cadence
// resumes on its own phase.
func TestASettleWatchFastPollsUntilItEndsThenTheCadenceResumes(t *testing.T) {
	t.Parallel()
	task := everyPoll("p-watch", "ep-1", "30s")
	start := aligned(schedT0, task.ID, 30*time.Second)
	h := newSchedHarness(t, start, 4, 30*time.Second)
	h.d.sync(wl(task), start)
	h.runUntil(start)
	h.set(start.Add(2 * time.Second))
	h.d.watch(task.ID, time.Second, start.Add(5*time.Second))
	h.runUntil(start.Add(65 * time.Second))
	want := []time.Duration{0, 2 * time.Second, 3 * time.Second, 4 * time.Second, 5 * time.Second, 30 * time.Second, 60 * time.Second}
	if got := h.offsets(task.ID, start); !slices.Equal(got, want) {
		t.Fatalf("a 30s poll watched at 1s from 2s to 5s ran at %v, want %v", got, want)
	}
}

// Two commands watching one poll share one watch: the later until wins and
// the faster interval holds, and a watch that runs through a scheduled slot
// reads once at it, not twice.
func TestTwoWatchesOnOnePollShareOne(t *testing.T) {
	t.Parallel()
	task := everyPoll("p-share", "ep-1", "10s")
	start := aligned(schedT0, task.ID, 10*time.Second)
	h := newSchedHarness(t, start, 4, 30*time.Second)
	h.d.sync(wl(task), start)
	h.runUntil(start)
	h.set(start.Add(7 * time.Second))
	h.d.watch(task.ID, 2*time.Second, start.Add(11*time.Second))
	h.d.watch(task.ID, 2*time.Second, start.Add(13*time.Second))
	h.runUntil(start.Add(25 * time.Second))
	want := []time.Duration{0, 7 * time.Second, 9 * time.Second, 10 * time.Second, 12 * time.Second, 20 * time.Second}
	if got := h.offsets(task.ID, start); !slices.Equal(got, want) {
		t.Fatalf("two watches on a 10s poll ran it at %v, want %v", got, want)
	}
}

// A watch on a task the outpost does not run is ignored.
func TestAWatchOnAnUnknownTaskIsIgnored(t *testing.T) {
	t.Parallel()
	h := newSchedHarness(t, schedT0, 4, 30*time.Second)
	h.d.watch("p-none", time.Second, schedT0.Add(5*time.Second))
	if _, ok := h.d.next(); ok {
		t.Fatal("a watch on no task made something due")
	}
}
