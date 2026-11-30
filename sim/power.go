package sim

import (
	"time"

	"github.com/hyperscaleav/omniglass/sim/impair"
	"github.com/hyperscaleav/omniglass/sim/spec"
)

// Power (#2915): a simulated power source's outlet powers what it feeds. A
// component's snapshot names the outlets that feed it (PoweredBy), which the
// simulator is handed from the platform's own power dependencies (#1648), so
// the simulator and the platform read one fact. While every outlet feeding a
// component is off, the component is dark from the cut; once one comes back on
// it stays dark for the component's boot delay (spec.Identity.BootDelay, data
// of its product) and then answers again. Several outlets feeding one
// component keep it up while any of them is on.
//
// Dark is the network's unplugged, wanted of the impairment arbiter under the
// source "power" (PowerSource) and applied by the impairer like an operator's
// unplug, so it needs what every unplug needs (NET_ADMIN, --impairments).

// Feed is one outlet that powers a component: the component id of the power
// source and the outlet's id as the source numbers it.
type Feed struct {
	Source string `json:"source"`
	Outlet string `json:"outlet"`
}

// PowerSource is the arbiter source the outlets' darkness is wanted under.
const PowerSource = "power"

// powerDark says whether a component fed by these outlets is dark at now, and
// since when: dark while none is on, and for boot after power returns. The
// outlets are the ones found feeding it; none found is no say, so the
// component is up. Power returns at the start of the run of supply that
// reaches now: the earliest switch-on among the outlets on, carried back
// through any outlet whose last on spell overlaps it, so an outlet switched on
// while another still held the component up costs no boot. The darkness dates
// from the last cut at or before that return (the return itself when no cut
// is known). Pure.
func powerDark(outlets []spec.Outlet, boot time.Duration, now time.Time) (since time.Time, dark bool) {
	if len(outlets) == 0 {
		return time.Time{}, false
	}
	var back time.Time // when the current run of supply began; zero is all along
	anyOn := false
	for _, o := range outlets {
		if !o.On {
			continue
		}
		if o.OnAt.IsZero() {
			return time.Time{}, false // on all along
		}
		if !anyOn || o.OnAt.Before(back) {
			back = o.OnAt
		}
		anyOn = true
	}
	if !anyOn {
		for _, o := range outlets {
			if o.OffAt.After(since) {
				since = o.OffAt
			}
		}
		return since, true
	}
	// Carry the return back through an off outlet whose last spell on covered
	// it: [OnAt, OffAt], with no OnAt on since the component started.
	for moved := true; moved; {
		moved = false
		for _, o := range outlets {
			if o.On || o.OffAt.Before(back) {
				continue
			}
			if o.OnAt.IsZero() {
				return time.Time{}, false // that outlet held it from the start to past the return
			}
			if o.OnAt.Before(back) && !o.OnAt.After(o.OffAt) {
				back, moved = o.OnAt, true
			}
		}
	}
	if !now.Before(back.Add(boot)) {
		return time.Time{}, false
	}
	since = back
	var cut time.Time
	for _, o := range outlets {
		if !o.OffAt.IsZero() && !o.OffAt.After(back) && o.OffAt.After(cut) {
			cut = o.OffAt
		}
	}
	if !cut.IsZero() {
		since = cut
	}
	return since, true
}

// powerWants is what the outlets want of the components they feed now: each
// fed component dark by powerDark, unplugged since its cut. A feed whose source
// this simulator does not serve, or whose outlet the source does not have,
// counts for nothing.
func (e *Engine) powerWants(now time.Time) map[string]Want {
	wiring := e.wiring()
	if len(wiring) == 0 {
		return nil
	}
	comps := e.Components()
	byID := make(map[string]*Component, len(comps))
	for _, d := range comps {
		byID[d.ComponentID] = d
	}
	read := map[string][]spec.Outlet{}
	outletsOf := func(id string) []spec.Outlet {
		if os, ok := read[id]; ok {
			return os
		}
		var os []spec.Outlet
		if d := byID[id]; d != nil {
			os = d.Outlets()
		}
		read[id] = os
		return os
	}
	out := map[string]Want{}
	for id, feeds := range wiring {
		d := byID[id]
		if d == nil {
			continue
		}
		var found []spec.Outlet
		for _, f := range feeds {
			for _, o := range outletsOf(f.Source) {
				if o.ID == f.Outlet {
					found = append(found, o)
					break
				}
			}
		}
		if since, dark := powerDark(found, d.bootDelay, now); dark {
			out[id] = Want{Impairment: impair.Impairment{Unplugged: true}, Since: since}
		}
	}
	return out
}

// wiring is the outlets feeding each component by id, as the last Sync was
// handed them.
func (e *Engine) wiring() map[string][]Feed {
	if w := e.power.Load(); w != nil {
		return *w
	}
	return nil
}

// Powered says whether any component the engine serves is fed by an outlet,
// so a runner knows to settle the arbiter on a beat of its own.
func (e *Engine) Powered() bool { return len(e.wiring()) > 0 }

// setWiring keeps the outlets each snapshot names, by component id.
func (e *Engine) setWiring(snapshots []ComponentSnapshot) {
	w := map[string][]Feed{}
	for _, s := range snapshots {
		if len(s.PoweredBy) > 0 {
			w[s.ComponentID] = append([]Feed(nil), s.PoweredBy...)
		}
	}
	e.power.Store(&w)
}

// Outlets is the component's outlets as its power face reads them now, nil
// for a component that powers nothing.
func (d *Component) Outlets() []spec.Outlet {
	if d.outlets == nil {
		return nil
	}
	return d.outlets(goComponent{d})
}

// BootDelay is how long the component takes to answer again once power
// returns to it: its product's (spec.Identity.BootDelay).
func (d *Component) BootDelay() time.Duration { return d.bootDelay }
