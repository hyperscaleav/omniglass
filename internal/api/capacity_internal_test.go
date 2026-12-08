package api

import (
	"math"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// TestLiveReadingsPriceAPollAtItsCadence: the forecast is of the tasks at
// their configured cadence. A task polled every 5 minutes runs at once when
// the server starts, so the first 60 s window counts one poll: read as one in
// 60 s that is five times its cadence, the startup swing the page showed. With
// its cadence known the task is priced at 1/300 a second; with none the
// window's count stands.
func TestLiveReadingsPriceAPollAtItsCadence(t *testing.T) {
	in := &storage.CapacityInputs{
		ReportSeconds: 60,
		Figures: []storage.PlatformInstanceFigure{
			{Key: writerclass.TaskPollSamples, Instance: "slow", Value: 10},
			{Key: writerclass.TaskPollCount, Instance: "slow", Value: 1},
			{Key: writerclass.TaskPollSamples, Instance: "unknown", Value: 10},
			{Key: writerclass.TaskPollCount, Instance: "unknown", Value: 3},
		},
		PollTasks:        []string{"slow", "unknown"},
		TaskEverySeconds: map[string]float64{"slow": 300},
	}
	_, polls := liveReadings(in)
	got := map[string]float64{}
	for _, p := range polls {
		got[p.Task] = p.PollsPerSecond
	}
	if math.Abs(got["slow"]-1.0/300) > 1e-12 {
		t.Errorf("slow task polls a second = %v, want 1/300 (its cadence), not the window's 1/60", got["slow"])
	}
	if math.Abs(got["unknown"]-3.0/60) > 1e-12 {
		t.Errorf("task with no cadence polls a second = %v, want the window's 3/60", got["unknown"])
	}
}
