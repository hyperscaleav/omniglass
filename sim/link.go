package sim

import (
	"fmt"
	"time"
)

// A switch port's link follows what is plugged into it (#2875). A component
// whose state lists its ports (status.ports, each naming the host on its far
// end as neighbor_host, the Gantry PoE switch's shape) loses a port's link
// while that host is dark: unplugged by an operator or a scripted problem, or
// unpowered by its outlet (#2915). The engine wants the port's link pinned
// down under LinkSource, derived afresh on every settle after the sources
// that darken a component, and the switch reports the port down
// (ifOperStatus) until the peer answers again. It darkens nothing itself.

// LinkSource is the arbiter source a switch port's lost link is pinned under.
const LinkSource = "link"

// linkWants is what the dark peers want of the switches they are plugged
// into now: each port whose neighbor_host is a component the arbiter
// resolves unplugged, its link pinned down.
func (e *Engine) linkWants(_ time.Time) map[string]Want {
	comps := e.Components()
	dark := e.arb.Resolved()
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
			if !ok || id == d.ComponentID || !dark[id].Unplugged {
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
