package capacity

import (
	"math"
	"sync"
	"testing"
	"time"
)

func TestSpeedFromLoopIsThisHostOverTheBench(t *testing.T) {
	if s := SpeedFromLoop(200, 100); s.Ratio != 2 || s.From == "" {
		t.Errorf("twice the bench's time: %+v, want a ratio of 2 and where it came from", s)
	}
	if s := SpeedFromLoop(0, 100); s.ratio() != 1 || s.From != "" {
		t.Errorf("no timing on this host: %+v, want the bench's times as they are", s)
	}
	if n := SpeedLoopNanos(); n <= 0 {
		t.Errorf("the loop took %v", n)
	}
}

func TestSpeedTrackerKeepsTheFastestTiming(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	tr := NewSpeedTracker(1200, t0)
	if tr.Best() != 1200 {
		t.Fatalf("first timing %v, want 1200", tr.Best())
	}
	tr.Observe(1000, t0.Add(time.Minute))
	tr.Observe(1500, t0.Add(2*time.Minute))
	if tr.Best() != 1000 {
		t.Errorf("best %v after a faster then a slower timing, want 1000 (a busy host only times slow)", tr.Best())
	}
	tr.Observe(0, t0.Add(3*time.Minute))
	tr.Observe(math.NaN(), t0.Add(3*time.Minute))
	if tr.Best() != 1000 {
		t.Errorf("best %v after bad timings, want 1000", tr.Best())
	}
}

func TestSpeedTrackerSamplesAgainOnASchedule(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	tr := NewSpeedTracker(1000, t0)
	if tr.TryStart(t0.Add(time.Second)) {
		t.Error("a timing is due right after one was taken")
	}
	due := t0.Add(SpeedResampleAfter(1))
	if !tr.TryStart(due) {
		t.Fatal("no timing due after the first wait")
	}
	if tr.TryStart(due) {
		t.Error("a second timing started while one is running")
	}
	tr.Observe(900, due)
	if tr.TryStart(due.Add(time.Second)) {
		t.Error("a timing is due right after one finished")
	}
	if !tr.TryStart(due.Add(SpeedResampleAfter(2))) {
		t.Error("no timing due after the next wait")
	}
}

func TestSpeedResampleAfterGrowsToACap(t *testing.T) {
	t.Parallel()
	prev := time.Duration(0)
	for n := 1; n < 20; n++ {
		d := SpeedResampleAfter(n)
		if d < prev || d > SpeedResampleMax || d <= 0 {
			t.Fatalf("wait %v after %d timings (previous %v, cap %v)", d, n, prev, SpeedResampleMax)
		}
		prev = d
	}
	if prev != SpeedResampleMax {
		t.Errorf("wait %v never reached the cap %v", prev, SpeedResampleMax)
	}
}

func TestSpeedTrackerRecoversFromAnUnusableFirstTiming(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	tr := NewSpeedTracker(0, t0)
	if tr.Best() != 0 {
		t.Fatalf("best %v after an unusable timing, want 0", tr.Best())
	}
	tr.Observe(800, t0.Add(time.Minute))
	if tr.Best() != 800 {
		t.Errorf("best %v, want the first usable timing 800", tr.Best())
	}
}

// Two servers that start at once in one process both time the work. The
// timing must not share unlocked memory (#3735): run under -race.
func TestSpeedLoopNanosConcurrent(t *testing.T) {
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := SpeedLoopNanos(); got <= 0 {
				t.Errorf("SpeedLoopNanos = %v, want a positive time", got)
			}
		}()
	}
	wg.Wait()
}
