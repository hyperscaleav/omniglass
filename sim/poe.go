package sim

import (
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/sim/impair"
)

// A switch powers some of what is plugged into it over PoE (#3807). A component
// whose state lists its ports (status.ports, the Gantry PoE switch's shape)
// marks each port whose component it powers with poe_capable. That component goes
// dark when the switch does (unplugged, unpowered by its outlet, or offline under a scripted problem), and when a
// fault holds the port's poe marker off. A component the switch does not power
// loses only its network with the switch, which the path links cover. It is
// wanted afresh on every settle, after the sources that darken a switch and
// before the links that follow a dark peer.

// PoESource is the arbiter source a cut PoE port's component is darkened under.
const PoESource = "poe"

// poeCut says whether a port's component loses its power: the port powers it, and
// either its switch is dark or a pin holds its power off. Pure.
func poeCut(capable, switchDark bool, heldPoE string) bool {
	return capable && (switchDark || heldPoE == "off")
}

// poeWants darkens the component on every PoE port that is cut now. It reads the
// held pin and the dark set, not the state, so the component goes dark in
// the settle the cause lands in and not one later.
func (e *Engine) poeWants(now time.Time) map[string]Want {
	comps := e.Components()
	dark := e.darkNow(comps, now)
	byHost := make(map[string]string, len(comps))
	for _, d := range comps {
		if d.Hostname != "" {
			byHost[d.Hostname] = d.ComponentID
		}
	}
	out := map[string]Want{}
	for _, d := range comps {
		ports, _ := d.ReadPath("status.ports").([]any)
		for i, p := range ports {
			m, _ := p.(map[string]any)
			capable, _ := m["poe_capable"].(bool)
			held, _ := e.arb.HeldPin(d.ComponentID, fmt.Sprintf("status.ports.%d.poe", i))
			if !poeCut(capable, dark[d.ComponentID], held) {
				continue
			}
			host, _ := m["neighbor_host"].(string)
			if id, ok := byHost[host]; ok && id != d.ComponentID {
				out[id] = Want{Impairment: impair.Impairment{Unplugged: true}}
			}
		}
	}
	return out
}
