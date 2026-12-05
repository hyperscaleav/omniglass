package spectest

import (
	"fmt"
	"strconv"

	"github.com/hyperscaleav/omniglass/sim/spec"
)

// Plant holds the family's named fault on the fake (#3175, #3220), on the
// input named or the one it has selected, writing each pin as the simulator's
// arbiter would: true and false as a switch, a number as a number, any other
// word as text. A family's test plants a fault and reads its own faces to see
// the fault the way a driver would.
func Plant(f *Fake, name, input string) error {
	for _, fault := range f.Spec.Faults {
		if fault.Name != name {
			continue
		}
		pins, err := fault.Resolve(input, f.Read)
		if err != nil {
			return err
		}
		for _, p := range pins {
			if err := f.Write(p.Path, pinValue(p.Value)); err != nil {
				return err
			}
		}
		return nil
	}
	return fmt.Errorf("family %s declares no fault %s", f.Spec.Name, name)
}

// pinValue is a pin's text as the value it holds.
func pinValue(s string) any {
	switch s {
	case "true":
		return true
	case "false":
		return false
	}
	if n, err := strconv.ParseFloat(s, 64); err == nil {
		return n
	}
	return s
}

// FaultNames is the names of the faults a family declares, in its order.
func FaultNames(s spec.Spec) []string {
	out := make([]string, len(s.Faults))
	for i, f := range s.Faults {
		out[i] = f.Name
	}
	return out
}
