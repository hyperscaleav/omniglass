package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/lab"
	"github.com/hyperscaleav/omniglass/internal/labfootprint"
)

// A perf run brings its lab up on the inputs' pinned instant (#2874): a check
// takes it from its baseline, a baseline from the size, so every run of a
// gate measures the same hour of the lab day.
func TestLabPerfScaleConfigPinsTheSimulatedClock(t *testing.T) {
	in := labfootprint.PerfInputs{Scenario: "corporate", Systems: 300, WarmupS: 120, WindowS: 300, FleetReads: 20, SimClock: "10:05"}
	cfg := labPerfOpts{settleWait: time.Minute}.scaleConfig(in, "/bin/omniglass", "")
	if cfg.SimClock != "10:05" {
		t.Fatalf("scale config pin = %q, want the baseline's 10:05", cfg.SimClock)
	}
	in.SimClock = ""
	if cfg := (labPerfOpts{settleWait: time.Minute}).scaleConfig(in, "/bin/omniglass", ""); cfg.SimClock != "" {
		t.Fatalf("a baseline from before the pin brought up a pinned lab (%q)", cfg.SimClock)
	}
	got, err := labPerfOpts{size: "300"}.inputs()
	if err != nil || got.SimClock != lab.PerfSimClock {
		t.Fatalf("a new baseline's inputs pin %q (%v), want %q", got.SimClock, err, lab.PerfSimClock)
	}
}

// `lab measure --systems` pins by default and refuses a pin that is no time of
// day, before any container is touched.
func TestLabMeasureSimClock(t *testing.T) {
	cmd := newLabMeasureCmd()
	if got, _ := cmd.Flags().GetString("sim-clock"); got != lab.PerfSimClock {
		t.Errorf("--sim-clock defaults to %q, want %q", got, lab.PerfSimClock)
	}
	ok := labMeasureOpts{systems: 100, window: time.Minute, fleetReads: 5, backlog: 1000, drainWait: time.Minute, settleWait: time.Minute}
	for _, pin := range []string{"", "10:05"} {
		ok.simClock = pin
		if err := ok.check(); err != nil {
			t.Errorf("--sim-clock %q: %v", pin, err)
		}
	}
	ok.simClock = "tea time"
	if err := ok.check(); err == nil || !strings.Contains(err.Error(), "--sim-clock") {
		t.Errorf("--sim-clock tea time: err = %v, want one naming the flag", err)
	}
}
