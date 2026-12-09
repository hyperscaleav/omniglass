package capacity

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/hyperscaleav/omniglass/docs/src/generated"
)

// benchFactor is how far the model may stand from what the evaluation bench
// measured, either way. The bench's own runs of one fleet differ by about
// this much (its CPU and database time move by up to 1.8x between runs of
// one fleet), so a closer pin would pin the noise.
const benchFactor = 2.0

// benchStep is one capacity step of the bench's production candidate.
type benchStep struct {
	Systems             int                `json:"systems"`
	Held                bool               `json:"held"`
	SamplesPerS         float64            `json:"samples_per_s"`
	EvaluationsPerS     float64            `json:"evaluations_per_s"`
	DBMsPerS            map[string]float64 `json:"db_ms_per_s"`
	EvaluatorMillicores float64            `json:"evaluator_millicores"`
}

// latestCapacitySteps reads the production candidate's steps from the latest
// one-replica capacity run in the committed bench report, the run the
// generator reads its rate per system from, and the replicas it had. A run of
// two replicas evaluates every system on each server today (#3269), so it is
// not read.
func latestCapacitySteps(t *testing.T) ([]benchStep, int) {
	t.Helper()
	b, err := os.ReadFile("../../docs/src/generated/eval-bench.json")
	if err != nil {
		t.Fatal(err)
	}
	var rep struct {
		Sections []struct {
			ID          string `json:"id"`
			Measurement bool   `json:"measurement"`
			Runs        []struct {
				Date        string `json:"date"`
				Measurement bool   `json:"measurement"`
				Capacity    []struct {
					Candidate string      `json:"candidate"`
					Replicas  int         `json:"replicas"`
					Steps     []benchStep `json:"steps"`
				} `json:"capacity"`
			} `json:"runs"`
		} `json:"sections"`
	}
	if err := json.Unmarshal(b, &rep); err != nil {
		t.Fatal(err)
	}
	var steps []benchStep
	best, replicas := "", 0
	for _, s := range rep.Sections {
		if !s.Measurement {
			continue
		}
		for _, r := range s.Runs {
			if !r.Measurement || r.Date < best {
				continue
			}
			for _, c := range r.Capacity {
				if c.Candidate == "production" && c.Replicas <= 1 && len(c.Steps) > 0 {
					best, steps, replicas = r.Date, c.Steps, max(c.Replicas, 1)
				}
			}
		}
	}
	if len(steps) == 0 {
		t.Fatal("the bench report has no capacity run of the production candidate")
	}
	return steps, replicas
}

func within(t *testing.T, what string, got, want float64) {
	t.Helper()
	if want <= 0 || got <= 0 || got > want*benchFactor || got < want/benchFactor {
		t.Errorf("%s: the model says %.4g, the bench measured %.4g: not within %.0fx", what, got, want, benchFactor)
	} else {
		t.Logf("%s: the model says %.4g, the bench measured %.4g (%.2fx)", what, got, want, got/want)
	}
}

// TestModelHoldsToTheBench pins the model to the evaluation bench: sized for
// the bench's smallest step from the committed unit-cost table alone, it
// must land within benchFactor of the CPU and database time the bench
// measured there, and say one server holds about the largest fleet the bench
// held. It reads the generated files, so a rerun of the bench that moves the
// costs or the rates moves this test with them.
func TestModelHoldsToTheBench(t *testing.T) {
	file, err := ParseUnitCosts(generated.UnitCostsJSON)
	if err != nil {
		t.Fatal(err)
	}
	costs := SizingFromFile(file)
	steps, replicas := latestCapacitySteps(t)
	first, held := steps[0], 0
	var broke *benchStep
	for i, s := range steps {
		if s.Systems < first.Systems {
			first = s
		}
		if s.Held && s.Systems > held {
			held = s.Systems
		}
		if !s.Held && (broke == nil || s.Systems < broke.Systems) {
			broke = &steps[i]
		}
	}

	// The bench's fleet at its first step: its systems, each polled every
	// 30 s, landing the samples a second the bench landed.
	polls := PollsAtCadence(first.Systems, ProductionPollSeconds)
	v := Volume{
		SystemsByType: map[string]int{"corporate": first.Systems},
		Polls:         []PollVolume{{Driver: "bench", Task: "stream", SamplesPerPoll: first.SamplesPerS / polls, PollsPerSecond: polls, State: PollObserved}},
	}
	dep := DefaultDeployment()
	dep.EvaluatorConcurrency = 1 // storage.PipelineWorkers: the pipeline serves on one goroutine
	f := Model(v, costs, dep, nil)

	if f.EvaluationsFrom != EvaluationsBench {
		t.Fatalf("evaluations from %q, want the bench's rate per system", f.EvaluationsFrom)
	}
	db := 0.0
	for _, ms := range first.DBMsPerS {
		db += ms
	}
	within(t, "server CPU, cores", f.ServerCPUCores, first.EvaluatorMillicores/1000)
	within(t, "database time, seconds a second", f.DatabaseSecondsPerSecond, db/1000)
	within(t, "systems one server holds", float64(f.SystemsPerServer), float64(held))
	// Sizing must not promise what the bench could not run: one server
	// holds fewer systems than the first step the bench did not hold.
	if broke != nil && f.SystemsPerServer >= broke.Systems {
		t.Errorf("the model says one server holds %d systems, at or past %d, where the bench fell behind", f.SystemsPerServer, broke.Systems)
	}
	if !q(f, QueueSweep).Calibrated {
		t.Error("the sweep queue is not priced from the committed table")
	}

	// The evaluation ceiling: the evaluations a second at which the
	// evaluation queue is busy all the time. The bench's flat-out figure for
	// the pipeline is the evaluations a second at the first step it did not
	// hold, on each replica: there its ticks fell behind.
	if broke == nil {
		t.Fatal("the bench's capacity run held every step, so it says no flat-out rate")
	}
	if f.Bottleneck != QueueEvaluation {
		t.Fatalf("bottleneck %q at the bench's first step, want the evaluation queue", f.Bottleneck)
	}
	within(t, "evaluations a second at saturation, one server", f.EvaluationsPerSecondCeiling, broke.EvaluationsPerS/float64(replicas))
}
