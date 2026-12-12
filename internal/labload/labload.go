// Package labload estimates the load of the lab's standards (#3391): for a
// standard of the university scenario, what one of its systems reports and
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
	"github.com/hyperscaleav/omniglass/sim/component"
)

// Scenario is the scenario whose standards the lab's load is read from: the
// university, whose standards the reference set is drawn from (#3391).
const Scenario = "university"

// References are the lab standards that span the typical system sizes, the
// ones the bench runs a fleet of, smallest first: the digital sign (a panel
// and a player), the classroom in its three sizes (small, medium and large,
// variants of one standard that differ in their numbers), the
// active-learning room and the lecture hall. They are the university
// scenario's own standards, so every one is already seeded, simulated and
// placed by the lab. A reference names a standard as the variant it is
// (scenario.VariantRef).
var References = []string{"digital-sign/ds55", "classroom/small", "classroom/medium", "classroom/large", "training-room", "auditorium/lecture-hall"}

// Shapes are the shapes of every standard of the university scenario, in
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

// Variants names each standard of the scenario as the variant it is
// (scenario.VariantRef): small-classroom is classroom/small, a standard of
// no parent its own name.
func Variants() (map[string]string, error) {
	m, cat, err := shipped()
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, st := range m.Standards {
		out[st.Name.Name] = scenario.VariantRef(cat, st.Name.Name)
	}
	return out, nil
}

// PollLoads are the polls one system of each standard of the scenario runs,
// by standard name (capacity.PollLoadsOf), from the same facts Shape reads.
func PollLoads() (map[string][]capacity.PollLoad, error) {
	m, err := scenario.Shipped(Scenario)
	if err != nil {
		return nil, err
	}
	out := map[string][]capacity.PollLoad{}
	for _, st := range m.Standards {
		f, err := Facts(st.Name.Name)
		if err != nil {
			return nil, err
		}
		out[st.Name.Name] = capacity.PollLoadsOf(f)
	}
	return out, nil
}

// Shape is the shape of the standard ref names (a standard of the scenario,
// or parent/variant): its facts read from the lab catalog, shaped by
// capacity.ShapeOf as the server shapes a standard in its database. Its name
// is the standard's own.
func Shape(ref string) (capacity.StandardShape, error) {
	f, err := Facts(ref)
	if err != nil {
		return capacity.StandardShape{}, err
	}
	return capacity.ShapeOf(f), nil
}

// shipped is the scenario's manifest and the catalog it resolves against.
func shipped() (*scenario.Manifest, scenario.Catalog, error) {
	m, err := scenario.Shipped(Scenario)
	if err != nil {
		return nil, scenario.Catalog{}, err
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		return nil, scenario.Catalog{}, err
	}
	return m, cat, nil
}

// Facts are the facts of the standard ref names: each slot's product (its
// driver's polls, its simulator's changes and event lines), filled as many
// times as the standard's slot takes (its quorum), and the official rules on
// the keys it reports, the standard template's system event rules and the
// plan's calc rules.
func Facts(ref string) (capacity.StandardFacts, error) {
	m, cat, err := shipped()
	if err != nil {
		return capacity.StandardFacts{}, err
	}
	name, err := m.StandardRef(cat, ref)
	if err != nil {
		return capacity.StandardFacts{}, fmt.Errorf("labload: %w", err)
	}
	var std *scenario.Standard
	for i := range m.Standards {
		if m.Standards[i].Name.Name == name {
			std = &m.Standards[i]
		}
	}
	tmpl, _ := cat.Standard(name)
	quorum := map[string]int{}
	if tmpl != nil {
		for _, r := range tmpl.Slots {
			quorum[r.Name] = r.Quorate()
		}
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
		fill := capacity.SlotFacts{Slot: slot, Product: p, Count: max(quorum[slot], 1)}
		// An official rule is bound to every product that reports its key.
		for _, k := range capacity.KeysFromPolls(p.Polls) {
			fill.Rules = append(fill.Rules, rulesByKey[k.Key]...)
		}
		out.Slots = append(out.Slots, fill)
	}
	if tmpl != nil {
		for _, r := range tmpl.Rules {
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

// ProductLoads are what each lab product reports, by its name: each key's
// samples and changes a second and its event lines (capacity.ProductLoadOf),
// the rates a standard's estimate is read from. The bench drives each
// component of a standard run at its product's (#3454).
func ProductLoads() (map[string]capacity.ProductLoad, error) {
	facts, err := productFacts()
	if err != nil {
		return nil, err
	}
	out := make(map[string]capacity.ProductLoad, len(facts))
	for name, pf := range facts {
		pf.Product = name
		out[name], _ = capacity.ProductLoadOf(pf)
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
