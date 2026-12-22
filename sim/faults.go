package sim

import (
	"errors"
	"fmt"
	"slices"

	"github.com/hyperscaleav/omniglass/sim/impair"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/wire"
)

// Fault is a state path the component holds off its default: a display powered
// off, an input switched away. Values are text, as the profile's enums are.
type Fault struct {
	Path    string
	Value   string
	Default string
}

// registerSets remembers the state paths a route sets from its body, once each.
func (d *Component) registerSets(sets []wire.Set) {
	for _, s := range sets {
		if !slices.Contains(d.setPaths, s.Path) {
			d.setPaths = append(d.setPaths, s.Path)
		}
	}
}

// Faults is every settable state path the component now holds off its default,
// in the order the profile declares them. A path the profile gives no default
// is never a fault, and a healthy component returns none. This is what the
// console's fault chip reads (#2462): the simulator's own account, so a
// reload shows it.
func (d *Component) Faults() []Fault {
	var out []Fault
	for _, path := range d.setPaths {
		def, ok := wire.DefaultAt(d.defaults, path)
		if !ok {
			continue
		}
		cur := d.ReadPath(path)
		if cur == nil {
			continue
		}
		if v := fmt.Sprint(cur); v != def {
			out = append(out, Fault{Path: path, Value: v, Default: def})
		}
	}
	return out
}

// FaultPins is the pins the planted component faults hold on the component
// (#3175): each by the name its family declares, on the input named or the one
// the component has selected now. A fault the family does not declare, or an
// input it does not offer, holds nothing and is returned as an error naming
// it; the others still hold.
func (d *Component) FaultPins(faults []impair.ComponentFault) ([]Pin, error) {
	var declared []spec.Fault
	if d.fam != nil {
		declared = d.fam.faults
	}
	var pins []Pin
	var errs []error
	for _, f := range faults {
		i := slices.IndexFunc(declared, func(x spec.Fault) bool { return x.Name == f.Name })
		if i < 0 {
			errs = append(errs, fmt.Errorf("%s: no fault %s in its family", d.Hostname, f.Name))
			continue
		}
		held, err := declared[i].Resolve(f.Input, d.ReadPath)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", d.Hostname, err))
			continue
		}
		for _, p := range held {
			pins = append(pins, Pin{Path: p.Path, Value: p.Value})
		}
	}
	return pins, errors.Join(errs...)
}

// FaultsDark says whether any of the planted component faults leaves the
// component itself dark (spec.Fault.Dark): a PDU that has lost its mains
// answers nothing (#3807). A fault the family does not declare adds nothing.
func (d *Component) FaultsDark(faults []impair.ComponentFault) bool {
	if d.fam == nil {
		return false
	}
	return slices.ContainsFunc(faults, func(f impair.ComponentFault) bool {
		return slices.ContainsFunc(d.fam.faults, func(x spec.Fault) bool { return x.Name == f.Name && x.Dark })
	})
}
