// Package template is the template catalog (ADR-0071, ADR-0827): example
// configurations an operator clones, shipped in the binary as kind-tagged
// YAML and embedded exactly like the seed files. The difference is the
// loader. A seed inserts rows unasked; this package inserts nothing and never
// touches the database. It parses, validates and serves a read-only catalog,
// and the create-from-template primitives read a template from it and write
// ordinary rows the operator owns outright, with nothing pointing back.
//
// The catalog holds four kinds: a standard_template (a standard's attributes, slots,
// choices and contract lines), a component_template (a product, its driver's
// attach preset and declared values), a system_template (a standard and a
// component per slot) and a location_template (a subtree of locations and the
// systems that land in them). Every template is validated at load against
// the shape below; a template naming a catalog row a release withdrew is
// caught by the dry-run test against the seeded catalogs, not here, since
// this package knows no database.
//
// The shipped catalog names no vendor's product: every install offers it. A
// lab offers its own templates beside it (ShippedWith, internal/labcatalog,
// ADR-3250), the ones that name its fictional products.
package template

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"sort"
	"sync"

	"gopkg.in/yaml.v3"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Kind is a template's kind, the tag every catalog entry carries.
type Kind string

// The four kinds the catalog holds.
const (
	KindStandard  Kind = "standard_template"
	KindComponent Kind = "component_template"
	KindSystem    Kind = "system_template"
	KindLocation  Kind = "location_template"
)

// Kinds is every kind, in the order the catalog lists them.
var Kinds = []Kind{KindStandard, KindSystem, KindLocation, KindComponent}

// Valid reports whether k is one of the four kinds.
func (k Kind) Valid() bool {
	for _, known := range Kinds {
		if k == known {
			return true
		}
	}
	return false
}

// AddressInput is the driver input a component template never presets: the
// address of one install (the attach builds its target from it), supplied by
// the caller per component.
const AddressInput = "host"

// Template is one catalog entry. Exactly one of the kind bodies is set, the
// one Kind names.
type Template struct {
	Kind        Kind   `yaml:"kind" json:"kind"`
	Name        string `yaml:"name" json:"name"`
	Label       string `yaml:"label" json:"label"`
	Description string `yaml:"description" json:"description,omitempty"`

	Standard  *Standard  `yaml:"standard,omitempty" json:"standard,omitempty"`
	Component *Component `yaml:"component,omitempty" json:"component,omitempty"`
	System    *System    `yaml:"system,omitempty" json:"system,omitempty"`
	Location  *Location  `yaml:"location,omitempty" json:"location,omitempty"`
}

// Standard is a standard_template's body: what creating a standard from it writes.
type Standard struct {
	// Parent names the standard template a variant hangs off. A variant
	// is created from only once the operator holds a standard of that name.
	Parent  string         `yaml:"parent,omitempty" json:"parent,omitempty"`
	Choices []Choice       `yaml:"choices,omitempty" json:"choices,omitempty"`
	Slots   []Slot         `yaml:"slots" json:"slots"`
	Props   []ContractLine `yaml:"properties,omitempty" json:"properties,omitempty"`
	Metrics []ContractLine `yaml:"metrics,omitempty" json:"metrics,omitempty"`
	// Map is the layout a conforming system's Map tab draws (ADR-0128), the
	// same {aspect, positions} value a standard's map column holds.
	Map *Map `yaml:"map,omitempty" json:"map,omitempty"`
	// Rules are the standard rules the standard is created with (#3210),
	// evaluations over its slots together that raise on the system.
	Rules []Rule `yaml:"rules,omitempty" json:"rules,omitempty"`
}

