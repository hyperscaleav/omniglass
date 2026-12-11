package labload

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/capacity"
)

// estimateMargin is how far a reference standard's estimate may be from what
// the bench measured for a fleet of it: a quarter.
const estimateMargin = 0.25

// standardRun is what the bench measured for a fleet of one standard at its
// largest step that held: the systems, the evaluations a second and the
// bench process's CPU (it lands the samples and runs the evaluator, the
// server's share; the database's is apart).
type standardRun struct {
	Systems    int
	EvalsPerS  float64
	Millicores float64
}

// benchStandardRuns are the measured capacity runs over a fleet of one
// standard of the scenario in eval-bench.json, per standard: the production
// candidate's largest step that held, on one replica. A run that names no
// scenario ran the corporate one.
func benchStandardRuns(t *testing.T, path string) map[string]standardRun {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var eb struct {
		Sections []struct {
			Measurement bool `json:"measurement"`
			Runs        []struct {
				Measurement bool `json:"measurement"`
				Settings    struct {
					Scenario string `json:"scenario"`
					Standard string `json:"standard"`
				} `json:"settings"`
				Capacity []struct {
					Candidate string `json:"candidate"`
					Replicas  int    `json:"replicas"`
					Dial      string `json:"dial"`
					Steps     []struct {
						Systems             int     `json:"systems"`
						Held                bool    `json:"held"`
						EvalsPerS           float64 `json:"evaluations_per_s"`
						EvaluatorMillicores float64 `json:"evaluator_millicores"`
					} `json:"steps"`
				} `json:"capacity"`
			} `json:"runs"`
		} `json:"sections"`
	}
	if err := json.Unmarshal(b, &eb); err != nil {
		t.Fatal(err)
	}
	out := map[string]standardRun{}
	for _, s := range eb.Sections {
		for _, r := range s.Runs {
			scen := r.Settings.Scenario
			if scen == "" {
				scen = "corporate"
			}
			if !s.Measurement || !r.Measurement || r.Settings.Standard == "" || scen != Scenario {
				continue
			}
			for _, c := range r.Capacity {
				if c.Candidate != "production" || c.Replicas != 1 || c.Dial != "" {
					continue
				}
				for _, st := range c.Steps {
					if !st.Held || st.Systems == 0 {
						continue
					}
					out[r.Settings.Standard] = standardRun{Systems: st.Systems, EvalsPerS: st.EvalsPerS, Millicores: st.EvaluatorMillicores}
				}
			}
		}
	}
	return out
}

// TestReferenceEstimatesMatchTheBench holds each reference standard's
// estimate to what the bench measured for a fleet of it, within
// estimateMargin, twice: its evaluations a second per system (the estimate
// itself), and the CPU the capacity model forecasts for that fleet from the
// estimate at the measured unit costs (the model's one path, WithStandards
// then Model). It waits for the VM runs: until eval-bench.json carries a run
// over a fleet of one standard, it is skipped and says so.
func TestReferenceEstimatesMatchTheBench(t *testing.T) {
	t.Parallel()
	gen := filepath.Join("..", "..", "docs", "src", "generated")
	measured := benchStandardRuns(t, filepath.Join(gen, "eval-bench.json"))
	if len(measured) == 0 {
		t.Skip("eval-bench.json carries no measured capacity run over a fleet of one standard (-standard); the VM runs bring them (#3391)")
	}
	b, err := os.ReadFile(filepath.Join(gen, "unitcosts.json"))
	if err != nil {
		t.Fatal(err)
	}
	f, err := capacity.ParseUnitCosts(b)
	if err != nil {
		t.Fatal(err)
	}
	costs := capacity.SizingFromFile(f)
	// The shipped estimates carry the transitions the bench counted on each
	// reference fleet: the evaluator's CPU is priced by them, and by the
	// samples, not by the evaluations a fleet makes that change nothing.
	lb, err := os.ReadFile(filepath.Join(gen, "standardloads.json"))
	if err != nil {
		t.Fatal(err)
	}
	shipped, err := capacity.ParseStandardLoads(lb)
	if err != nil {
		t.Fatal(err)
	}
	dep := capacity.DefaultDeployment()
	dep.EvaluatorConcurrency = 1
	for _, name := range References {
		s, err := Shape(name)
		if err != nil {
			t.Fatal(err)
		}
		got, ok := measured[s.Name]
		if !ok {
			t.Errorf("reference standard %s (%s) has no measured run in eval-bench.json", name, s.Name)
			continue
		}
		load := capacity.EstimateStandard(s)
		if est, m := load.Evaluations(), got.EvalsPerS/float64(got.Systems); !capacity.Within(est, m, estimateMargin) {
			t.Errorf("%s: estimated %.4f evaluations a second a system, the bench measured %.4f; want within %.0f%%", name, est, m, estimateMargin*100)
		}
		if i := slices.IndexFunc(shipped.Standards, func(l capacity.StandardLoad) bool { return l.Name == s.Name }); i >= 0 {
			load = shipped.Standards[i].Load
		} else {
			t.Errorf("%s: no shipped estimate in standardloads.json", s.Name)
		}
		mix := capacity.StandardMix{Systems: got.Systems, Load: load.Scale(float64(got.Systems))}
		v := capacity.WithStandards(capacity.Volume{}, map[string]int{s.Name: got.Systems}, mix, costs)
		fc := capacity.Model(v, costs, dep, nil)
		if est := fc.ServerCPUCores * 1000; !capacity.Within(est, got.Millicores, estimateMargin) {
			t.Errorf("%s: the model forecasts %.0f millicores for %d systems, the bench measured %.0f; want within %.0f%%",
				name, est, got.Systems, got.Millicores, estimateMargin*100)
		}
	}
}

// The scaffold reads a fleet-of-one-standard run's largest step that held,
// and leaves out dials, two replicas, simulated runs and runs of another
// scenario.
func TestBenchStandardRunsReadsTheLargestHeldStep(t *testing.T) {
	t.Parallel()
	step := func(systems int, held bool, mc, evals float64) map[string]any {
		return map[string]any{"systems": systems, "held": held, "evaluator_millicores": mc, "evaluations_per_s": evals}
	}
	run := func(measured bool, standard string, caps ...map[string]any) map[string]any {
		return map[string]any{"measurement": measured, "settings": map[string]any{"scenario": Scenario, "standard": standard}, "capacity": caps}
	}
	corporate := run(true, "small-classroom", map[string]any{"candidate": "production", "replicas": 1, "steps": []any{step(1000, true, 9, 9)}})
	corporate["settings"] = map[string]any{"standard": "small-classroom"}
	file := map[string]any{"sections": []any{map[string]any{"measurement": true, "runs": []any{
		corporate,
		run(true, "mr65", map[string]any{"candidate": "production", "replicas": 1, "steps": []any{step(1000, true, 300, 100), step(2000, true, 500, 300), step(4000, false, 9000, 9000)}},
			map[string]any{"candidate": "production", "replicas": 2, "steps": []any{step(1000, true, 1, 1)}}),
		run(false, "huddle-room", map[string]any{"candidate": "production", "replicas": 1, "steps": []any{step(1000, true, 1, 1)}}),
		run(true, "", map[string]any{"candidate": "production", "replicas": 1, "steps": []any{step(1000, true, 1, 1)}}),
	}}}}
	b, err := json.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "eval-bench.json")
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	got := benchStandardRuns(t, path)
	if want := (standardRun{Systems: 2000, EvalsPerS: 300, Millicores: 500}); len(got) != 1 || got["mr65"] != want {
		t.Fatalf("runs %v, want mr65 at its 2,000-system step: %+v", got, want)
	}
}
