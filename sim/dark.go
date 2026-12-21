package sim

import (
	"time"

	"github.com/hyperscaleav/omniglass/sim/impair"
	"github.com/hyperscaleav/omniglass/sim/world"
)

// A component is dark when something holds it unplugged (an operator, an outlet,
// a switch, a cable, a lock-up) or when a scripted problem on the lab calendar has
// it offline right now (#3829). The held wants sit in the arbiter and answer the
// first. Scripted problems are not held: they are read off the calendar at the
// settle's time, so they have to be asked about on their own.

// isDark says whether a component is dark, given what the arbiter holds on it and
// whether a scripted problem has it offline. Pure.
func isDark(held impair.Impairment, scripted bool) bool {
	return held.Unplugged || scripted
}

// scriptedDark says whether a scripted problem has the component offline at now.
// A component the world does not place, or that fills no role in its room, has
// no problem to land on. It reads the world and the calendar, never the state.
func (e *Engine) scriptedDark(d *Component, now time.Time) bool {
	w := e.World()
	slot := w.SlotOf(d.Hostname)
	place, placed := w.PlaceComponent(d.Hostname)
	if !placed || slot == "" {
		return false
	}
	_, down := e.scriptedOffline(world.Listing{Name: d.Hostname, Slot: slot, Site: place.Site, Building: place.Building, Room: place.Room}, now)
	return down
}

// darkNow is the set of component ids dark at now, from the held wants as they
// stand in this settle and the scripted problems on the calendar. A derivation
// that follows a dark component (a link, a PoE port) asks this and not
// Arbiter.Resolved alone, which holds no scripted problem.
func (e *Engine) darkNow(comps []*Component, now time.Time) map[string]bool {
	held := e.arb.Resolved()
	out := make(map[string]bool, len(held))
	for _, d := range comps {
		if isDark(held[d.ComponentID], e.scriptedDark(d, now)) {
			out[d.ComponentID] = true
		}
	}
	return out
}
