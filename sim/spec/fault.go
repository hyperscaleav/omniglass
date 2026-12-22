package spec

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Fault is a named way a component fails inside itself, not on the network
// (#3175, ADR-3175): a lamp near the end of its life, a filter due a clean, no
// signal on an input. A family declares its faults as data, each the state
// paths it holds and the values it holds them at; a scene or an operator plants
// one on a component by its name, the simulator holds its paths through the
// impairment arbiter, and clearing it puts them back. A driver then reads the
// fault the way it reads the real one, off the component's own faces.
type Fault struct {
	// Name is what a scene and an operator plant it by (no-sync).
	Name string
	// Summary says what it is, in one line, where the console offers it.
	Summary string
	// Input, when set, is the state path of the component's selected input: the
	// fault takes an input, the selected one unless one is named, and
	// "{input}" in a pin's path or value stands for it. A fault that lists
	// Inputs and no Input takes an input with no selection of its own (an
	// output of a router), which must be named.
	Input string
	// Inputs are the inputs it may be planted on.
	Inputs []string
	// Pins are the state paths it holds.
	Pins []FaultPin
	// Dark says the component itself answers nothing while the fault is
	// planted, as a PDU does that has lost its mains (#3807).
	Dark bool
}

// FaultPin holds one state path at a value, written as a pin is (a number, a
// word).
type FaultPin struct {
	Path, Value string
}

// inputToken is what a pin's path names the fault's input by.
const inputToken = "{input}"

// TakesInput reports whether the fault is planted on an input.
func (f Fault) TakesInput() bool { return f.Input != "" || len(f.Inputs) > 0 }

// Resolve is the pins the fault holds on a component, read reading its state:
// on the input named, or the selected one when none is. A fault that takes no
// input refuses one, and one that does refuses an input it does not offer.
func (f Fault) Resolve(input string, read func(path string) any) ([]FaultPin, error) {
	if !f.TakesInput() {
		if input != "" {
			return nil, fmt.Errorf("fault %s takes no input", f.Name)
		}
		return slices.Clone(f.Pins), nil
	}
	if input == "" && f.Input == "" {
		return nil, fmt.Errorf("fault %s needs an input (it offers %s)", f.Name, strings.Join(f.Inputs, ", "))
	}
	if input == "" {
		input, _ = read(f.Input).(string)
	}
	if !slices.Contains(f.Inputs, input) {
		return nil, fmt.Errorf("fault %s offers no input %q (it offers %s)", f.Name, input, strings.Join(f.Inputs, ", "))
	}
	out := make([]FaultPin, len(f.Pins))
	for i, p := range f.Pins {
		out[i] = FaultPin{Path: strings.ReplaceAll(p.Path, inputToken, input), Value: strings.ReplaceAll(p.Value, inputToken, input)}
	}
	return out, nil
}

// validateFaults refuses a fault the component could not hold: no name, a
// name twice, no pins, an input path or a pin path its state does not hold
// (each input's, for one that takes an input; a list's element is named by its
// index), or "{input}" in a fault that takes none.
func validateFaults(family string, state map[string]any, faults []Fault) error {
	has := func(path string) bool { return stateHas(state, path) }
	seen := map[string]bool{}
	for _, f := range faults {
		switch {
		case f.Name == "":
			return fmt.Errorf("family %q has a fault with no name", family)
		case seen[f.Name]:
			return fmt.Errorf("family %q lists fault %q twice", family, f.Name)
		case len(f.Pins) == 0:
			return fmt.Errorf("family %q fault %q holds nothing", family, f.Name)
		case f.Input != "" && !has(f.Input), f.Input != "" && len(f.Inputs) == 0:
			return fmt.Errorf("family %q fault %q takes an input its state does not hold", family, f.Name)
		}
		seen[f.Name] = true
		inputs := f.Inputs
		if !f.TakesInput() {
			inputs = []string{""}
		}
		for _, p := range f.Pins {
			if !f.TakesInput() && (strings.Contains(p.Path, inputToken) || strings.Contains(p.Value, inputToken)) {
				return fmt.Errorf("family %q fault %q names an input and takes none", family, f.Name)
			}
			for _, in := range inputs {
				if path := strings.ReplaceAll(p.Path, inputToken, in); !has(path) {
					return fmt.Errorf("family %q fault %q holds %s, which its state does not hold", family, f.Name, path)
				}
			}
		}
	}
	return nil
}

// stateHas says whether the state tree holds a dotted path; a list's element
// is named by its index (#3220: a DSP's strip).
func stateHas(state map[string]any, path string) bool {
	var cur any = state
	for _, seg := range strings.Split(path, ".") {
		switch node := cur.(type) {
		case map[string]any:
			var ok bool
			if cur, ok = node[seg]; !ok {
				return false
			}
		case []any:
			i, err := strconv.Atoi(seg)
			if err != nil || i < 0 || i >= len(node) {
				return false
			}
			cur = node[i]
		default:
			return false
		}
	}
	return true
}

// mergeState is src deep-merged over a copy of dst: maps merge, any other
// value (a list too) is replaced, as a model's state is over its family's.
func mergeState(dst, src map[string]any) map[string]any {
	out := make(map[string]any, len(dst)+len(src))
	for k, v := range dst {
		out[k] = v
	}
	for k, v := range src {
		sm, sok := v.(map[string]any)
		dm, dok := out[k].(map[string]any)
		if sok && dok {
			out[k] = mergeState(dm, sm)
			continue
		}
		out[k] = v
	}
	return out
}

// FaultsOfProduct is the faults a product's component may be planted with: the
// family's and the product's own.
func FaultsOfProduct(r Resolved) []Fault {
	return append(FaultsOf(r.Definition), slices.Clone(r.Model.Faults)...)
}

// FaultsOf is the faults a definition declares, none for one that declares
// none.
func FaultsOf(d Definition) []Fault {
	if f, ok := d.(*Family); ok {
		return slices.Clone(f.s.Faults)
	}
	return nil
}

// CheckFault refuses a fault planted on a component of the definition that
// the definition does not declare, an input on a fault that takes none, no
// input on a fault that needs one named (it reads no selected input), or an
// input its fault does not offer, naming what it offers.
func CheckFault(d Definition, name, input string) error {
	return CheckFaultIn(FaultsOf(d), name, input)
}

// CheckFaultIn is CheckFault against the faults a component offers (a
// product's, FaultsOfProduct).
func CheckFaultIn(faults []Fault, name, input string) error {
	names := make([]string, len(faults))
	for i, f := range faults {
		names[i] = f.Name
	}
	i := slices.IndexFunc(faults, func(f Fault) bool { return f.Name == name })
	switch {
	case i < 0 && len(faults) == 0:
		return fmt.Errorf("fault %s: the component's simulated family declares no faults", name)
	case i < 0:
		return fmt.Errorf("fault %s is not one the component's family declares (it offers %s)", name, strings.Join(names, ", "))
	case input != "" && !faults[i].TakesInput():
		return fmt.Errorf("fault %s takes no input", name)
	case input == "" && faults[i].Input == "" && len(faults[i].Inputs) > 0:
		return fmt.Errorf("fault %s needs an input (it offers %s)", name, strings.Join(faults[i].Inputs, ", "))
	case input != "" && !slices.Contains(faults[i].Inputs, input):
		return fmt.Errorf("fault %s offers no input %q (it offers %s)", name, input, strings.Join(faults[i].Inputs, ", "))
	}
	return nil
}
