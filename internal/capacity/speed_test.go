package capacity

import "testing"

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