// Rule is one standard rule a template ships (#3210): the operator's own row
// once the standard is created.
type Rule struct {
	Name        string   `yaml:"name" json:"name"`
	Label       string   `yaml:"label" json:"label"`
	Description string   `yaml:"description,omitempty" json:"description,omitempty"`
	Fire        string   `yaml:"fire" json:"fire"`
	Clear       string   `yaml:"clear,omitempty" json:"clear,omitempty"`
	FireSustain int      `yaml:"fire_sustain_seconds,omitempty" json:"fire_sustain_seconds,omitempty"`
	Severity    string   `yaml:"severity" json:"severity"`
	Explains    []string `yaml:"explains,omitempty" json:"explains,omitempty"`
}

// Choice is an exclusive-or group of slots (#626): a conforming system
// answers it through exactly one of its alternates.
type Choice struct {
	Name       string      `yaml:"name" json:"name"`
	Label      string      `yaml:"label" json:"label"`
	Alternates []Alternate `yaml:"alternates" json:"alternates"`
}

// Alternate is one way to answer a choice. The first is the template's
// default, the one a system template staffs.
type Alternate struct {
	Name  string `yaml:"name" json:"name"`
	Label string `yaml:"label" json:"label"`
}

// Slot is one slot a conforming system needs filled.
type Slot struct {
	Name           string   `yaml:"name" json:"name"`
	Label          string   `yaml:"label" json:"label"`
	Quorum         int      `yaml:"quorum,omitempty" json:"quorum,omitempty"`
	Capacity       *int     `yaml:"capacity,omitempty" json:"capacity,omitempty"`
	Impact         string   `yaml:"impact,omitempty" json:"impact,omitempty"`
	AcceptedTypes  []string `yaml:"accepted_types,omitempty" json:"accepted_types,omitempty"`
	PinnedProducts []string `yaml:"pinned_products,omitempty" json:"pinned_products,omitempty"`
	Choice         string   `yaml:"choice,omitempty" json:"choice,omitempty"`
	Alternate      string   `yaml:"alternate,omitempty" json:"alternate,omitempty"`
	// ExpectedInput is the input a display or projector slot is expected
	// to show (#3206), which the shipped rules read.
	ExpectedInput string `yaml:"expected_input,omitempty" json:"expected_input,omitempty"`
}

// Quorate is the slot's quorum with the storage floor applied: a slot no
// component need fill is not a slot, so zero reads as one.
func (r Slot) Quorate() int { return max(r.Quorum, 1) }

// ContractLine is one property or metric a standard declares, optionally
// with a default (a JSON value) and optionally required.
type ContractLine struct {
	Name     string          `yaml:"name" json:"name"`
	Default  json.RawMessage `yaml:"-" json:"default,omitempty"`
	Required bool            `yaml:"required,omitempty" json:"required,omitempty"`
}

// UnmarshalYAML reads a contract line, holding its default (any YAML value)
// as the JSON value storage writes.
func (c *ContractLine) UnmarshalYAML(n *yaml.Node) error {
	var raw struct {
		Name     string `yaml:"name"`
		Default  any    `yaml:"default"`
		Required bool   `yaml:"required"`
	}
	if err := decodeStrict(n, &raw); err != nil {
		return err
	}
	c.Name, c.Required = raw.Name, raw.Required
	if raw.Default != nil {
		b, err := json.Marshal(raw.Default)
		if err != nil {
			return fmt.Errorf("default of %s: %w", raw.Name, err)
		}
		c.Default = b
	}
	return nil
}

// Map is a standard's layout declaration.
type Map struct {
	Aspect    float64       `yaml:"aspect" json:"aspect"`
	Positions []MapPosition `yaml:"positions" json:"positions"`
}

// MapPosition places one slot's nth position on the layout, in unit
// coordinates.
type MapPosition struct {
	Slot     string  `yaml:"slot" json:"slot"`
	Position int     `yaml:"position" json:"position"`
	X        float64 `yaml:"x" json:"x"`
	Y        float64 `yaml:"y" json:"y"`
}

