package main

import (
	"encoding/json"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/labload"
)

// The comparison sets each reference standard's estimate beside the bench's
// largest held production step of the newest measured run of a fleet of it
// and a real system's figures: a lab figure is the estimate's, an estimate
// its own value, an unknown one null; a ratio is null where a side is
// missing or the other is zero. A standard that is no reference is left out,
// and a real system of one is refused.
func TestGenerateStandardCompare(t *testing.T) {
	t.Parallel()
	loads := capacity.StandardLoadFile{Scenario: "university", Standards: []capacity.StandardLoad{
		{Name: "lecture-hall", Reference: true, Load: capacity.SystemLoad{SamplesPerS: 2, ChangesPerS: 1, EventRuleEvalsPerS: 0.3, CalcEvalsPerS: 0.1}},
		{Name: "medium-classroom", Reference: true, Load: capacity.SystemLoad{SamplesPerS: 1}},
		{Name: "huddle-room", Load: capacity.SystemLoad{SamplesPerS: 1}},
	}}
	step := func(systems int, held bool, samples float64) map[string]any {
		return map[string]any{"systems": systems, "held": held, "per_system": map[string]any{"samples_per_s": samples, "changes_per_s": 0.5,
			"event_rule_evaluations_per_s": 0.2, "calc_evaluations_per_s": 0.1, "window_evaluations_per_s": 0, "event_lines_per_s": 0}}
	}
	run := func(date string, steps ...any) map[string]any {
		return map[string]any{"date": date, "measurement": true, "settings": map[string]any{"scenario": "university", "standard": "lecture-hall"},
			"capacity": []any{map[string]any{"candidate": "production", "replicas": 1, "steps": steps}}}
	}
	eb, err := json.Marshal(map[string]any{"sections": []any{map[string]any{"measurement": true, "runs": []any{
		run("2026-12-01", step(100, true, 9)),
		run("2026-12-09", step(100, true, 1.5), step(300, true, 2.2), step(500, false, 9)),
	}}}})
	if err != nil {
		t.Fatal(err)
	}
	v := func(f float64) *float64 { return &f }
	real := []labload.RealSystem{{Standard: "lecture-hall", Figures: map[string]labload.RealFigure{
		labload.FigureSamples:     {Basis: labload.BasisLab, Source: "s"},
		labload.FigureChanges:     {Basis: labload.BasisEstimate, Value: v(0.25), Source: "s"},
		labload.FigureEvaluations: {Basis: labload.BasisEstimate, Value: v(0.05), Source: "s"},
		labload.FigureEventLines:  {Basis: labload.BasisUnknown, Source: "s"},
	}}}
	b, err := GenerateStandardCompare(loads, NamedBytes{Path: "eval-bench.json", Data: eb}, real)
	if err != nil {
		t.Fatal(err)
	}
	var f CompareFile
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Standards) != 2 || f.Standards[0].Name != "lecture-hall" || f.Standards[1].Name != "medium-classroom" {
		t.Fatalf("standards %+v, want the two references", f.Standards)
	}
	hall := f.Standards[0]
	if hall.BenchSystems != 300 || hall.BenchDate != "2026-12-09" {
		t.Fatalf("bench step %d of %s, want the newest run's 300", hall.BenchSystems, hall.BenchDate)
	}
	by := map[string]CompareFigure{}
	for _, fig := range hall.Figures {
		by[fig.Figure] = fig
	}
	if s := by[labload.FigureSamples]; *s.Bench != 2.2 || *s.Real != 2 || *s.BenchToReal != 1.1 || *s.BenchToEstimate != 1.1 {
		t.Errorf("samples %+v", s)
	}
	if c := by[labload.FigureChanges]; *c.Real != 0.25 || *c.BenchToReal != 2 || c.RealBasis != labload.BasisEstimate {
		t.Errorf("changes %+v", c)
	}
	if e := by[labload.FigureEvaluations]; e.Estimate != 0.4 || *e.Bench != 0.3 || *e.BenchToReal != 6 {
		t.Errorf("evaluations %+v", e)
	}
	if l := by[labload.FigureEventLines]; l.Real != nil || l.BenchToReal != nil || l.BenchToEstimate != nil {
		t.Errorf("event lines %+v, want no real figure and no ratio", l)
	}
	for _, fig := range f.Standards[1].Figures {
		if fig.Bench != nil || fig.Real != nil || fig.RealBasis != "" {
			t.Errorf("medium classroom %+v, want no bench and no real figure", fig)
		}
	}
	real[0].Standard = "huddle-room"
	if _, err := GenerateStandardCompare(loads, NamedBytes{Data: eb}, real); err == nil {
		t.Error("a real system of a standard that is no reference was taken")
	}
}
