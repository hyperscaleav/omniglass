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
	"sort"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/devseed"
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

// Shape is the corporate standard name's shape: its facts read from the
// lab catalog, shaped by capacity.ShapeOf as the server shapes a standard in
// its database.
func Shape(name string) (capacity.StandardShape, error) {
	f, err := Facts(name)
	if err != nil {
		return capacity.StandardShape{}, err
	}
	return capacity.ShapeOf(f), nil
}

// Facts are the corporate standard name's facts: each slot's product (its
// driver's polls, its simulator's changes and event lines) and the official
// rules on the keys it reports, the standard template's system event rules
// and the plan's calc rules.
func Facts(name string) (capacity.StandardFacts, error) {
	m, err := scenario.Shipped(Scenario)
	if err != nil {
		return capacity.StandardFacts{}, err
	}
	var std *scenario.Standard
	for i := range m.Standards {
		if m.Standards[i].Name.Name == name {
			std = &m.Standards[i]
		}
	}
	if std == nil {
		return capacity.StandardFacts{}, fmt.Errorf("labload: the %s scenario has no standard %q", Scenario, name)
	}
	products, err := productFacts()
	if err != nil {
		return capacity.StandardFacts{}, err
	}
	rulesByKey := map[string][]capacity.KeyRule{}
	for _, r := range seed.OfficialEventRuleKeys() {
		rulesByKey[r.Key] = append(rulesByKey[r.Key], capacity.KeyRule{Key: r.Key, Window: r.Window})
	}
	out := capacity.StandardFacts{Name: name}
	slots := make([]string, 0, len(std.Products))
	for s := range std.Products {
		slots = append(slots, s)
	}
	sort.Strings(slots)
	for _, slot := range slots {
		p := products[std.Products[slot].Name]
		p.Product = std.Products[slot].Name
		fill := capacity.SlotFacts{Slot: slot, Product: p, Count: 1}
		// An official rule is bound to every product that reports its key.
		for _, k := range capacity.KeysFromPolls(p.Polls) {
			fill.Rules = append(fill.Rules, rulesByKey[k.Key]...)
		}
		out.Slots = append(out.Slots, fill)
	}
	if t, err := labcatalog.Templates().GetKind(name, template.KindStandard); err == nil && t.Standard != nil {
		for _, r := range t.Standard.Rules {
			exprs := []string{r.FireCriteria.Expr}
			if r.ClearCriteria != nil {
				exprs = append(exprs, r.ClearCriteria.Expr)
			}
			out.SystemRules = append(out.SystemRules, capacity.SystemRule{Name: r.Name, Window: capacity.ReadsWindowOrAge(exprs...), Reads: capacity.SlotReadsOf(exprs...)})
		}
	}
	for _, r := range devseed.RoomRules() {
		cr := capacity.KeyCalcRule{Name: r.Name}
		for _, in := range r.Inputs {
			cr.Keys = append(cr.Keys, in.Key)
			cr.Window = cr.Window || in.Window > 0
		}
		out.CalcRules = append(out.CalcRules, cr)
	}
	return out, nil
}

// productFacts is what each lab product reports: its driver's polls, and
// the changes and event lines its simulator makes.
func productFacts() (map[string]capacity.ProductFacts, error) {
	changes, lines := simRates()
	out := map[string]capacity.ProductFacts{}
	for _, p := range labcatalog.Products() {
		pf := capacity.ProductFacts{Product: p.Name, ChangesPerS: changes[p.Name], ChangesKnown: true, EventLinesPerS: lines[p.Name]}
		if p.Driver != "" {
			sp, err := labcatalog.DriverSpec(p.Driver)
			if err != nil {
				return nil, err
			}
			pf.Polls = capacity.PollsOfDriver(sp)
		}
		out[p.Name] = pf
	}
	return out, nil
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