// Component is a component_template's body.
type Component struct {
	Product string `yaml:"product" json:"product"`
	Attach  Attach `yaml:"attach,omitempty" json:"attach"`
	// Properties are declared values, by property name, each a JSON value.
	Properties Values `yaml:"properties,omitempty" json:"properties,omitempty"`
}

// Attach is the driver attach preset: every input except the address. The
// driver is the product's unless named.
type Attach struct {
	Driver string            `yaml:"driver,omitempty" json:"driver,omitempty"`
	Inputs map[string]string `yaml:"inputs,omitempty" json:"inputs,omitempty"`
}

// System is a system_template's body.
type System struct {
	// Standard names the standard the system conforms to: a standard
	// template's name, which is also the name a standard created from it takes by default.
	Standard   string `yaml:"standard" json:"standard"`
	SystemType string `yaml:"system_type,omitempty" json:"system_type,omitempty"`
	// Slots fills each slot, by slot name.
	Slots      SlotFills `yaml:"slots" json:"slots"`
	Properties Values    `yaml:"properties,omitempty" json:"properties,omitempty"`
}

// SlotFills is a system template's fill per slot, by slot name.
type SlotFills map[string]SlotFill

// UnmarshalYAML reads the fills, refusing a slot written with no value
// (`video-bar:`): an empty slot is declared `{}`, so a fill left half
// written is caught rather than read as meant empty (#3284).
func (s *SlotFills) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.MappingNode {
		for i := 1; i < len(n.Content); i += 2 {
			if v := n.Content[i]; v.Kind == yaml.ScalarNode && v.ShortTag() == "!!null" {
				return fmt.Errorf("slot %q has no fill: name a component template or a product, or write {} to leave it empty", n.Content[i-1].Value)
			}
		}
	}
	var raw map[string]SlotFill
	if err := decodeStrict(n, &raw); err != nil {
		return err
	}
	*s = raw
	return nil
}

// SlotFill names what fills a slot: a component template or a bare product,
// at most one. A fill naming neither (`{}`) is a declared empty slot (#3284):
// the system lands without a component there, short on the slot until the
// operator fills it, as any system missing gear is.
type SlotFill struct {
	Component string `yaml:"component,omitempty" json:"component,omitempty"`
	Product   string `yaml:"product,omitempty" json:"product,omitempty"`
}

// Empty reports a declared empty slot: a fill naming neither a component
// template nor a product.
func (f SlotFill) Empty() bool { return f.Component == "" && f.Product == "" }

// Location is a location_template's body, and each location within it.
type Location struct {
	Type      string           `yaml:"type" json:"type"`
	Name      string           `yaml:"name,omitempty" json:"name,omitempty"`
	Label     string           `yaml:"label,omitempty" json:"label,omitempty"`
	Systems   []LocationSystem `yaml:"systems,omitempty" json:"systems,omitempty"`
	Locations []Location       `yaml:"locations,omitempty" json:"locations,omitempty"`
}

// LocationSystem is a system template landing in a location.
type LocationSystem struct {
	Template string `yaml:"template" json:"template"`
	Label    string `yaml:"label,omitempty" json:"label,omitempty"`
}

// Values are declared property values by name, each held as the JSON value
// storage writes.
type Values map[string]json.RawMessage

// UnmarshalYAML reads each value (any YAML value) as JSON.
func (v *Values) UnmarshalYAML(n *yaml.Node) error {
	var raw map[string]any
	if err := n.Decode(&raw); err != nil {
		return err
	}
	out := make(Values, len(raw))
	for k, val := range raw {
		b, err := json.Marshal(val)
		if err != nil {
			return fmt.Errorf("value of %s: %w", k, err)
		}
		out[k] = b
	}
	*v = out
	return nil
}

