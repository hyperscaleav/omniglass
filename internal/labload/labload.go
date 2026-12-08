// Package labload estimates the load of the lab's standards (#3391): for a
// standard of the corporate scenario, what one of its systems reports and
// evaluates each second, read from the lab's own catalog (the products in its
// slots, their drivers' polls and the simulators' behaviors) and the rules it
// binds (the official component event rules on the keys its products report,
// the standard template's system event rules, the plan's calc rules). The
// result is a capacity.StandardShape, which capacity.EstimateStandard prices
// as it prices any standard an operator writes. Nothing here is hand-written
// per standard; References only names which lab standards span the sizes.
package labload

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/template"
	"github.com/hyperscaleav/omniglass/sim/component"
)

// Scenario is the scenario whose standards the lab's load is read from.
const Scenario = "corporate"

// References are the lab standards that span the typical system sizes, the
// ones the bench runs a fleet of: from a single display and a bar, through a
// four-device system with control and scheduling, to a fourteen-device
// system and a seventeen-device divisible one with its own audio, video
// switching and power. They are the corporate scenario's own standards, so
// every one is already seeded, simulated and placed by the lab.
var References = []string{"huddle-room", "mr65", "training-room", "divisible-conference"}

// slotKey reads a system rule's slot reads: slot["name"]["key"].
var slotKey = regexp.MustCompile(`slot\["([^"]+)"\]\["([^"]+)"\]`)

