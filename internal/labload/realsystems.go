package labload

import (
	"bytes"
	_ "embed"
	"fmt"
	"slices"

	"gopkg.in/yaml.v3"
)

// Real systems (#3454): what one real system of a reference standard does a
// second, each figure with what it rests on and where it came from
// (realsystems.yaml). cmd/capacitygen sets them beside the standard's
// estimate and what the bench measured, on the scaling page.

//go:embed realsystems.yaml
var realSystemsYAML []byte

// What a real figure rests on.
const (
	// BasisLab is a figure that is the estimate's own: the real system is
	// polled as the lab's drivers poll it, so no value is written.
	BasisLab = "lab"
	// BasisEstimate is a figure reasoned from the device list and the
	// timetable, its arithmetic in its source.
	BasisEstimate = "estimate"
	// BasisUnknown is a figure with nothing to go on.
	BasisUnknown = "unknown"
)

// The figures a real system carries, by the names the file and the table
// use.
const (
	FigureSamples     = "samples_per_s"
	FigureChanges     = "changes_per_s"
	FigureEvaluations = "evaluations_per_s"
	FigureEventLines  = "event_lines_per_s"
)

// RealFigureNames are the figures, in the order the table lists them.
func RealFigureNames() []string {
	return []string{FigureSamples, FigureChanges, FigureEvaluations, FigureEventLines}
}

// RealFigure is one figure of a real system.
type RealFigure struct {
	Basis  string   `yaml:"basis" json:"basis"`
	Value  *float64 `yaml:"value,omitempty" json:"value,omitempty"`
	Source string   `yaml:"source" json:"source"`
}

// RealSystem is one real system of a standard: its figures by name.
type RealSystem struct {
	Standard string                `yaml:"standard" json:"standard"`
	Figures  map[string]RealFigure `yaml:"figures" json:"figures"`
}

// RealSystems are the real systems the file holds, each checked.
func RealSystems() ([]RealSystem, error) { return ParseRealSystems(realSystemsYAML) }

// ParseRealSystems reads the file, refusing an unknown field, a standard
// named twice or not a standard of the scenario, a figure missing or not
// known, one with no source, an estimate with no value or a negative one,
// and a lab or unknown figure that writes a value.
func ParseRealSystems(b []byte) ([]RealSystem, error) {
	var f struct {
		Systems []RealSystem `yaml:"systems"`
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("labload: real systems: %w", err)
	}
	variants, err := Variants()
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, s := range f.Systems {
		if _, ok := variants[s.Standard]; !ok || seen[s.Standard] {
			return nil, fmt.Errorf("labload: real systems: %q is not a standard of the %s scenario, or is named twice", s.Standard, Scenario)
		}
		seen[s.Standard] = true
		for name, fig := range s.Figures {
			if !slices.Contains(RealFigureNames(), name) {
				return nil, fmt.Errorf("labload: real systems: %s: no figure %q (want one of %v)", s.Standard, name, RealFigureNames())
			}
			if fig.Source == "" {
				return nil, fmt.Errorf("labload: real systems: %s %s: no source", s.Standard, name)
			}
			switch fig.Basis {
			case BasisEstimate:
				if fig.Value == nil || *fig.Value < 0 {
					return nil, fmt.Errorf("labload: real systems: %s %s: an estimate needs a value of 0 or more", s.Standard, name)
				}
			case BasisLab, BasisUnknown:
				if fig.Value != nil {
					return nil, fmt.Errorf("labload: real systems: %s %s: a %s figure writes no value", s.Standard, name, fig.Basis)
				}
			default:
				return nil, fmt.Errorf("labload: real systems: %s %s: basis %q (want %s, %s or %s)", s.Standard, name, fig.Basis, BasisLab, BasisEstimate, BasisUnknown)
			}
		}
		for _, name := range RealFigureNames() {
			if _, ok := s.Figures[name]; !ok {
				return nil, fmt.Errorf("labload: real systems: %s: no %s (write it %s when nothing is known)", s.Standard, name, BasisUnknown)
			}
		}
	}
	return f.Systems, nil
}
