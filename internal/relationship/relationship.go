// Package relationship is the relationship type catalog (#3624): the closed
// set of ways two things in the fleet are joined, each type one row of facts
// (its verbs, which kinds its ends may be, its instances, its own columns,
// what it needs on the upstream, what deleting an end does, what it passes
// on). The catalog is embedded YAML the boot seed writes into
// relationship_type; the code reads the same rows to validate a driver's
// provides and uses, to check each type's table, and to write the
// relationship view. Pure: no I/O beyond the embedded file.
package relationship

import (
	_ "embed"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

//go:embed types.yaml
var typesYAML []byte

// The kinds an end may be.
const (
	KindComponent = "component"
	KindSystem    = "system"
)

// The relationship types this binary builds. Each phase of #3624 adds its own.
const (
	TypeObservation = "observation"
	TypeManagement  = "management"
	TypePower       = "power"
	TypeConnection  = "connection"
	TypeHost        = "host"
	TypeSignal      = "signal"
)

// The ways a relationship is made, its by column.
const (
	ByHand     = "hand"
	ByProposal = "proposal"
	ByMatch    = "match"
	ByDerived  = "derived"
	BySeed     = "seed"
)

// Bys is every way a relationship is made, in the order the docs list them.
var Bys = []string{ByHand, ByProposal, ByMatch, ByDerived, BySeed}

// Audited reports whether a write made this way writes an audit row: a person
// or a token audits, a match, a derivation or a seed does not (audit people,
// not transitions).
func Audited(by string) bool { return by == ByHand || by == ByProposal }

// The on-delete rules an end may have.
const (
	OnDeleteRemoved             = "removed"
	OnDeleteRefusedWhileFilling = "refused_while_filling"
	OnDeleteRefused             = "refused"
)

// The permissions a type may need on its upstream.
const (
	PermissionRead   = "read"
	PermissionUpdate = "update"
)

// The freshness rules: when a downstream counts as fresh again after its
// upstream recovers.
var freshnesses = []string{"next_poll", "signal_key", "observer_record", "at_once", "none"}

// OnDelete is what deleting each end of a relationship does to it.
type OnDelete struct {
	Upstream   string `yaml:"upstream" json:"upstream"`
	Downstream string `yaml:"downstream" json:"downstream"`
}

// Type is one relationship type: one row of the catalog.
type Type struct {
	Name              string   `yaml:"name" json:"name"`
	UpstreamVerb      string   `yaml:"upstream_verb" json:"upstream_verb"`
	DownstreamVerb    string   `yaml:"downstream_verb" json:"downstream_verb"`
	UpstreamKinds     []string `yaml:"upstream_kinds" json:"upstream_kinds"`
	DownstreamKinds   []string `yaml:"downstream_kinds" json:"downstream_kinds"`
	UpstreamInstances []string `yaml:"upstream_instances" json:"upstream_instances"`
	// UpstreamInstanceRequired is whether every relationship of the type must
	// name an upstream instance: power always comes from an outlet, a port or
	// an output, while a gateway connects a component through no port at all.
	UpstreamInstanceRequired bool       `yaml:"upstream_instance_required" json:"upstream_instance_required"`
	DownstreamInstances      []string   `yaml:"downstream_instances" json:"downstream_instances"`
	PerUpstreamInstance      *int       `yaml:"per_upstream_instance" json:"per_upstream_instance"`
	PerDownstream            *int       `yaml:"per_downstream" json:"per_downstream"`
	ExtraColumns             []string   `yaml:"extra_columns" json:"extra_columns"`
	UpstreamPermission       string     `yaml:"upstream_permission" json:"upstream_permission"`
	OnDelete                 OnDelete   `yaml:"on_delete" json:"on_delete"`
	QuorumAllowed            bool       `yaml:"quorum_allowed" json:"quorum_allowed"`
	FillsSlots               bool       `yaml:"fills_slots" json:"fills_slots"`
	Proposals                bool       `yaml:"proposals" json:"proposals"`
	Freshness                string     `yaml:"freshness" json:"freshness"`
	Behaviors                []Behavior `yaml:"behaviors" json:"behaviors"`
}

// Table is the type's own table.
func (t Type) Table() string { return t.Name + "_relationship" }

// HasUpstreamInstance reports whether instances names a row noun the type's
// upstream may carry.
func (t Type) HasUpstreamInstance(instances string) bool {
	return slices.Contains(t.UpstreamInstances, instances)
}

// HasExtraColumn reports whether the type's table has the extra column.
func (t Type) HasExtraColumn(name string) bool { return slices.Contains(t.ExtraColumns, name) }

// rowNouns is the one word for a single row of each instance the catalog may
// name. A driver's poll names its rows by the same word (driver.Poll.Row), so
// it also says which of a component's tables hold a relationship's rows.
var rowNouns = map[string]string{
	"outlets":    "outlet",
	"ports":      "port",
	"outputs":    "output",
	"inputs":     "input",
	"supplies":   "supply",
	"records":    "record",
	"card-slots": "card slot",
}

// RowNoun is the word for one of instances ("outlet" for outlets), empty for
// instances the catalog does not know.
func RowNoun(instances string) string { return rowNouns[instances] }

// RowNouns is the word for one of each of instances, in their order.
func RowNouns(instances []string) []string {
	out := make([]string, 0, len(instances))
	for _, i := range instances {
		out = append(out, RowNoun(i))
	}
	return out
}

// AllowsEnd reports whether kind may be the named end ("upstream" or
// "downstream").
func (t Type) AllowsEnd(end, kind string) bool {
	if end == "upstream" {
		return slices.Contains(t.UpstreamKinds, kind)
	}
	return slices.Contains(t.DownstreamKinds, kind)
}

// Column is how one extra column is stored: its column on the type's table
// and its SQL type. An extra column that names a catalog row is stored as
// that row's id (key is a property type, so its column is key_id).
type Column struct {
	Name string
	Type string
}

// ExtraColumns is every extra column a catalog row may name, with how it is
// stored. A row naming one not here is refused: its table could not hold it.
var ExtraColumns = map[string]Column{
	"key":   {Name: "key_id", Type: "uuid"},
	"value": {Name: "value", Type: "text"},
	// What a signal carries: media, audio or control.
	"carries": {Name: "carries", Type: "text"},
}

var (
	loadOnce sync.Once
	loaded   []Type
	loadErr  error
)

// Catalog is the shipped catalog, parsed and validated once. It panics on a
// malformed embedded file: the binary would ship a broken catalog, which a
// test catches first.
func Catalog() []Type {
	loadOnce.Do(func() { loaded, loadErr = Parse(typesYAML) })
	if loadErr != nil {
		panic(loadErr)
	}
	return slices.Clone(loaded)
}

// ByName is the shipped type of that name.
func ByName(name string) (Type, bool) {
	for _, t := range Catalog() {
		if t.Name == name {
			return t, true
		}
	}
	return Type{}, false
}

// Names is the shipped types' names, sorted.
func Names() []string {
	var out []string
	for _, t := range Catalog() {
		out = append(out, t.Name)
	}
	sort.Strings(out)
	return out
}

// Parse decodes a catalog document and validates every row.
func Parse(raw []byte) ([]Type, error) {
	var doc struct {
		Types []Type `yaml:"relationship_types"`
	}
	dec := yaml.NewDecoder(strings.NewReader(string(raw)))
	dec.KnownFields(true)
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("relationship: parse catalog: %w", err)
	}
	seen := map[string]bool{}
	for i := range doc.Types {
		t := &doc.Types[i]
		if seen[t.Name] {
			return nil, fmt.Errorf("relationship: type %q is listed twice", t.Name)
		}
		seen[t.Name] = true
		if t.UpstreamInstances == nil {
			t.UpstreamInstances = []string{}
		}
		if t.DownstreamInstances == nil {
			t.DownstreamInstances = []string{}
		}
		if t.ExtraColumns == nil {
			t.ExtraColumns = []string{}
		}
		if t.Behaviors == nil {
			t.Behaviors = []Behavior{}
		}
		if err := t.Validate(); err != nil {
			return nil, err
		}
	}
	return doc.Types, nil
}

