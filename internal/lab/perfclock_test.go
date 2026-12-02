package lab

import (
	"testing"
	"time"
)

// The gate pins the simulated clock (#2874): whatever the real hour, the offset
// puts the lab's simulated time of day on the declared instant, by the
// shortest way round so the simulated date stays the real one's neighbour.
func TestPerfClockOffsetLandsOnTheDeclaredInstant(t *testing.T) {
	for _, hour := range []int{0, 3, 8, 10, 12, 17, 18, 21, 23} {
		now := time.Date(2026, 12, 2, hour, 41, 17, 0, time.UTC)
		off, err := PerfClockOffset(PerfSimClock, now)
		if err != nil {
			t.Fatal(err)
		}
		if off <= -12*time.Hour || off > 12*time.Hour {
			t.Errorf("real %02d:41: offset %s, want the shortest way round (within 12h)", hour, off)
		}
		sim := now.Add(off)
		if sim.Hour() != 10 || sim.Minute() != 5 || sim.Second() != 0 || sim.Nanosecond() != 0 {
			t.Errorf("real %02d:41:17: simulated %s, want 10:05:00", hour, sim.Format("15:04:05"))
		}
	}
}

func TestPerfClockOffsetIsZeroWhenUnpinnedAndRefusesNonsense(t *testing.T) {
	now := time.Date(2026, 12, 2, 18, 0, 0, 0, time.UTC)
	if off, err := PerfClockOffset("", now); err != nil || off != 0 {
		t.Errorf("no pin: %s, %v; want 0 (real time)", off, err)
	}
	for _, bad := range []string{"25:00", "10", "ten", "10:5x"} {
		if _, err := PerfClockOffset(bad, now); err == nil {
			t.Errorf("pin %q was accepted", bad)
		}
	}
}

// The declared instant sits inside the corporate rooms' office hours (08:00 to
// 18:00 UTC) and clear of a half-hour boundary, so a window that starts after a
// bring-up and a warmup still lands inside the same hours.
func TestPerfSimClockIsInsideOfficeHoursAndClearOfABoundary(t *testing.T) {
	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	off, err := PerfClockOffset(PerfSimClock, now)
	if err != nil {
		t.Fatal(err)
	}
	sim := now.Add(off)
	if sim.Hour() < 8 || sim.Hour() > 16 {
		t.Errorf("pin %s is not well inside 08:00 to 18:00", PerfSimClock)
	}
	if m := sim.Minute() % 30; m < 3 || m > 10 {
		t.Errorf("pin %s sits %d minutes past a half-hour boundary, want room on both sides of the window", PerfSimClock, m)
	}
}
