package sim

import (
	"slices"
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

// supply is a fed component's power as last read: whether an outlet feeding
// it is on, when the run of supply that reaches then began (Back, zero for all
// along) and the cut before it (Cut, zero for none known), at At.
type supply struct {
	On        bool
	Back, Cut time.Time
	At        time.Time
}

// supplyFrom reads a component's supply from the outlets feeding it alone, by
// their last switch stamps: the earliest switch-on among the outlets on,
// carried back through any outlet whose last spell on overlaps it, so an outlet
// switched on while another still held the component up costs no boot. The
// cut is the last switch-off at or before that return. Pure.
func supplyFrom(outlets []spec.Outlet, at time.Time) supply {
	out := supply{At: at}
	for _, o := range outlets {
		if !o.On {
			continue
		}
		if o.OnAt.IsZero() {
			return supply{On: true, At: at} // on all along
		}
		if !out.On || o.OnAt.Before(out.Back) {
			out.Back = o.OnAt
		}
		out.On = true
	}
	if !out.On {
		for _, o := range outlets {
			if o.OffAt.After(out.Cut) {
				out.Cut = o.OffAt
			}
		}
		return out
	}
	// Carry the return back through an off outlet whose last spell on covered
	// it: [OnAt, OffAt], with no OnAt on since the component started.
	for moved := true; moved; {
		moved = false
		for _, o := range outlets {
			if o.On || o.OffAt.Before(out.Back) {
				continue
			}
			if o.OnAt.IsZero() {
				return supply{On: true, At: at} // that outlet held it from the start to past the return
			}
			if o.OnAt.Before(out.Back) && !o.OnAt.After(o.OffAt) {
				out.Back, moved = o.OnAt, true
			}
		}
	}
	for _, o := range outlets {
		if !o.OffAt.IsZero() && !o.OffAt.After(out.Back) && o.OffAt.After(out.Cut) {
			out.Cut = o.OffAt
		}
	}
	return out
}

// nextSupply is the supply at at, given the one read before (nil for none).
// The outlets keep only their last switch stamps, so an outlet that held the
// component up all along and is then cycled while another holds it forgets
// that it ever did; the reading before remembers. Supplied then and now with
// no gap between (an outlet on through the whole span, or one that came back
// on before the last of those on at the earlier read went off), the run of
// supply is the one read before. Pure.
func nextSupply(prev *supply, outlets []spec.Outlet, at time.Time) supply {
	cur := supplyFrom(outlets, at)
	if prev == nil || !prev.On || !cur.On {
		return cur
	}
	var back, coverEnd time.Time
	for _, o := range outlets {
		if o.On && !o.OnAt.After(prev.At) {
			return supply{On: true, Back: prev.Back, Cut: prev.Cut, At: at} // on through the span
		}
		if o.On && (back.IsZero() || o.OnAt.Before(back)) {
			back = o.OnAt
		}
		if o.OffAt.After(prev.At) && o.OffAt.After(coverEnd) {
			coverEnd = o.OffAt
		}
	}
	if !coverEnd.IsZero() && !coverEnd.Before(back) {
		return supply{On: true, Back: prev.Back, Cut: prev.Cut, At: at}
	}
	return cur
}

// dark says whether a component with this supply is dark at now, and since
// when: dark while unsupplied, dated from the cut, and for boot after the run
// of supply began, dated from the cut before it (the return itself when no
// cut is known). Pure.
func (s supply) dark(boot time.Duration, now time.Time) (since time.Time, dark bool) {
	if !s.On {
		return s.Cut, true
	}
	if s.Back.IsZero() || !now.Before(s.Back.Add(boot)) {
		return time.Time{}, false
	}
	if !s.Cut.IsZero() {
		return s.Cut, true
	}
	return s.Back, true
}

// powerDark says whether a component fed by these outlets is dark at now, and
// since when, read from the outlets alone (supplyFrom): dark while none is on,
// and for boot after power returns. The outlets are the ones found feeding it;
// none found is no say, so the component is up. Pure.
func powerDark(outlets []spec.Outlet, boot time.Duration, now time.Time) (since time.Time, dark bool) {
	if len(outlets) == 0 {
		return time.Time{}, false
	}
	return supplyFrom(outlets, now).dark(boot, now)
}

// powerWants is what the outlets want of the components they feed now: each
// fed component dark by its supply (nextSupply over the one read at the settle
// before), unplugged since its cut. A feed whose source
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
			os = heldOutlets(d.Outlets(), func(path string) (string, bool) { return e.arb.HeldPin(id, path) })
		}
		read[id] = os
		return os
	}
	// Each fed component's supply as the settle before read it, so a run of
	// supply the outlets' stamps no longer show is kept (nextSupply).
	e.supplyMu.Lock()
	prev := e.supply
	e.supplyMu.Unlock()
	next := make(map[string]supply, len(wiring))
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
		if len(found) == 0 {
			delete(next, id)
			continue
		}
		var before *supply
		if s, ok := prev[id]; ok {
			before = &s
		}
		sup := nextSupply(before, found, now)
		next[id] = sup
		if since, dark := sup.dark(d.bootDelay, now); dark {
			out[id] = Want{Impairment: impair.Impairment{Unplugged: true}, Since: since}
		}
	}
	e.supplyMu.Lock()
	e.supply = next
	e.supplyMu.Unlock()
	return out
}

// heldOutlets is the outlets as the pins held on them make them: an outlet
// whose state path a pin holds reads on or off by the pin, whether or not the
// settle has written it yet, so what it feeds goes dark in the settle the pin
// lands in (#3807). Pure.
func heldOutlets(outlets []spec.Outlet, held func(path string) (string, bool)) []spec.Outlet {
	out := slices.Clone(outlets)
	for i, o := range out {
		if o.StatePath == "" {
			continue
		}
		if v, ok := held(o.StatePath); ok {
			out[i].On = v == "on"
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

// SetBootDelay overrides the product's boot delay on this one component: a
// lab or a test modelling a slower component than its product (a 40 s codec
// behind a sensor's face, #2927). It is read each time the component's
// darkness is judged, so set it before power is cut.
func (d *Component) SetBootDelay(delay time.Duration) { d.bootDelay = delay }
