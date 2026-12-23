package capacity

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/hyperscaleav/omniglass/docs/src/generated"
)

// benchFactor is how far the model may stand from what the evaluation bench
// measured, either way. The bench's own runs of one fleet differ by about
// this much (its CPU and database time move by up to 1.8x between runs of
// one fleet), so a closer pin would pin the noise.
const benchFactor = 2.0

// maxFactor is how far the model's 100 percent, priced from measured units on
// the bench's host, may stand from the maximum the bench measured by driving
// the queue flat out at a fleet size, either way.
const maxFactor = 1.25

// pinMeasured holds a queue's 100 percent to the bench: at each fleet size
// the bench drove it flat out, the model's maximum (the arrival at 100
// percent, from its units) must be within maxFactor of what the bench
// measured. model is the forecast at a fleet size.
func pinMeasured(q Queue, points []MaxPoint, model func(systems int) Forecast) []string {
	var errs []string
	for _, p := range points {
		r := q0(model(p.Systems).Queues, q)
		if !r.Calibrated {
			errs = append(errs, fmt.Sprintf("%s at %d systems is not priced", q, p.Systems))
			continue
		}
		if r.MaxPerSecond > p.PerSecond*maxFactor || r.MaxPerSecond < p.PerSecond/maxFactor {
			errs = append(errs, fmt.Sprintf("%s at %d systems: the model's 100%% is %.4g a second, the bench measured %.4g: not within %.2fx", q, p.Systems, r.MaxPerSecond, p.PerSecond, maxFactor))
		}
	}
	return errs
}

// pinSystems holds the systems one server holds to the bench's capacity
// steps: at least the largest step that held (within maxFactor, for the line
// through the maxima) and fewer than the first that did not.
func pinSystems(sps, held, broke int) string {
	if held > 0 && float64(sps) < float64(held)/maxFactor {
		return fmt.Sprintf("the model says one server holds %d systems, under the %d the bench held", sps, held)
	}
	if broke > 0 && sps >= broke {
		return fmt.Sprintf("the model says one server holds %d systems, at or past %d, where the bench fell behind", sps, broke)
	}
	return ""
}

// fellAt says where the bench first fell behind, or that it never did.
func fellAt(n int) string {
	if n <= 0 {
		return "no step fell behind"
	}
	return fmt.Sprintf("fell behind at %d", n)
}

