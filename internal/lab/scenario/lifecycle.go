package scenario

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Lifecycle is a scenario's refresh wave (#3052, ADR-3052): where every room
// of the fleet sits in its equipment's life, so a fleet-wide refresh view has
// data. Each room takes a band by a seeded draw over the Wave's shares and an
// age inside the band: new (installed within the last year), mid-life (from a
// year old to its standard's refresh cycle) or past its refresh (up to two
// years beyond it). A room's components were installed together, so they share
// its install date. The rest belongs to the product, not the room (the
// architect's ruling: a university integrates its own rooms, so no room or
// integrator warranty exists): each product's manufacturer warranty term,
// counted from a component's install, and the end of support and end of life
// its manufacturer announced, fixed dates every unit of it shares. Pinned names
// a room the scenario places in a band on purpose (a scene's showcase). Nil
// when the scenario declares none, and a plan of such a scenario carries no
// lifecycle.
type Lifecycle struct {
	Wave      Wave           `yaml:"wave"`
	Standards StandardLives  `yaml:"standards"`
	Products  ProductLives   `yaml:"products"`
	Pinned    []LifecyclePin `yaml:"pinned"`
	Line      int            `yaml:"-"`
}

// Wave is the share of rooms in each band, in percent, adding to 100.
type Wave struct {
	New  int `yaml:"new"`
	Mid  int `yaml:"mid"`
	Past int `yaml:"past"`
	Line int `yaml:"-"`
}

// StandardLives are each standard's refresh cycle, in the order written.
type StandardLives []StandardLife

// StandardLife is one standard's refresh cycle: how many years a room of it
// runs before it is due a refresh, what places a room in the wave.
type StandardLife struct {
	Standard     Ref
	RefreshYears int `yaml:"refresh_years"`
	Line         int `yaml:"-"`
}

// ProductLives are each product's manufacturer lifecycle, in the order
// written.
type ProductLives []ProductLife

// ProductLife is one product's manufacturer lifecycle: its warranty term in
// whole years, counted from a unit's install, and the end of support and end
// of life its manufacturer announced, ISO-8601 dates ("" for none announced)
// that every unit shares.
type ProductLife struct {
	Product       Ref
	WarrantyYears int    `yaml:"warranty_years"`
	EndOfSupport  string `yaml:"end_of_support"`
	EndOfLife     string `yaml:"end_of_life"`
	Line          int    `yaml:"-"`
}

// WarrantyEnd is the date a unit installed on installed leaves the product's
// warranty. Pure.
func (p ProductLife) WarrantyEnd(installed time.Time) string {
	return LifecycleDate(installed.AddDate(p.WarrantyYears, 0, 0))
}

// LifecycleDate is a day as the lifecycle properties take it, YYYY-MM-DD.
func LifecycleDate(t time.Time) string { return t.UTC().Format(isoDay) }

const isoDay = "2006-01-02"

// LifecyclePin places a named room in a band.
type LifecyclePin struct {
	System Ref    `yaml:"system"`
	Band   string `yaml:"band"`
	Line   int    `yaml:"-"`
}

// The bands of the refresh wave.
const (
	BandNew  = "new"
	BandMid  = "mid"
	BandPast = "past"
)

// pastSpan is how far past its refresh the oldest room of the past band runs.
const pastSpan = 2 * 365

// UnmarshalYAML decodes a lifecycle block and keeps its line.
func (l *Lifecycle) UnmarshalYAML(n *yaml.Node) error {
	type plain Lifecycle
	if err := decodeKnown(n, (*plain)(l), "wave", "standards", "products", "pinned"); err != nil {
		return fmt.Errorf("lifecycle: %w", err)
	}
	l.Line = n.Line
	return nil
}

// UnmarshalYAML decodes the wave and keeps its line.
func (w *Wave) UnmarshalYAML(n *yaml.Node) error {
	type plain Wave
	if err := decodeKnown(n, (*plain)(w), "new", "mid", "past"); err != nil {
		return fmt.Errorf("wave: %w", err)
	}
	w.Line = n.Line
	return nil
}

// UnmarshalYAML decodes a pin and keeps its line.
func (p *LifecyclePin) UnmarshalYAML(n *yaml.Node) error {
	type plain LifecyclePin
	if err := decodeKnown(n, (*plain)(p), "system", "band"); err != nil {
		return fmt.Errorf("pinned: %w", err)
	}
	p.Line = n.Line
	return nil
}

