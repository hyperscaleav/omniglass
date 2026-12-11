package main

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/labload"
)

// The bench beside a real system (#3454): for each reference standard, one
// system's work a second three ways: the standard's estimate (read from the
// lab's catalog), what the bench measured for a fleet of it (its production
// candidate's largest one-replica step that held, in eval-bench.json), and a
// real system's (labload.RealSystems, each figure with what it rests on),
// with the bench's ratio to each. Nothing in it is hand-written here: a
// figure a source lacks is null, and the table says why.

// CompareGeneratedBy is the generated_by line of standardcompare.json.
const CompareGeneratedBy = "make gen (cmd/capacitygen)"

// CompareFile is docs/src/generated/standardcompare.json.
type CompareFile struct {
	GeneratedBy string            `json:"generated_by"`
	BenchSource string            `json:"bench_source"`
	Standards   []CompareStandard `json:"standards"`
}

// CompareStandard is one reference standard's figures.
type CompareStandard struct {
	Name    string `json:"name"`
	Variant string `json:"variant,omitempty"`
	// BenchSystems is the fleet size of the bench step read, 0 with none.
	BenchSystems int             `json:"bench_systems"`
	BenchDate    string          `json:"bench_date,omitempty"`
	Figures      []CompareFigure `json:"figures"`
}

// CompareFigure is one figure three ways, a second per system.
type CompareFigure struct {
	Figure   string   `json:"figure"`
	Estimate float64  `json:"estimate"`
	Bench    *float64 `json:"bench"`
	Real     *float64 `json:"real"`
	// RealBasis and RealSource say what the real figure rests on; empty for
	// a standard with no real system on file.
	RealBasis  string `json:"real_basis,omitempty"`
	RealSource string `json:"real_source,omitempty"`
	// BenchToEstimate and BenchToReal are the bench's figure over the
	// other, null when either is missing or the other is zero.
	BenchToEstimate *float64 `json:"bench_to_estimate"`
	BenchToReal     *float64 `json:"bench_to_real"`
}

// benchStandardRuns is eval-bench.json as the comparison reads it.
type benchStandardRuns struct {
	Sections []struct {
		Measurement bool `json:"measurement"`
		Runs        []struct {
			Date        string `json:"date"`
			Measurement bool   `json:"measurement"`
			Settings    struct {
				Scenario string `json:"scenario"`
				Standard string `json:"standard"`
			} `json:"settings"`
			Capacity []struct {
				Candidate string `json:"candidate"`
				Replicas  int    `json:"replicas"`
				Dial      string `json:"dial"`
				Steps     []struct {
					Systems   int                  `json:"systems"`
					Held      bool                 `json:"held"`
					KeptUp    bool                 `json:"kept_up"`
					PerSystem *capacity.SystemLoad `json:"per_system"`
				} `json:"steps"`
			} `json:"capacity"`
		} `json:"runs"`
	} `json:"sections"`
}

// measuredStep is one standard's bench figures: the step read and its run.
type measuredStep struct {
	systems int
	date    string
	load    capacity.SystemLoad
}

// benchPerSystem is, per standard, the production candidate's largest
// one-replica step that held and carries per-system figures, of the newest
// measured run of a fleet of that standard of scenario.
func benchPerSystem(src NamedBytes, scenario string) map[string]measuredStep {
	return benchStepsBy(src, scenario, func(held, _ bool) bool { return held })
}

// benchStepsBy is benchPerSystem with the steps it may read chosen by take,
// from whether a step held (came in time) and kept up.
func benchStepsBy(src NamedBytes, scenario string, take func(held, keptUp bool) bool) map[string]measuredStep {
	var eb benchStandardRuns
	_ = json.Unmarshal(src.Data, &eb)
	out := map[string]measuredStep{}
	for _, s := range eb.Sections {
		for _, r := range s.Runs {
			if !s.Measurement || !r.Measurement || r.Settings.Standard == "" || r.Settings.Scenario != scenario {
				continue
			}
			for _, c := range r.Capacity {
				if c.Candidate != productionCandidate || c.Replicas > 1 || c.Dial != "" {
					continue
				}
				var best *measuredStep
				for _, st := range c.Steps {
					if take(st.Held, st.KeptUp) && st.PerSystem != nil && (best == nil || st.Systems > best.systems) {
						best = &measuredStep{systems: st.Systems, date: r.Date, load: *st.PerSystem}
					}
				}
				if prev, ok := out[r.Settings.Standard]; best != nil && (!ok || best.date >= prev.date) {
					out[r.Settings.Standard] = *best
				}
			}
		}
	}
	return out
}