func TestThePinCatchesAModelOffTheBench(t *testing.T) {
	c := unitCosts()
	at := func(n int) Forecast { return Model(benchVolume(n), c, planDep(), nil) }
	// The model's own maxima, as a bench that agrees with it would measure.
	var pts []MaxPoint
	for _, n := range []int{3000, 12000} {
		pts = append(pts, MaxPoint{Systems: n, PerSecond: q(at(n), QueueEvaluation).MaxPerSecond * 1.2, Reached: true})
	}
	if errs := pinMeasured(QueueEvaluation, pts, at); len(errs) != 0 {
		t.Fatalf("a model within 1.2x of the bench: %v", errs)
	}
	off := []MaxPoint{{Systems: 3000, PerSecond: q(at(3000), QueueEvaluation).MaxPerSecond / 2.25}}
	if errs := pinMeasured(QueueEvaluation, off, at); len(errs) != 1 {
		t.Fatalf("a model 2.25x off the bench passed: %v", errs)
	}
	if pinSystems(7000, 6000, 12000) != "" || pinSystems(12000, 6000, 12000) == "" || pinSystems(4000, 6000, 12000) == "" {
		t.Error("systems per server is held between the largest held step and the first that did not")
	}
}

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
		// The standards campaign (#3618) is not what the unit costs were
		// read from (capacitygen skips it until #3619), so the pin holds the
		// model to the capacity runs it was built on.
		if !s.Measurement || s.ID == "standards" {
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
	// Sizing must not promise what the bench could not run, nor less than
	// it held: one server holds at least the largest step that held and
	// fewer than the first that did not.
	brokeAt := 0
	if broke != nil {
		brokeAt = broke.Systems
	}
	// Nor more than it measured: past the largest fleet measured the model
	// says "at least" that many, never a larger number.
	if up := costs.MeasuredUpTo; up < held || f.SystemsPerServer > up {
		t.Errorf("one server holds %d systems, the bench measured up to %d (held %d): the model claims past what was measured", f.SystemsPerServer, up, held)
	} else if f.SystemsPerServerAtLeast {
		t.Logf("systems one server holds: at least %d, the largest fleet the bench measured", f.SystemsPerServer)
	}
	if msg := pinSystems(f.SystemsPerServer, held, brokeAt); msg != "" {
		t.Error(msg)
	} else {
		t.Logf("systems one server holds: %d, the bench held %d and %s", f.SystemsPerServer, held, fellAt(brokeAt))
	}
	// The model must predict the bench's first failing step, by what each
	// figure means. A step fails by falling late (a deadline), so where the
	// pipeline falls late lies past the largest step held (within
	// maxFactor) and short of the first that fell late. Where it cannot
	// keep up (100 percent, its throughput) may lie past that step: a queue
	// that is late still completes its work. That figure is bounded by the
	// measured maxima and never past the largest fleet measured.
	e := q(f, QueueEvaluation)
	if msg := pinSystems(e.LateAtSystems, held, brokeAt); msg != "" {
		t.Errorf("where the pipeline falls late: %s", msg)
	} else {
		t.Logf("the pipeline falls late at %d systems (%s), the bench held %d and %s", e.LateAtSystems, e.LateCause, held, fellAt(brokeAt))
	}
	if e.FullAtSystems > costs.MeasuredUpTo || float64(e.FullAtSystems) < float64(held)/maxFactor {
		t.Errorf("the pipeline's 100 percent at %d systems: want at least the %d held (within %.2fx) and at most the %d measured", e.FullAtSystems, held, maxFactor, costs.MeasuredUpTo)
	} else if e.FullAtLeast {
		t.Logf("the pipeline keeps up at least to %d systems, the largest fleet measured", e.FullAtSystems)
	} else {
		t.Logf("the pipeline cannot keep up at %d systems", e.FullAtSystems)
	}
	// The pipeline's 100 percent held to the maximum the bench measured
	// driving it flat out at each fleet size; with no saturation run
	// committed, it comes from its units, and the looser check below
	// stands in.
	pipe := costs.Queues[QueueEvaluation]
	measured := pipe.Max.Known()
	if measured {
		at := func(n int) Forecast {
			vn := v
			vn.SystemsByType = map[string]int{"corporate": n}
			vn.Polls = []PollVolume{{Driver: "bench", Task: "stream", SamplesPerPoll: first.SamplesPerS / polls, PollsPerSecond: polls * float64(n) / float64(first.Systems), State: PollObserved}}
			return Model(vn, costs, dep, nil)
		}
		for _, e := range pinMeasured(QueueEvaluation, pipe.Max.Points, at) {
			t.Error(e)
		}
		for _, p := range pipe.Max.Points {
			t.Logf("pipeline at %d systems: the model's 100%% is %.1f a second, the bench measured %.1f (%.2fx)", p.Systems, q0(at(p.Systems).Queues, QueueEvaluation).MaxPerSecond, p.PerSecond, q0(at(p.Systems).Queues, QueueEvaluation).MaxPerSecond/p.PerSecond)
		}
	} else {
		t.Log("the committed table has no saturation run of the pipeline: its 100 percent, from its units, is held to the bench's first failing step within 2x below")
	}
	if !q(f, QueueSweep).Calibrated {
		t.Error("the sweep queue is not priced from the committed table")
	}

	// The evaluation ceiling: the evaluations a second at which the
	// evaluation queue is busy all the time. The bench's flat-out figure for
	// the pipeline is the evaluations a second at the first step it did not
	// hold, on each replica: there its ticks fell behind.
	if f.Bottleneck != QueueEvaluation {
		t.Fatalf("bottleneck %q at the bench's first step, want the evaluation queue", f.Bottleneck)
	}
	if broke == nil && !measured {
		t.Fatal("the bench's capacity run held every step and no saturation run is committed, so nothing says the pipeline's flat-out rate")
	}
	if !measured {
		within(t, "evaluations a second at saturation, one server", f.EvaluationsPerSecondCeiling, broke.EvaluationsPerS/float64(replicas))
	}
}