// UnmarshalYAML reads a mapping of standard name to its warranty and life, in
// order.
func (ls *StandardLives) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: lifecycle.standards wants a mapping of standard to its warranty and life, got a %s", n.Line, nodeKind(n))
	}
	out := make(StandardLives, 0, len(n.Content)/2)
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		sl := StandardLife{Standard: Ref{Name: k.Value, Line: k.Line}, Line: k.Line}
		type plain StandardLife
		if err := decodeKnown(v, (*plain)(&sl), "refresh_years"); err != nil {
			return fmt.Errorf("lifecycle.standards.%s: %w", k.Value, err)
		}
		sl.Standard, sl.Line = Ref{Name: k.Value, Line: k.Line}, k.Line
		out = append(out, sl)
	}
	*ls = out
	return nil
}

// UnmarshalYAML reads a mapping of product name to its manufacturer
// lifecycle, in order.
func (ps *ProductLives) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: lifecycle.products wants a mapping of product to its warranty and dates, got a %s", n.Line, nodeKind(n))
	}
	out := make(ProductLives, 0, len(n.Content)/2)
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		var pl ProductLife
		type plain ProductLife
		if err := decodeKnown(v, (*plain)(&pl), "warranty_years", "end_of_support", "end_of_life"); err != nil {
			return fmt.Errorf("lifecycle.products.%s: %w", k.Value, err)
		}
		pl.Product, pl.Line = Ref{Name: k.Value, Line: k.Line}, k.Line
		out = append(out, pl)
	}
	*ps = out
	return nil
}

// SystemLifecycle is where one planned room sits in the refresh wave: its
// band, how many days before the seed its components were installed, and its
// standard's refresh cycle.
type SystemLifecycle struct {
	Band         string
	AgeDays      int
	RefreshYears int
}

// Installed is the day the room's components went in: AgeDays before asOf.
// Pure.
func (l SystemLifecycle) Installed(asOf time.Time) time.Time {
	return asOf.UTC().Truncate(24*time.Hour).AddDate(0, 0, -l.AgeDays)
}

// lifecycleDraw is two draws in [0, 1) for a room, a hash of the scenario and
// the system's name, so a room keeps its place in the wave whatever the size
// and whatever else the plan holds.
func lifecycleDraw(scenario, system string) (float64, float64) {
	sum := sha256.Sum256([]byte("omniglass-lab-lifecycle:" + scenario + ":" + system))
	u := func(b []byte) float64 { return float64(binary.BigEndian.Uint64(b)>>11) / (1 << 53) }
	return u(sum[:8]), u(sum[8:16])
}

// systemLifecycle places a system in the wave: its pinned band, else the band
// the first draw falls in by the wave's shares, and an age inside the band by
// the second. The lifecycle is valid and names the standard.
func (l *Lifecycle) systemLifecycle(scenario, system, standard string) *SystemLifecycle {
	if l == nil {
		return nil
	}
	var life StandardLife
	for _, sl := range l.Standards {
		if sl.Standard.Name == standard {
			life = sl
		}
	}
	u, v := lifecycleDraw(scenario, system)
	band := BandPast
	switch {
	case u*100 < float64(l.Wave.New):
		band = BandNew
	case u*100 < float64(l.Wave.New+l.Wave.Mid):
		band = BandMid
	}
	for _, p := range l.Pinned {
		if p.System.Name == system {
			band = p.Band
		}
	}
	lo, hi := bandAges(band, life.RefreshYears)
	return &SystemLifecycle{Band: band, AgeDays: lo + int(v*float64(hi-lo)), RefreshYears: life.RefreshYears}
}

// bandAges is a band's ages in days, [lo, hi), for a refresh cycle of years.
func bandAges(band string, refreshYears int) (int, int) {
	life := refreshYears * 365
	switch band {
	case BandNew:
		return 0, 365
	case BandMid:
		return 365, life
	}
	return life, life + pastSpan
}

