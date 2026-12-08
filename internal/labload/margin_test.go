package labload

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/capacity"
)

// estimateMargin is how far a reference standard's estimated CPU per system
// may be from what the bench measured for a fleet of it: a quarter.
const estimateMargin = 0.25

// benchStandardRuns are the measured capacity runs over a fleet of one
// standard of the scenario in eval-bench.json: per standard, the production
// candidate's CPU per system (evaluator and server millicores) at its largest
// step that held, on one replica. A run that names no scenario ran the
// corporate one.
func benchStandardRuns(t *testing.T, path string) map[string]float64 {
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
						Systems             int      `json:"systems"`
						Held                bool     `json:"held"`
						EvaluatorMillicores float64  `json:"evaluator_millicores"`
						PostgresMillicores  *float64 `json:"postgres_millicores"`
					} `json:"steps"`
				} `json:"capacity"`
			} `json:"runs"`
		} `json:"sections"`
	}
	if err := json.Unmarshal(b, &eb); err != nil {
		t.Fatal(err)
	}
	out := map[string]float64{}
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
					mc := st.EvaluatorMillicores
					if st.PostgresMillicores != nil {
						mc += *st.PostgresMillicores
					}
					out[r.Settings.Standard] = mc / float64(st.Systems)
				}
			}
		}
	}
	return out
}

// TestReferenceEstimatesMatchTheBench holds each reference standard's
// estimate (its load from the lab catalog, priced by the unit cost of each
// kind of work) to what the bench measured for a fleet of it, within
// estimateMargin. It waits for the VM runs: until eval-bench.json carries a
// run over a fleet of one standard, and unitcosts.json a cost for every kind
// of work, it is skipped and says which is missing.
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
	costs := capacity.SizingFromFile(f).Work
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
		cores, _, miss := capacity.LoadCost(capacity.EstimateStandard(s), costs)
		if len(miss) > 0 {
			t.Skipf("unitcosts.json has no cost yet for %v; the dial runs bring them (#3391)", miss)
		}
		if est := cores * 1000; !capacity.Within(est, got, estimateMargin) {
			t.Errorf("%s: estimated %.2f millicores a system, the bench measured %.2f; want within %.0f%%", name, est, got, estimateMargin*100)
		}
	}
}

// The scaffold reads a fleet-of-one-standard run's CPU per system at its
// largest step that held, and leaves out dials, two replicas, simulated runs
// and runs of another scenario.
func TestBenchStandardRunsReadsCPUPerSystem(t *testing.T) {
	t.Parallel()
	step := func(systems int, held bool, mc, pg float64) map[string]any {
		return map[string]any{"systems": systems, "held": held, "evaluator_millicores": mc, "postgres_millicores": pg}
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
	if len(got) != 1 || got["mr65"] != 0.4 {
		t.Fatalf("runs %v, want mr65 at 800 millicores over 2,000 systems", got)
	}
}