// Names returns the value names, sorted, so a caller writes them in a
// stable order.
func (v Values) Names() []string {
	out := make([]string, 0, len(v))
	for k := range v {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Catalog is the loaded, validated template set.
type Catalog struct {
	list   []Template
	byName map[string]*Template
}

// ErrNotFound is a template name the catalog does not hold.
var ErrNotFound = errors.New("template: not in the catalog")

// List returns the templates of one kind (every kind when kind is empty),
// ordered by kind then name. The slice is the caller's; the templates are
// shared and must not be modified.
func (c *Catalog) List(kind Kind) []Template {
	out := []Template{}
	for _, t := range c.list {
		if kind == "" || t.Kind == kind {
			out = append(out, t)
		}
	}
	return out
}

// Get returns the named template.
func (c *Catalog) Get(name string) (*Template, error) {
	t, ok := c.byName[name]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrNotFound, name)
	}
	return t, nil
}

// GetKind returns the named template when it is of the kind given: a name
// of another kind reads as absent, so a caller asking for a standard
// template never gets a system one.
func (c *Catalog) GetKind(name string, kind Kind) (*Template, error) {
	t, err := c.Get(name)
	if err != nil {
		return nil, err
	}
	if t.Kind != kind {
		return nil, fmt.Errorf("%w: %q is a %s, not a %s", ErrNotFound, name, t.Kind, kind)
	}
	return t, nil
}

//go:embed catalog/*.yaml
var shipped embed.FS

var (
	shippedOnce sync.Once
	shippedCat  *Catalog
	shippedErr  error
)

// Shipped returns the catalog this binary ships. A load failure is a build
// bug in an embedded asset (the package's tests load it), so it panics
// rather than making every caller handle an error that cannot happen in a
// tested build.
func Shipped() *Catalog {
	shippedOnce.Do(func() {
		shippedCat, shippedErr = LoadFS(shipped, "catalog")
	})
	if shippedErr != nil {
		panic("template: load the shipped catalog: " + shippedErr.Error())
	}
	return shippedCat
}

// LoadFS loads every .yaml file in dir of fsys into one catalog and
// validates it.
func LoadFS(fsys fs.FS, dir string) (*Catalog, error) {
	files, err := readDir(fsys, dir)
	if err != nil {
		return nil, err
	}
	return Load(files)
}

// ShippedWith is the shipped catalog with the templates of every .yaml file
// in dir of fsys beside it, validated as one: a template there may hang off
// or build on a shipped one, and its names may not repeat one. A lab offers
// its own templates this way (internal/labcatalog, ADR-3250).
func ShippedWith(fsys fs.FS, dir string) (*Catalog, error) {
	files, err := readDir(shipped, "catalog")
	if err != nil {
		return nil, err
	}
	extra, err := readDir(fsys, dir)
	if err != nil {
		return nil, err
	}
	for name, b := range extra {
		files[dir+"/"+name] = b
	}
	return Load(files)
}

// readDir is every regular file in dir of fsys, by name.
func readDir(fsys fs.FS, dir string) (map[string][]byte, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		b, err := fs.ReadFile(fsys, dir+"/"+e.Name())
		if err != nil {
			return nil, err
		}
		files[e.Name()] = b
	}
	return files, nil
}

// Load parses the files (name to content) into one catalog and validates
// it: every entry against its kind's shape, names unique across the
// catalog, and every reference between templates resolving to a template of
// the right kind.
func Load(files map[string][]byte) (*Catalog, error) {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	c := &Catalog{byName: map[string]*Template{}}
	seen := map[string]bool{}
	for _, file := range names {
		var doc struct {
			Templates []Template `yaml:"templates"`
		}
		dec := yaml.NewDecoder(bytes.NewReader(files[file]))
		dec.KnownFields(true)
		if err := dec.Decode(&doc); err != nil && !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("template: %s: %w", file, err)
		}
		// One document per file: a second would otherwise be dropped
		// without a word, and its templates never ship.
		var extra any
		if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("template: %s holds more than one YAML document; put every template under the one templates list", file)
		}
		for _, t := range doc.Templates {
			if err := t.Validate(); err != nil {
				return nil, fmt.Errorf("template: %s: %w", file, err)
			}
			if seen[t.Name] {
				return nil, fmt.Errorf("template: %s: %q is named twice in the catalog", file, t.Name)
			}
			seen[t.Name] = true
			c.list = append(c.list, t)
		}
	}
	sort.SliceStable(c.list, func(i, j int) bool {
		ki, kj := kindOrder(c.list[i].Kind), kindOrder(c.list[j].Kind)
		if ki != kj {
			return ki < kj
		}
		return c.list[i].Name < c.list[j].Name
	})
	for i := range c.list {
		c.byName[c.list[i].Name] = &c.list[i]
	}
	if err := c.validateRefs(); err != nil {
		return nil, err
	}
	return c, nil
}

