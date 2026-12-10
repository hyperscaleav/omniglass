package capacity

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
)

// StandardLoadsGeneratedBy is the generated_by line of standardloads.json.
const StandardLoadsGeneratedBy = "make gen (cmd/capacitygen)"

// StandardLoad is the estimated load of one system of a standard
// (EstimateStandard), as the sizing reads it by the standard's name.
type StandardLoad struct {
	Name string `json:"name"`
	// Variant names a standard that is a size of another as the variant it
	// is, parent/size (classroom/small for small-classroom, #3391); empty
	// for a standard of no parent.
	Variant string `json:"variant,omitempty"`
	// Reference is true for a standard the bench runs a fleet of.
	Reference bool `json:"reference,omitempty"`
	// Slots is how many slots of the standard the estimate fills.
	Slots int `json:"slots,omitempty"`
	// ChangesUpperBound is set when the estimate took every sample of a
	// product as a change, nothing saying how often its values change.
	ChangesUpperBound bool       `json:"changes_upper_bound,omitempty"`
	Load              SystemLoad `json:"load"`
}

// StandardLoadFile is docs/src/generated/standardloads.json: the lab
// scenario's standards, each estimated from its products and rules.
type StandardLoadFile struct {
	GeneratedBy string         `json:"generated_by"`
	Scenario    string         `json:"scenario"`
	Standards   []StandardLoad `json:"standards"`
}

// JSON renders the file as the generator writes it.
func (f StandardLoadFile) JSON() ([]byte, error) {
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// ParseStandardLoads reads the generated file, refusing an unknown field, a
// standard named twice and a negative rate.
func ParseStandardLoads(b []byte) (StandardLoadFile, error) {
	var f StandardLoadFile
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return StandardLoadFile{}, fmt.Errorf("parse standard loads: %w", err)
	}
	seen := map[string]bool{}
	for _, s := range f.Standards {
		if s.Name == "" || seen[s.Name] {
			return StandardLoadFile{}, fmt.Errorf("parse standard loads: standard %q is empty or named twice", s.Name)
		}
		seen[s.Name] = true
		if err := s.Load.check(); err != nil {
			return StandardLoadFile{}, fmt.Errorf("parse standard loads: %s: %w", s.Name, err)
		}
	}
	return f, nil
}

// check refuses a negative rate.
func (a SystemLoad) check() error {
	for _, k := range WorkKinds() {
		if a.rate(k) < 0 {
			return fmt.Errorf("%s is negative", k)
		}
	}
	for _, k := range RuleKinds() {
		if a.EvaluationsByKind.Of(k) < 0 || a.TransitionsByKind.Of(k) < 0 {
			return fmt.Errorf("%s evaluations or transitions are negative", k)
		}
	}
	return nil
}

// MixLoad is the load of a mix of standards, each by its count: a standard
// in own (an operator's own estimate, which wins) or else in known (the
// shipped estimates). A standard in neither is an error naming it.
func MixLoad(mix map[string]int, known, own []StandardLoad) (SystemLoad, int, error) {
	by := map[string]SystemLoad{}
	for _, s := range known {
		by[s.Name] = s.Load
	}
	for _, s := range own {
		if err := s.Load.check(); err != nil {
			return SystemLoad{}, 0, fmt.Errorf("capacity: standard %q: %w", s.Name, err)
		}
		by[s.Name] = s.Load
	}
	names := make([]string, 0, len(mix))
	for n := range mix {
		names = append(names, n)
	}
	sort.Strings(names)
	var out SystemLoad
	systems := 0
	for _, n := range names {
		c := mix[n]
		if c < 0 {
			return SystemLoad{}, 0, fmt.Errorf("capacity: standard %q: %d systems, want 0 or more", n, c)
		}
		l, ok := by[n]
		if !ok {
			return SystemLoad{}, 0, fmt.Errorf("%w: %q", ErrUnknownStandard, n)
		}
		out = out.Add(l.Scale(float64(c)))
		systems += c
	}
	return out, systems, nil
}

// ErrUnknownStandard is a mix naming a standard with no estimate.
var ErrUnknownStandard = errors.New("capacity: no load estimate for standard")

// LoadOf is a standard's shape as the sizing reads it: its estimated load.
func LoadOf(s StandardShape) StandardLoad {
	return StandardLoad{Name: s.Name, Slots: len(s.Slots), ChangesUpperBound: s.ChangesUpperBound, Load: EstimateStandard(s)}
}