// Shapes are the shapes of every standard of the corporate scenario, in
// manifest order.
func Shapes() ([]capacity.StandardShape, error) {
	m, err := scenario.Shipped(Scenario)
	if err != nil {
		return nil, err
	}
	var out []capacity.StandardShape
	for _, st := range m.Standards {
		s, err := Shape(st.Name.Name)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

// Shape is the corporate standard name's shape.
func Shape(name string) (capacity.StandardShape, error) {
	m, err := scenario.Shipped(Scenario)
	if err != nil {
		return capacity.StandardShape{}, err
	}
	var std *scenario.Standard
	for i := range m.Standards {
		if m.Standards[i].Name.Name == name {
			std = &m.Standards[i]
		}
	}
	if std == nil {
		return capacity.StandardShape{}, fmt.Errorf("labload: the %s scenario has no standard %q", Scenario, name)
	}
	products, err := productLoads()
	if err != nil {
		return capacity.StandardShape{}, err
	}
	rulesByKey := map[string][]capacity.KeyRule{}
	for _, r := range seed.OfficialEventRuleKeys() {
		rulesByKey[r.Key] = append(rulesByKey[r.Key], capacity.KeyRule{Key: r.Key, Window: r.Window})
	}
	out := capacity.StandardShape{Name: name}
	slots := make([]string, 0, len(std.Products))
	for s := range std.Products {
		slots = append(slots, s)
	}
	sort.Strings(slots)
	for _, slot := range slots {
		p := products[std.Products[slot].Name]
		p.Product = std.Products[slot].Name
		fill := capacity.SlotFill{Slot: slot, Product: p}
		// An official rule is bound to every product that reports its key.
		for _, k := range p.Keys {
			fill.Rules = append(fill.Rules, rulesByKey[k.Key]...)
		}
		out.Slots = append(out.Slots, fill)
	}
	// The standard template's system event rules, each read on the slots it
	// names.
	if t, err := labcatalog.Templates().GetKind(name, template.KindStandard); err == nil && t.Standard != nil {
		for _, r := range t.Standard.Rules {
			sr := capacity.SystemRule{Name: r.Name}
			exprs := r.FireCriteria.Expr
			if r.ClearCriteria != nil {
				exprs += " " + r.ClearCriteria.Expr
			}
			seen := map[capacity.SlotRead]bool{}
			for _, m := range slotKey.FindAllStringSubmatch(exprs, -1) {
				rd := capacity.SlotRead{Slot: m[1], Key: m[2]}
				if !seen[rd] {
					seen[rd] = true
					sr.Reads = append(sr.Reads, rd)
				}
			}
			out.Rules = append(out.Rules, sr)
		}
	}
	// The plan's calc rules, bound to every standard: each reads its key on
	// every slot whose product reports it.
	for _, r := range devseed.RoomRules() {
		sr := capacity.SystemRule{Name: r.Name, Calc: true}
		for _, in := range r.Inputs {
			for _, f := range out.Slots {
				if slices.ContainsFunc(f.Product.Keys, func(k capacity.KeyRate) bool { return k.Key == in.Key }) {
					sr.Reads = append(sr.Reads, capacity.SlotRead{Slot: f.Slot, Key: in.Key})
				}
				if in.Window > 0 {
					sr.Window = true
				}
			}
		}
		out.Rules = append(out.Rules, sr)
	}
	return out, nil
}

// productLoads is what each lab product reports: its driver's polled keys,
// each a sample per poll, and the share of them that change, from its
// simulator's behaviors.
func productLoads() (map[string]capacity.ProductLoad, error) {
	changes, lines := simRates()
	out := map[string]capacity.ProductLoad{}
	for _, p := range labcatalog.Products() {
		pl := capacity.ProductLoad{Product: p.Name, EventLinesPerS: lines[p.Name]}
		if p.Driver != "" {
			sp, err := labcatalog.DriverSpec(p.Driver)
			if err != nil {
				return nil, err
			}
			pl.Keys = PolledKeys(sp)
		}
		pl.Keys = SpreadChanges(pl.Keys, changes[p.Name])
		out[p.Name] = pl
	}
	return out, nil
}

// PolledKeys are the keys a driver's polls report, each at one sample per
// poll (a table poll counted as one row): a datapoint emit, not an event or a
// log line. A key two polls report sums.
func PolledKeys(sp *driver.Spec) []capacity.KeyRate {
	by := map[string]float64{}
	var order []string
	for _, p := range sp.Polls {
		every := p.Schedule.Interval().Seconds()
		if every <= 0 {
			continue
		}
		for _, e := range p.Emits {
			if e.Name == "" || e.Log != nil || e.Message != nil {
				continue
			}
			k, _, _ := strings.Cut(e.Name, "[")
			if _, ok := by[k]; !ok {
				order = append(order, k)
			}
			by[k] += 1 / every
		}
	}
	out := make([]capacity.KeyRate, 0, len(order))
	for _, k := range order {
		out = append(out, capacity.KeyRate{Key: k, DatapointsPerS: by[k]})
	}
	return out
}

// SpreadChanges spreads a product's changes a second over its keys by their
// share of its samples, no key changing more often than it is sampled.
func SpreadChanges(keys []capacity.KeyRate, changesPerS float64) []capacity.KeyRate {
	var total float64
	for _, k := range keys {
		total += k.DatapointsPerS
	}
	if total <= 0 {
		return keys
	}
	out := slices.Clone(keys)
	for i := range out {
		out[i].ChangesPerS = min(out[i].DatapointsPerS, changesPerS*out[i].DatapointsPerS/total)
	}
	return out
}

// simRates are each simulated product's value changes a second (every
// state path its behaviors write, once an interval) and event lines a second
// (every behavior that emits, once an interval).
func simRates() (changes, lines map[string]float64) {
	changes, lines = map[string]float64{}, map[string]float64{}
	for _, f := range component.Families() {
		var ch, ln float64
		for _, t := range f.Ticks {
			s := t.Interval.Seconds()
			if s <= 0 {
				continue
			}
			ch += float64(len(t.Writes)) / s
			if t.Emit != nil {
				ln += 1 / s
			}
		}
		for _, m := range f.Models {
			changes[m.Product] += ch
			lines[m.Product] += ln
		}
	}
	return changes, lines
}