// benchTransitionShares is, per standard the bench ran, each event kind's
// transitions over its evaluations at its largest step that kept up (on
// time or late): how often that standard's rules open or clear a mark
// (#3454).
func benchTransitionShares(src NamedBytes, scenario string) map[string]capacity.KindRates {
	out := map[string]capacity.KindRates{}
	for name, st := range benchStepsBy(src, scenario, func(_, keptUp bool) bool { return keptUp }) {
		ev, tr := st.load.EvaluationsByKind, st.load.TransitionsByKind
		var r capacity.KindRates
		if ev.ComponentEvent > 0 {
			r.ComponentEvent = tr.ComponentEvent / ev.ComponentEvent
		}
		if ev.SystemEvent > 0 {
			r.SystemEvent = tr.SystemEvent / ev.SystemEvent
		}
		if r.Total() > 0 {
			out[name] = r
		}
	}
	return out
}

// figureOf is load's figure by its name in labload.RealFigureNames.
func figureOf(l capacity.SystemLoad, name string) float64 {
	switch name {
	case labload.FigureSamples:
		return l.SamplesPerS
	case labload.FigureChanges:
		return l.ChangesPerS
	case labload.FigureEvaluations:
		return l.Evaluations()
	case labload.FigureEventLines:
		return l.EventLinesPerS
	}
	return 0
}

// GenerateStandardCompare builds standardcompare.json from the standards'
// estimates (the reference ones), the bench report and the real systems.
func GenerateStandardCompare(loads capacity.StandardLoadFile, bench NamedBytes, real []labload.RealSystem) ([]byte, error) {
	measured := benchPerSystem(bench, loads.Scenario)
	byName := map[string]labload.RealSystem{}
	for _, r := range real {
		byName[r.Standard] = r
	}
	f := CompareFile{GeneratedBy: CompareGeneratedBy, BenchSource: bench.Path, Standards: []CompareStandard{}}
	for _, s := range loads.Standards {
		if !s.Reference {
			continue
		}
		cs := CompareStandard{Name: s.Name, Variant: s.Variant}
		b, haveBench := measured[s.Name]
		if haveBench {
			cs.BenchSystems, cs.BenchDate = b.systems, b.date
		}
		rs, haveReal := byName[s.Name]
		for _, name := range labload.RealFigureNames() {
			fig := CompareFigure{Figure: name, Estimate: round6(figureOf(s.Load, name))}
			if haveBench {
				v := round6(figureOf(b.load, name))
				fig.Bench = &v
			}
			if haveReal {
				rf := rs.Figures[name]
				fig.RealBasis, fig.RealSource = rf.Basis, rf.Source
				switch rf.Basis {
				case labload.BasisLab:
					v := fig.Estimate
					fig.Real = &v
				case labload.BasisEstimate:
					v := round6(*rf.Value)
					fig.Real = &v
				}
			}
			fig.BenchToEstimate = ratio(fig.Bench, &fig.Estimate)
			fig.BenchToReal = ratio(fig.Bench, fig.Real)
			cs.Figures = append(cs.Figures, fig)
		}
		f.Standards = append(f.Standards, cs)
	}
	for _, r := range real {
		if !slices.ContainsFunc(f.Standards, func(s CompareStandard) bool { return s.Name == r.Standard }) {
			return nil, fmt.Errorf("capacitygen: real system %s is not a reference standard", r.Standard)
		}
	}
	out, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// ratio is a over b to two places, nil when either is missing or b is zero.
func ratio(a, b *float64) *float64 {
	if a == nil || b == nil || *b == 0 {
		return nil
	}
	v := math.Round(*a / *b * 100) / 100
	return &v
}

func round6(v float64) float64 { return math.Round(v*1e6) / 1e6 }