// Validate refuses a row the code cannot honor, naming the fault.
func (t Type) Validate() error {
	if t.Name == "" || strings.ToLower(t.Name) != t.Name || strings.ContainsAny(t.Name, " -") {
		return fmt.Errorf("relationship: type name %q is not one lower-case word", t.Name)
	}
	if t.UpstreamVerb == "" || t.DownstreamVerb == "" {
		return fmt.Errorf("relationship: type %q needs both verbs", t.Name)
	}
	for end, kinds := range map[string][]string{"upstream": t.UpstreamKinds, "downstream": t.DownstreamKinds} {
		if len(kinds) == 0 {
			return fmt.Errorf("relationship: type %q names no %s kind", t.Name, end)
		}
		for _, k := range kinds {
			if k != KindComponent && k != KindSystem {
				return fmt.Errorf("relationship: type %q %s kind %q; want component or system", t.Name, end, k)
			}
		}
	}
	for _, i := range append(slices.Clone(t.UpstreamInstances), t.DownstreamInstances...) {
		if RowNoun(i) == "" {
			return fmt.Errorf("relationship: type %q names instances %q, which have no row noun", t.Name, i)
		}
	}
	if t.UpstreamInstanceRequired && len(t.UpstreamInstances) == 0 {
		return fmt.Errorf("relationship: type %q requires an upstream instance and names no upstream instances", t.Name)
	}
	for _, n := range []*int{t.PerUpstreamInstance, t.PerDownstream} {
		if n != nil && *n < 1 {
			return fmt.Errorf("relationship: type %q has a limit below one", t.Name)
		}
	}
	for _, c := range t.ExtraColumns {
		if _, ok := ExtraColumns[c]; !ok {
			return fmt.Errorf("relationship: type %q names extra column %q, which no table can hold", t.Name, c)
		}
	}
	if t.UpstreamPermission != PermissionRead && t.UpstreamPermission != PermissionUpdate {
		return fmt.Errorf("relationship: type %q upstream_permission %q; want read or update", t.Name, t.UpstreamPermission)
	}
	for _, d := range []string{t.OnDelete.Upstream, t.OnDelete.Downstream} {
		switch d {
		case OnDeleteRemoved, OnDeleteRefusedWhileFilling, OnDeleteRefused:
		default:
			return fmt.Errorf("relationship: type %q on_delete %q; want removed, refused_while_filling or refused", t.Name, d)
		}
	}
	if !slices.Contains(freshnesses, t.Freshness) {
		return fmt.Errorf("relationship: type %q freshness %q; want one of %s", t.Name, t.Freshness, strings.Join(freshnesses, ", "))
	}
	for _, b := range t.Behaviors {
		if err := b.validate(); err != nil {
			return fmt.Errorf("relationship: type %q: %w", t.Name, err)
		}
	}
	return nil
}
