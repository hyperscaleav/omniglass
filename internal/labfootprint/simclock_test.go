package labfootprint

import (
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/lab"
)

// A bring-up the gate makes pins the lab's simulated clock (#2874): `lab run`
// gets --sim-clock-offset, and only when the config computed one.
func TestScaleRunArgsPinTheSimulatedClockOnlyWhenAsked(t *testing.T) {
	cfg := ScaleConfig{Scenario: "corporate", Systems: 30, ReadyTimeout: 10 * time.Minute}
	if off := strings.Join(scaleRunArgs(cfg, "/tmp/x/lab.env", 42), " "); strings.Contains(off, "sim-clock-offset") {
		t.Errorf("args = %q, want no --sim-clock-offset with no pin", off)
	}
	cfg.SimClockOffset = -90 * time.Minute
	on := strings.Join(scaleRunArgs(cfg, "/tmp/x/lab.env", 42), " ")
	if !strings.HasSuffix(on, " --sim-clock-offset -1h30m0s") {
		t.Errorf("args = %q, want --sim-clock-offset -1h30m0s", on)
	}
}

// The baseline's inputs record the pinned instant a size measures at, so a
// baseline says what hour of the lab day its property rows were read in.
func TestPerfInputsRecordThePinnedInstant(t *testing.T) {
	s, err := lab.PerfSizeNamed("300")
	if err != nil {
		t.Fatal(err)
	}
	in, err := PerfInputsOf(s)
	if err != nil {
		t.Fatal(err)
	}
	if in.SimClock != lab.PerfSimClock {
		t.Errorf("inputs pin %q, want %q", in.SimClock, lab.PerfSimClock)
	}
}

// A run pinned to another instant than its baseline is refused, not compared:
// its property rows were read in another hour of the lab day. A baseline from
// before the pin and a run that was not pinned still compare, as they did.
func TestComparePerfRefusesARunPinnedElsewhere(t *testing.T) {
	in := gateInputs()
	in.SimClock = "10:05"
	run := cleanRun()
	run.SimClock = "10:05"
	if reasons := invalidRuns(in, []ScaleReport{run}); len(reasons) != 0 {
		t.Fatalf("a run pinned as its baseline: %v", reasons)
	}
	run.SimClock = "03:00"
	reasons := invalidRuns(in, []ScaleReport{run})
	if len(reasons) != 1 || !strings.Contains(reasons[0], "03:00") || !strings.Contains(reasons[0], "10:05") {
		t.Fatalf("a run pinned elsewhere: %v, want one reason naming both instants", reasons)
	}
	run.SimClock = ""
	if reasons := invalidRuns(in, []ScaleReport{run}); len(reasons) != 1 || !strings.Contains(reasons[0], "10:05") || !strings.Contains(reasons[0], "not brought up by the gate") {
		t.Fatalf("an unpinned run against a pinned baseline: %v, want it refused, saying the gate did not bring the lab up", reasons)
	}
	old := gateInputs()
	if reasons := invalidRuns(old, []ScaleReport{cleanRun()}); len(reasons) != 0 {
		t.Fatalf("an unpinned baseline and run: %v, want them compared as before", reasons)
	}
}
