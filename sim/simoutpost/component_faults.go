package simoutpost

import (
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/impair"
)

// impairmentOf is the simulator's impairment from the wire's.
func impairmentOf(w collection.SimImpairment) impair.Impairment {
	imp := impair.Impairment{Unplugged: w.Unplugged, LatencyMs: w.LatencyMs, JitterMs: w.JitterMs, LossPct: w.LossPct, RateKbit: w.RateKbit}
	for _, f := range w.Faults {
		imp.Faults = append(imp.Faults, impair.ComponentFault{Name: f.Name, Input: f.Input})
	}
	return imp
}

// operatorWants is what the operator's stored impairments want of the served
// components, by component id: each link's impairment, and each component fault
// (#3175) as the pins it holds on the live component. A fault that holds nothing
// (one its family does not declare, an input it does not offer) is returned
// as an error; the rest still hold. A stored impairment of a component the
// engine does not serve keeps its link, which the arbiter admits on its own.
func operatorWants(served []*sim.Component, stored map[string]impair.Impairment) (map[string]sim.Want, []error) {
	byID := make(map[string]*sim.Component, len(served))
	for _, d := range served {
		byID[d.ComponentID] = d
	}
	out := make(map[string]sim.Want, len(stored))
	var errs []error
	for id, imp := range stored {
		w := sim.Want{Impairment: impair.Impairment{Unplugged: imp.Unplugged, LatencyMs: imp.LatencyMs, JitterMs: imp.JitterMs,
			LossPct: imp.LossPct, RateKbit: imp.RateKbit}}
		if d, ok := byID[id]; ok && len(imp.Faults) > 0 {
			pins, err := d.FaultPins(imp.Faults)
			w.Pins = pins
			// A fault that leaves the component dark (a PDU's lost mains)
			// unplugs it, so its own network goes with its outlets (#3807).
			w.Impairment.Unplugged = w.Impairment.Unplugged || d.FaultsDark(imp.Faults)
			if err != nil {
				errs = append(errs, err)
			}
		}
		out[id] = w
	}
	return out, errs
}