func kindOrder(k Kind) int {
	for i, known := range Kinds {
		if k == known {
			return i
		}
	}
	return len(Kinds)
}

// nameRule is the platform's name rule for catalog and fleet names: lower
// case, digits and hyphens, starting with a letter or digit.
var nameRule = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

func checkName(what, name string) error {
	if name == "" {
		return fmt.Errorf("%s has no name", what)
	}
	if len(name) > 100 || !nameRule.MatchString(name) {
		return fmt.Errorf("%s name %q is not a legal name (lower case, digits and hyphens)", what, name)
	}
	return nil
}

// Validate checks one template's own shape, without reference to the rest
// of the catalog: the one validator a template is held to wherever it came
// from (the embedded catalog today, a stored manifest later, #1330).
func (t *Template) Validate() error {
	if err := checkName("a template", t.Name); err != nil {
		return err
	}
	if !t.Kind.Valid() {
		return fmt.Errorf("%s: unknown kind %q", t.Name, t.Kind)
	}
	if t.Label == "" {
		return fmt.Errorf("%s: no label", t.Name)
	}
	bodies := map[Kind]bool{
		KindStandard: t.Standard != nil, KindComponent: t.Component != nil,
		KindSystem: t.System != nil, KindLocation: t.Location != nil,
	}
	for k, set := range bodies {
		if set != (k == t.Kind) {
			if set {
				return fmt.Errorf("%s: a %s carries a %s body", t.Name, t.Kind, k)
			}
			return fmt.Errorf("%s: a %s needs its body", t.Name, t.Kind)
		}
	}
	var err error
	switch t.Kind {
	case KindStandard:
		err = t.Standard.validate()
	case KindComponent:
		err = t.Component.validate()
	case KindSystem:
		err = t.System.validate()
	case KindLocation:
		err = t.Location.validate(true)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", t.Name, err)
	}
	return nil
}

var slotImpacts = map[string]bool{"": true, "outage": true, "degraded": true, "none": true}

