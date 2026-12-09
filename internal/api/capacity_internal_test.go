package api

import (
	"math"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/capacity"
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

// TestLiveVolumeReadsTheMeasuredEvaluationRate: the install's own pipeline
// says how many evaluations it ran (the evaluation:<kind> arrivals, the
// skipped ones not among them), and the forecast prices those, per system,
// scaled from the samples landing now to the samples the tasks' cadence asks
// for. With no evaluation reading the volume brings no rate, and the model
// reads the bench's.
func TestLiveVolumeReadsTheMeasuredEvaluationRate(t *testing.T) {
	in := &storage.CapacityInputs{
		ReportSeconds: 60,
		SystemsByType: map[string]int{"meeting": 10, "huddle": 10},
		Figures: []storage.PlatformInstanceFigure{
			{Key: writerclass.QueueArrivalRate, Instance: "evaluation:component_event", Value: 8},
			{Key: writerclass.QueueArrivalRate, Instance: "evaluation:system_calc", Value: 2},
			{Key: writerclass.IngestSampleCount, Value: 6000}, // 100 a second
			{Key: writerclass.TaskPollSamples, Instance: "t", Value: 150},
			{Key: writerclass.TaskPollCount, Instance: "t", Value: 60},
		},
		PollTasks:        []string{"t"},
		TaskEverySeconds: map[string]float64{"t": 1}, // 150 samples a second asked
	}
	_, v := liveVolume(in)
	if v.Rates.From != capacity.EvaluationsMeasured {
		t.Fatalf("rates = %+v, want measured", v.Rates)
	}
	// 10 evaluations a second over 20 systems, scaled by 150 / 100.
	if math.Abs(v.Rates.PerSystem-10*1.5/20) > 1e-12 || math.Abs(v.Rates.CalcPerSystem-2*1.5/20) > 1e-12 {
		t.Errorf("rates = %+v, want 0.75 and 0.15 per system", v.Rates)
	}

	in.Figures = in.Figures[2:]
	if _, v := liveVolume(in); v.Rates.Known() {
		t.Errorf("no evaluation reading measured %+v", v.Rates)
	}
}
