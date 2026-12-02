package lab

import (
	"fmt"
	"time"
)

// PerfSimClock is the simulated instant of the lab day the perf gate pins its
// labs to (#2874), a UTC time of day, as the lab's clock reads at bring-up.
// The corporate rooms keep office hours (08:00 to 18:00 UTC) and properties are
// written only on change, so a gate run's property rows depend on the hour it
// ran in; pinning makes every run measure the same hour. 10:05 sits inside the
// hours and leaves 25 minutes before the next half-hour boundary for the
// bring-up, the warmup and the window.
const PerfSimClock = "10:05"

// PerfClockOffset is how far to run a lab's simulated clock ahead of real time
// so that, at now, it reads the UTC time of day simClock ("15:04"). The
// shortest way round is taken (within 12 hours either side), so the simulated
// date stays the real one's neighbour and the stamps the lab writes stay near
// real time. An empty simClock is no pin: offset 0.
func PerfClockOffset(simClock string, now time.Time) (time.Duration, error) {
	if simClock == "" {
		return 0, nil
	}
	pin, err := time.Parse("15:04", simClock)
	if err != nil {
		return 0, fmt.Errorf("simulated clock %q: want a UTC time of day like 10:05", simClock)
	}
	day := time.Hour * 24
	tod := func(t time.Time) time.Duration {
		t = t.UTC()
		return time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute +
			time.Duration(t.Second())*time.Second + time.Duration(t.Nanosecond())
	}
	off := (tod(pin) - tod(now)) % day
	if off <= -day/2 {
		off += day
	} else if off > day/2 {
		off -= day
	}
	return off, nil
}
