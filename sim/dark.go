package sim

import (
	"time"

	"github.com/hyperscaleav/omniglass/sim/impair"
	"github.com/hyperscaleav/omniglass/sim/world"
)

// A component is held off when another source holds it unplugged (an operator,
// a fault that leaves it dark) or when a scripted problem on the lab calendar has
// it offline right now (#3829). The held wants sit in the arbiter and answer the
// first. Scripted problems are not held: they are read off the calendar at the
// settle's time, so they have to be asked about on their own. A component held
// off has no power (#3831, declared.go), and what follows from that follows
// from the declarations.

// isDark says whether a component is held off, given what the other sources of
// the arbiter hold on it and whether a scripted problem has it offline. Pure.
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