func (s *Standard) validate() error {
	alts := map[string]bool{}
	choices := map[string]bool{}
	for _, c := range s.Choices {
		if err := checkName("a choice", c.Name); err != nil {
			return err
		}
		if choices[c.Name] {
			return fmt.Errorf("choice %q is declared twice", c.Name)
		}
		choices[c.Name] = true
		if len(c.Alternates) < 2 {
			return fmt.Errorf("choice %q needs at least two alternates", c.Name)
		}
		seen := map[string]bool{}
		for _, a := range c.Alternates {
			if err := checkName("an alternate", a.Name); err != nil {
				return err
			}
			if seen[a.Name] {
				return fmt.Errorf("choice %q names alternate %q twice", c.Name, a.Name)
			}
			seen[a.Name] = true
			alts[c.Name+"/"+a.Name] = true
		}
	}
	if len(s.Slots) == 0 {
		return errors.New("a standard template declares no slots")
	}
	slots := map[string]bool{}
	for _, r := range s.Slots {
		if err := checkName("a slot", r.Name); err != nil {
			return err
		}
		if slots[r.Name] {
			return fmt.Errorf("slot %q is declared twice", r.Name)
		}
		slots[r.Name] = true
		if r.Quorum < 0 {
			return fmt.Errorf("slot %q has a negative quorum", r.Name)
		}
		if r.Capacity != nil && *r.Capacity < r.Quorate() {
			return fmt.Errorf("slot %q has a capacity below its quorum", r.Name)
		}
		if !slotImpacts[r.Impact] {
			return fmt.Errorf("slot %q has impact %q, want outage, degraded or none", r.Name, r.Impact)
		}
		if (r.Choice == "") != (r.Alternate == "") {
			return fmt.Errorf("slot %q names choice %q and alternate %q, want both or neither", r.Name, r.Choice, r.Alternate)
		}
		if r.Choice != "" && !alts[r.Choice+"/"+r.Alternate] {
			return fmt.Errorf("slot %q names unknown choice/alternate %s/%s", r.Name, r.Choice, r.Alternate)
		}
	}
	for _, lines := range [][]ContractLine{s.Props, s.Metrics} {
		seen := map[string]bool{}
		for _, l := range lines {
			if err := checkName("a contract line", l.Name); err != nil {
				return err
			}
			if seen[l.Name] {
				return fmt.Errorf("contract line %q is declared twice", l.Name)
			}
			seen[l.Name] = true
		}
	}
	if s.Map != nil {
		for _, p := range s.Map.Positions {
			if !slots[p.Slot] {
				return fmt.Errorf("the map places slot %q, which the template does not declare", p.Slot)
			}
		}
		// The rest of the map's rule is the write's own: one rule, held
		// here so a shipped map the create would refuse never loads.
		b, err := json.Marshal(s.Map)
		if err != nil {
			return fmt.Errorf("the map: %w", err)
		}
		if err := storage.ValidateStandardMap(b); err != nil {
			return fmt.Errorf("the map: %w", err)
		}
	}
	return nil
}

func (c *Component) validate() error {
	if err := checkName("the product", c.Product); err != nil {
		return err
	}
	if c.Attach.Driver != "" {
		if err := checkName("the driver", c.Attach.Driver); err != nil {
			return err
		}
	}
	if _, ok := c.Attach.Inputs[AddressInput]; ok {
		return fmt.Errorf("the attach preset sets %q, an address the caller supplies per component", AddressInput)
	}
	for _, name := range c.Properties.Names() {
		if err := checkName("a declared value", name); err != nil {
			return err
		}
	}
	return nil
}

func (s *System) validate() error {
	if err := checkName("the standard", s.Standard); err != nil {
		return err
	}
	if len(s.Slots) == 0 {
		return errors.New("a system template fills no slots")
	}
	for slot, fill := range s.Slots {
		if fill.Component != "" && fill.Product != "" {
			return fmt.Errorf("slot %q names both, want one of a component template or a product, or neither to leave it empty", slot)
		}
	}
	for _, name := range s.Properties.Names() {
		if err := checkName("a declared value", name); err != nil {
			return err
		}
	}
	return nil
}

func (p *Location) validate(root bool) error {
	if err := checkName("a location's location type", p.Type); err != nil {
		return err
	}
	if p.Name != "" {
		if err := checkName("a location", p.Name); err != nil {
			return err
		}
	}
	names := map[string]bool{}
	for i := range p.Locations {
		child := &p.Locations[i]
		if child.Name != "" {
			if names[child.Name] {
				return fmt.Errorf("location %q holds two locations named %q", p.Type, child.Name)
			}
			names[child.Name] = true
		}
		if err := child.validate(false); err != nil {
			return err
		}
	}
	for _, s := range p.Systems {
		if err := checkName("a system template", s.Template); err != nil {
			return err
		}
	}
	return nil
}

