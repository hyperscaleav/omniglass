package sim

import (
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/sim/impair"
)

// A switch port's link follows what is plugged into it (#2875). A component
// whose state lists its ports (status.ports, each naming the host on its far
// end as neighbor_host, the Gantry PoE switch's shape) loses a port's link
// while that host is dark: unplugged by an operator, unpowered by its outlet
// (#2915), or offline under a scripted problem on the lab calendar (#3829), which
// is read off the calendar at the settle's time because no want holds it. The engine wants the port's link pinned
// down under LinkSource, derived afresh on every settle after the sources
// that darken a component, and the switch reports the port down
// (ifOperStatus) until the peer answers again. It darkens nothing itself.

// LinkSource is the arbiter source a switch port's lost link is pinned under.
const LinkSource = "link"

// linkWants is what the dark peers want of the switches they are plugged
// into now: each port whose neighbor_host is a component the arbiter
// resolves dark (held unplugged, or offline under a scripted problem), its link
// pinned down.
func (e *Engine) linkWants(now time.Time) map[string]Want {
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
		var pins []Pin
		for i, p := range ports {
			m, _ := p.(map[string]any)
			host, _ := m["neighbor_host"].(string)
			id, ok := byHost[host]
			if !ok || id == d.ComponentID || !dark[id] {
				continue
			}
			pins = append(pins, Pin{Path: fmt.Sprintf("status.ports.%d.link", i), Value: "down"})
		}
		if len(pins) > 0 {
			out[d.ComponentID] = Want{Pins: pins}
		}
	}
	return out
}

// CableSource is the arbiter source a pulled cable's far end is darkened under
// (#3807).
const CableSource = "cable"

// pulledCable is the path of a port's cable marker, which a cable fault pins
// to "pulled".
func pulledCable(port int) string { return fmt.Sprintf("status.ports.%d.cable", port) }

// cableWants darkens the far end of every switch port whose cable is held
// pulled: with no cable there is no path to it, so it answers nothing. The
// cable is pulled only by a pin, so it reads the held pin and not the state,
// and the far end goes dark in the settle the pin lands in, not one later.
func (e *Engine) cableWants(_ time.Time) map[string]Want {
	comps := e.Components()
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
			if cable, _ := e.arb.HeldPin(d.ComponentID, pulledCable(i)); cable != "pulled" {
				continue
			}
			m, _ := p.(map[string]any)
			host, _ := m["neighbor_host"].(string)
			if id, ok := byHost[host]; ok && id != d.ComponentID {
				out[id] = Want{Impairment: impair.Impairment{Unplugged: true}}
			}
		}
	}
	return out
}