// checkLifecycle holds the lifecycle block to the scenario: shares that add to
// 100; every standard given a refresh cycle of at least two years (so mid-life
// is a span) and none it does not declare; every product its standards place
// given a warranty term of a year or more, and none it places not, each date
// a calendar date and an end of support no later than the end of life; and
// each pin a known band on a system named as the plan names one.
func checkLifecycle(m *Manifest) []Problem {
	l := m.Lifecycle
	if l == nil {
		return nil
	}
	var probs []Problem
	add := func(line int, format string, args ...any) {
		probs = append(probs, Problem{Line: lineOr(line, l.Line), Message: "lifecycle: " + fmt.Sprintf(format, args...)})
	}
	w := l.Wave
	if w.New < 0 || w.Mid < 0 || w.Past < 0 || w.New+w.Mid+w.Past != 100 {
		add(w.Line, "the wave's shares (new %d, mid %d, past %d) must each be 0 or more and add to 100", w.New, w.Mid, w.Past)
	}
	declared := map[string]bool{}
	for _, s := range m.Standards {
		declared[s.Name.Name] = true
	}
	given := map[string]int{}
	for _, sl := range l.Standards {
		name := sl.Standard.Name
		switch {
		case !declared[name]:
			add(sl.Line, "standards.%s: there is no standard %q in this scenario", name, name)
			continue
		case given[name] != 0:
			add(sl.Line, "standards.%s: the standard is given twice (first on line %d)", name, given[name])
			continue
		}
		given[name] = sl.Line
		if sl.RefreshYears < 2 {
			add(sl.Line, "standards.%s.refresh_years is %d; a refresh cycle is two years or more, so mid-life is a span", name, sl.RefreshYears)
		}
	}
	for _, s := range m.Standards {
		if given[s.Name.Name] == 0 {
			add(l.Line, "standards: there is no lifecycle for standard %q; every standard's rooms take one", s.Name.Name)
		}
	}
	placed := map[string]bool{}
	var order []string
	for _, s := range m.Standards {
		for _, slot := range sortedSlots(s.Products) {
			if p := s.Products[slot].Name; !placed[p] {
				placed[p] = true
				order = append(order, p)
			}
		}
		for _, member := range sortedSlots(s.Members) {
			if p := s.Members[member].Name; !placed[p] {
				placed[p] = true
				order = append(order, p)
			}
		}
	}
	termed := map[string]int{}
	for _, pl := range l.Products {
		name := pl.Product.Name
		field := "products." + name
		switch {
		case !placed[name]:
			add(pl.Line, "%s: this scenario places no product %q", field, name)
			continue
		case termed[name] != 0:
			add(pl.Line, "%s: the product is given twice (first on line %d)", field, termed[name])
			continue
		}
		termed[name] = pl.Line
		if pl.WarrantyYears < 1 {
			add(pl.Line, "%s.warranty_years is %d; a manufacturer's warranty runs a year or more", field, pl.WarrantyYears)
		}
		var eos, eol time.Time
		for _, d := range []struct {
			key, value string
			at         *time.Time
		}{{"end_of_support", pl.EndOfSupport, &eos}, {"end_of_life", pl.EndOfLife, &eol}} {
			if d.value == "" {
				continue
			}
			t, err := time.Parse(isoDay, d.value)
			if err != nil {
				add(pl.Line, "%s.%s %q is not a calendar date, YYYY-MM-DD", field, d.key, d.value)
				continue
			}
			*d.at = t
		}
		if !eos.IsZero() && !eol.IsZero() && eos.After(eol) {
			add(pl.Line, "%s: its end of support (%s) falls after its end of life (%s)", field, pl.EndOfSupport, pl.EndOfLife)
		}
	}
	for _, p := range order {
		if termed[p] == 0 {
			add(l.Line, "products: there is no warranty term for product %q; every product the scenario places takes one", p)
		}
	}
	for _, p := range l.Pinned {
		if p.Band != BandNew && p.Band != BandMid && p.Band != BandPast {
			add(p.Line, "pinned %s: band %q is not %s, %s or %s", p.System.Name, p.Band, BandNew, BandMid, BandPast)
		}
		if !systemNamePattern(m).MatchString(p.System.Name) {
			add(p.Line, "pinned %s: names no system of the plan (<site>-<standard>-<n>)", p.System.Name)
		}
	}
	return probs
}

// systemNamePattern matches the names a plan of the manifest can give a
// system: the headquarters' name or a repeated archetype's site name, a
// declared standard and a count from 1.
func systemNamePattern(m *Manifest) *regexp.Regexp {
	var sites, standards []string
	for _, a := range m.Archetypes {
		if a.Headquarters {
			sites = append(sites, regexp.QuoteMeta(a.Name.Name))
		} else {
			sites = append(sites, regexp.QuoteMeta(a.Name.Name)+"-[0-9]{2,}")
		}
	}
	for _, s := range m.Standards {
		standards = append(standards, regexp.QuoteMeta(s.Name.Name))
	}
	return regexp.MustCompile("^(" + strings.Join(sites, "|") + ")-(" + strings.Join(standards, "|") + ")-[1-9][0-9]*$")
}