// validateRefs checks every reference between templates: a variant's parent
// is a standard template, a system's slot fills name component templates, a
// system template built on a standard template fills exactly the slots a
// conforming system needs (every unconditional slot, and one alternate's
// slots in full for each choice), and a location's systems name system
// templates.
func (c *Catalog) validateRefs() error {
	for i := range c.list {
		t := &c.list[i]
		var err error
		switch t.Kind {
		case KindStandard:
			if p := t.Standard.Parent; p != "" {
				_, err = c.GetKind(p, KindStandard)
				if err == nil && p == t.Name {
					err = errors.New("a standard template is its own parent")
				}
			}
		case KindSystem:
			err = c.validateSystemRefs(t.System)
		case KindLocation:
			err = c.validateLocationRefs(t.Location)
		}
		if err != nil {
			return fmt.Errorf("template: %s: %w", t.Name, err)
		}
	}
	return nil
}

func (c *Catalog) validateSystemRefs(s *System) error {
	for _, slot := range sortedKeys(s.Slots) {
		if comp := s.Slots[slot].Component; comp != "" {
			if _, err := c.GetKind(comp, KindComponent); err != nil {
				return fmt.Errorf("slot %q: %w", slot, err)
			}
		}
	}
	// A shipped system template builds to a standard the catalog ships, so
	// its fills are checked against that standard's slots here, and a
	// release withdrawing the standard template fails the load. (A create
	// from it may still name a standard of the operator's own.)
	std, err := c.GetKind(s.Standard, KindStandard)
	if err != nil {
		return fmt.Errorf("builds to %w", err)
	}
	_, err = StaffedSlots(std.Standard, s)
	return err
}

// StaffedSlots returns the slots of standard st a system built from sys
// fills, in declaration order, refusing a fill that names a slot st does not
// declare, an unconditional slot left unfilled, or a choice answered by
// anything but exactly one alternate's slots in full.
func StaffedSlots(st *Standard, sys *System) ([]Slot, error) {
	declared := map[string]Slot{}
	for _, r := range st.Slots {
		declared[r.Name] = r
	}
	for _, name := range sortedKeys(sys.Slots) {
		if _, ok := declared[name]; !ok {
			return nil, fmt.Errorf("fills slot %q, which standard %s does not declare", name, sysStandardName(sys))
		}
	}
	answered := map[string]string{}
	var out []Slot
	for _, r := range st.Slots {
		_, filled := sys.Slots[r.Name]
		if r.Choice == "" {
			if !filled {
				return nil, fmt.Errorf("leaves slot %q unfilled", r.Name)
			}
			out = append(out, r)
			continue
		}
		if !filled {
			continue
		}
		if prev, ok := answered[r.Choice]; ok && prev != r.Alternate {
			return nil, fmt.Errorf("answers choice %q with both %s and %s", r.Choice, prev, r.Alternate)
		}
		answered[r.Choice] = r.Alternate
		out = append(out, r)
	}
	for _, ch := range st.Choices {
		alt, ok := answered[ch.Name]
		if !ok {
			return nil, fmt.Errorf("answers choice %q with no alternate", ch.Name)
		}
		for _, r := range st.Slots {
			if r.Choice == ch.Name && r.Alternate == alt {
				if _, filled := sys.Slots[r.Name]; !filled {
					return nil, fmt.Errorf("answers choice %q with %s but leaves its slot %q unfilled", ch.Name, alt, r.Name)
				}
			}
		}
	}
	return out, nil
}

func sysStandardName(s *System) string { return s.Standard }

func (c *Catalog) validateLocationRefs(p *Location) error {
	for _, s := range p.Systems {
		if _, err := c.GetKind(s.Template, KindSystem); err != nil {
			return err
		}
	}
	for i := range p.Locations {
		if err := c.validateLocationRefs(&p.Locations[i]); err != nil {
			return err
		}
	}
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// decodeStrict decodes n into v refusing unknown fields, the KnownFields
// rule the file decoder applies, which a custom unmarshaler would otherwise
// bypass.
func decodeStrict(n *yaml.Node, v any) error {
	b, err := yaml.Marshal(n)
	if err != nil {
		return err
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	return dec.Decode(v)
}
