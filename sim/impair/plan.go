// Package impair breaks simulated components on purpose: unplugged (dark on
// every protocol), slow, lossy or rate-limited, applied in the network the
// simulator shares with its outpost, so a collector sees exactly what a failing
// component would show. It also makes ping truthful: every loopback address
// answers ICMP, so the addresses that are not components are told to stay
// silent. Applying needs NET_ADMIN.
package impair

import (
	"fmt"
	"math"
	"net/netip"
	"slices"
	"strings"
)

// Impairment is what is wrong with one simulated component. The zero value is a
// healthy component.
type Impairment struct {
	Unplugged bool    `json:"unplugged"`
	LatencyMs int     `json:"latency_ms"`
	JitterMs  int     `json:"jitter_ms"`
	LossPct   float64 `json:"loss_pct"`
	RateKbit  int     `json:"rate_kbit"`
	// Faults are what is wrong inside the component, not on its link (#3175):
	// named faults its family declares, which the simulator holds as pins.
	// The network's plan never reads them.
	Faults []ComponentFault `json:"faults,omitempty"`
}

// ComponentFault is one named fault planted inside a component (#3175): its name
// as the component's family declares it (lamp-near-end, no-sync), and for a
// fault that takes one, the input it is on (empty: the selected one).
type ComponentFault struct {
	Name  string `json:"name"`
	Input string `json:"input,omitempty"`
}

// MaxComponentFaults bounds the faults planted on one component, past any a
// family declares.
const MaxComponentFaults = 8

// maxFaultText bounds a fault's name and its input.
const maxFaultText = 64

// IsZero reports a healthy component: nothing on its link, nothing inside it.
func (i Impairment) IsZero() bool { return i.Link() == (Link{}) && len(i.Faults) == 0 }

// Link is the network's part of an impairment, comparable, which is all the
// network's plan reads.
type Link struct {
	Unplugged bool
	LatencyMs int
	JitterMs  int
	LossPct   float64
	RateKbit  int
}

// Link is the impairment's network part.
func (i Impairment) Link() Link {
	return Link{Unplugged: i.Unplugged, LatencyMs: i.LatencyMs, JitterMs: i.JitterMs, LossPct: i.LossPct, RateKbit: i.RateKbit}
}

// Equal reports whether two impairments are the same, faults in order.
func (i Impairment) Equal(o Impairment) bool {
	return i.Link() == o.Link() && slices.Equal(i.Faults, o.Faults)
}

// maxLatencyMs bounds a requested delay: ten seconds is already far past
// any collector's timeout.
const maxLatencyMs = 10_000

// maxRateKbit bounds a rate limit at 10 Gbit/s, past any link a simulated
// component stands for (and inside the column that stores it).
const maxRateKbit = 10_000_000

// Validate refuses an impairment the network cannot apply.
func (i Impairment) Validate() error {
	switch {
	case i.LatencyMs < 0 || i.LatencyMs > maxLatencyMs:
		return fmt.Errorf("latency_ms %d is outside 0 to %d", i.LatencyMs, maxLatencyMs)
	case i.JitterMs < 0 || i.JitterMs > i.LatencyMs:
		return fmt.Errorf("jitter_ms %d must be between 0 and the latency (%d)", i.JitterMs, i.LatencyMs)
	case i.LossPct < 0 || i.LossPct > 100:
		return fmt.Errorf("loss_pct %g is outside 0 to 100", i.LossPct)
	case i.RateKbit < 0 || i.RateKbit > maxRateKbit:
		return fmt.Errorf("rate_kbit %d is outside 0 to %d", i.RateKbit, maxRateKbit)
	case len(i.Faults) > MaxComponentFaults:
		return fmt.Errorf("%d faults is more than %d", len(i.Faults), MaxComponentFaults)
	}
	seen := map[string]bool{}
	for _, f := range i.Faults {
		switch {
		case f.Name == "" || len(f.Name) > maxFaultText:
			return fmt.Errorf("a fault's name must be 1 to %d characters", maxFaultText)
		case len(f.Input) > maxFaultText:
			return fmt.Errorf("fault %s: an input is at most %d characters", f.Name, maxFaultText)
		case seen[f.Name]:
			return fmt.Errorf("fault %s is planted twice", f.Name)
		}
		seen[f.Name] = true
	}
	return nil
}

// Normalized holds loss to hundredths of a percent, the precision it is
// stored at, so what is set is what reads back.
func (i Impairment) Normalized() Impairment {
	i.LossPct = math.Round(i.LossPct*100) / 100
	if len(i.Faults) == 0 {
		i.Faults = nil
	} else {
		i.Faults = slices.Clone(i.Faults)
		slices.SortFunc(i.Faults, func(a, b ComponentFault) int { return strings.Compare(a.Name, b.Name) })
	}
	return i
}

// Shaped reports whether the impairment degrades the link (delay, jitter,
// loss or a rate limit) rather than cutting it.
func (i Impairment) Shaped() bool {
	return i.LatencyMs > 0 || i.JitterMs > 0 || i.LossPct > 0 || i.RateKbit > 0
}

// Component is one served component and what is wrong with it.
type Component struct {
	Addr       netip.Addr
	Impairment Impairment
}

// Shape is one component whose link is degraded.
type Shape struct {
	Addr netip.Addr
	Link
}

// Plan is the network state that realizes a fleet's impairments: the
// components (so ping answers only for them), the unplugged ones (dark), and
// the shaped ones.
type Plan struct {
	Components []netip.Addr
	Unplugged  []netip.Addr
	Shaped     []Shape
}

// PlanFor turns the served components into a plan, sorted so equal fleets plan
// equally. An unplugged component is not shaped: it is dark either way.
func PlanFor(devs []Component) Plan {
	var p Plan
	for _, d := range devs {
		p.Components = append(p.Components, d.Addr)
		switch {
		case d.Impairment.Unplugged:
			p.Unplugged = append(p.Unplugged, d.Addr)
		case d.Impairment.Shaped():
			p.Shaped = append(p.Shaped, Shape{Addr: d.Addr, Link: d.Impairment.Link()})
		}
	}
	slices.SortFunc(p.Components, func(a, b netip.Addr) int { return a.Compare(b) })
	slices.SortFunc(p.Unplugged, func(a, b netip.Addr) int { return a.Compare(b) })
	slices.SortFunc(p.Shaped, func(a, b Shape) int { return a.Addr.Compare(b.Addr) })
	return p
}

// Equal reports whether two plans realize the same network state.
func (p Plan) Equal(q Plan) bool {
	return slices.Equal(p.Components, q.Components) && slices.Equal(p.Unplugged, q.Unplugged) && slices.Equal(p.Shaped, q.Shaped)
}
