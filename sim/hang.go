package sim

import (
	"time"

	"github.com/hyperscaleav/omniglass/sim/impair"
)

// A component can lock up (#3633): a named fault holds a state path, the
// family's Hung says that path means it has stopped, and until it is
// rebooted the component answers nothing on the network, as a real one that
// has hung does. The darkness is the network's unplugged, wanted of the
// impairment arbiter under HangSource and applied like an operator's unplug,
// so it needs what every unplug needs (NET_ADMIN, --impairments). A reboot
// clears it by making Hung read false again; nothing here undoes the fault
// itself, which an operator clears as any other.

// HangSource is the arbiter source a locked-up component's darkness is
// wanted under.
const HangSource = "hang"

// hangWants is what the locked-up components want of the network now: each
// dark. Derived afresh on every settle, so a reboot lets go on the next one.
func (e *Engine) hangWants(_ time.Time) map[string]Want {
	var out map[string]Want
	for _, d := range e.Components() {
		if d.Hung() {
			if out == nil {
				out = map[string]Want{}
			}
			out[d.ComponentID] = Want{Impairment: impair.Impairment{Unplugged: true}}
		}
	}
	return out
}

// Hung says whether the component has locked up and not been rebooted.
func (d *Component) Hung() bool {
	return d.hung != nil && d.hung(goComponent{d})
}

// CanHang says whether any component the engine serves can lock up, so a
// runner knows to settle the arbiter on a beat of its own.
func (e *Engine) CanHang() bool {
	for _, d := range e.Components() {
		if d.hung != nil {
			return true
		}
	}
	return false
}
