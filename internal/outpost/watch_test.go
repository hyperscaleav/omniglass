package outpost

import (
	"slices"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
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

// A watch read still running when the poll's slot comes does not skip the
// slot: the slot's read runs as soon as the watch read ends, counted made,
// and nothing is lost or overrun.
func TestAWatchReadRunningAtTheSlotDoesNotSkipIt(t *testing.T) {
	t.Parallel()
	task := everyPoll("p-overlap", "ep-1", "30s")
	start := aligned(schedT0, task.ID, 30*time.Second)
	h := newSchedHarness(t, start, 4, 30*time.Second)
	h.d.sync(wl(task), start)
	h.runUntil(start)
	h.awaitStarts(1)
	h.d.takeWindow()
	release := h.block()
	watchAt := start.Add(29*time.Second + 500*time.Millisecond)
	h.set(watchAt)
	h.d.watch(task.ID, time.Second, start.Add(31*time.Second))
	h.d.pass(t.Context(), watchAt)
	h.awaitStarts(1)
	slot := start.Add(30 * time.Second)
	h.set(slot)
	h.d.pass(t.Context(), slot)
	h.set(slot.Add(200 * time.Millisecond))
	release()
	h.d.settle()
	h.runUntil(slot.Add(200 * time.Millisecond))
	if got := h.offsets(task.ID, start); len(got) != 3 || got[2] != 30*time.Second+200*time.Millisecond {
		t.Fatalf("the poll ran at %v, want 0, the watch read at 29.5s and the slot's read when it ended (30.2s)", got)
	}
	if w := h.d.takeWindow(); w.skips != 0 || w.overruns != 0 {
		t.Fatalf("window skips %d, overruns %d, want none: the slot was read", w.skips, w.overruns)
	}
	got := map[string]float64{}
	for _, rep := range h.report.take(slot.Add(time.Second), map[string]string{"ep-1": task.ID}) {
		for _, s := range rep.samples {
			got[s.Name] = s.Value
		}
	}
	if got[probekeys.PollSkippedCount] != 0 {
		t.Fatalf("the endpoint's window = %v, want no skipped poll", got)
	}
}

// A held or refused watched poll is not re-run every watch interval: its
// gate's opening runs it, as without a watch.
func TestAHeldWatchedPollWaitsForItsGate(t *testing.T) {
	t.Parallel()
	task := everyPoll("p-held", "ep-1", "30s")
	start := aligned(schedT0, task.ID, 30*time.Second)
	h := newSchedHarness(t, start, 4, 30*time.Second)
	h.d.sync(wl(task), start)
	h.runUntil(start)
	h.set(start.Add(2 * time.Second))
	h.d.watch(task.ID, time.Second, start.Add(20*time.Second))
	h.d.mu.Lock()
	h.d.held[task.ID] = "ep-1"
	h.d.mu.Unlock()
	h.d.finished(task.ID)
	if at, _ := h.d.next(); !at.Equal(start.Add(30 * time.Second)) {
		t.Fatalf("a held watched poll is next due at %v, want its own slot (+30s), not a watch read", at.Sub(start))
	}
}
