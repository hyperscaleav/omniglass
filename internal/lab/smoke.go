package lab

import (
	"fmt"
	"slices"

	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
)

// SmokeGap is why the smoke rung is SmokeSystems (#1719), read from the
// shipped measuring manifest rather than written beside it (#2892): Drops are
// the sizes just under the smoke size that seed none of Products, the
// products the manifest's standards name, and SeedsFrom is the first size
// from which every size up to the smoke size seeds them all.
type SmokeGap struct {
	Smoke     int      `json:"smoke"`
	Drops     []int    `json:"drops"`
	SeedsFrom int      `json:"seeds_from"`
	Products  []string `json:"products"`
}

// SmokeGapFacts resolves the measuring scenario at each size below the smoke
// rung, newest first: the largest size that drops a product, and the run of
// sizes under it that drop the same set, are the gap the smoke size clears.
func SmokeGapFacts() (SmokeGap, error) {
	m, err := scenario.Shipped(MeasureScenario)
	if err != nil {
		return SmokeGap{}, err
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		return SmokeGap{}, err
	}
	g := SmokeGap{Smoke: SmokeSystems, Drops: []int{}, Products: []string{}}
	for n := SmokeSystems - 1; n > 0; n-- {
		p, err := scenario.Resolve(m, cat, n)
		if err != nil {
			return SmokeGap{}, fmt.Errorf("resolve %s at %d: %w", MeasureScenario, n, err)
		}
		missing := missingProducts(m, p)
		switch {
		case len(missing) == 0 && len(g.Drops) == 0:
			continue
		case len(g.Drops) == 0:
			g.Products, g.SeedsFrom = missing, n+1
		case !slices.Equal(missing, g.Products):
			slices.Reverse(g.Drops)
			return g, nil
		}
		g.Drops = append(g.Drops, n)
	}
	slices.Reverse(g.Drops)
	return g, nil
}

// missingProducts is every product m's standards name that p seeds none of,
// in name order.
func missingProducts(m *scenario.Manifest, p *scenario.Plan) []string {
	seeded := map[string]bool{}
	for _, c := range p.Totals.Products {
		if c.Count > 0 {
			seeded[c.Name] = true
		}
	}
	var missing []string
	for _, st := range m.Standards {
		for _, ref := range st.Products {
			if !seeded[ref.Name] && !slices.Contains(missing, ref.Name) {
				missing = append(missing, ref.Name)
			}
		}
	}
	slices.Sort(missing)
	return missing
}
