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
	TypeConnection = "connection"
	TypeManages    = "manages"
	TypeMembership = "membership"
	TypeSchedules  = "schedules"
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
var freshnesses = []string{"next_poll", "signal_key", "upstream_record", "at_once", "none"}

// OnDelete is what deleting each end of a relationship does to it.
type OnDelete struct {
	Upstream   string `yaml:"upstream" json:"upstream"`
	Downstream string `yaml:"downstream" json:"downstream"`
}

// Type is one relationship type: one row of the catalog.
type Type struct {
	Name                string     `yaml:"name" json:"name"`
	UpstreamVerb        string     `yaml:"upstream_verb" json:"upstream_verb"`
	DownstreamVerb      string     `yaml:"downstream_verb" json:"downstream_verb"`
	UpstreamKinds       []string   `yaml:"upstream_kinds" json:"upstream_kinds"`
	DownstreamKinds     []string   `yaml:"downstream_kinds" json:"downstream_kinds"`
	UpstreamInstances   []string   `yaml:"upstream_instances" json:"upstream_instances"`
	DownstreamInstances []string   `yaml:"downstream_instances" json:"downstream_instances"`
	PerUpstreamInstance *int       `yaml:"per_upstream_instance" json:"per_upstream_instance"`
	PerDownstream       *int       `yaml:"per_downstream" json:"per_downstream"`
	ExtraColumns        []string   `yaml:"extra_columns" json:"extra_columns"`
	UpstreamPermission  string     `yaml:"upstream_permission" json:"upstream_permission"`
	OnDelete            OnDelete   `yaml:"on_delete" json:"on_delete"`
	QuorumAllowed       bool       `yaml:"quorum_allowed" json:"quorum_allowed"`
	FillsSlots          bool       `yaml:"fills_slots" json:"fills_slots"`
	Proposals           bool       `yaml:"proposals" json:"proposals"`
	Freshness           string     `yaml:"freshness" json:"freshness"`
	Behaviors           []Behavior `yaml:"behaviors" json:"behaviors"`
}

// Table is the type's own table.
func (t Type) Table() string { return t.Name + "_relationship" }

// ends is what the type's table calls each end in its columns. A connection
// runs from an output to an input, and its table says from and to (ADR-3752).
func (t Type) ends() (upstream, downstream string) {
	if t.Name == TypeConnection {
		return "from", "to"
	}
	return "upstream", "downstream"
}

// EndColumn is the column on the type's table that holds one end
// ("upstream" or "downstream") of one kind: each end is a typed pair of
// nullable foreign keys, <end>_component_id and <end>_system_id, of which a
// type's table carries the kinds it allows.
func (t Type) EndColumn(end, kind string) string {
	up, down := t.ends()
	if end == "upstream" {
		return up + "_" + kind + "_id"
	}
	return down + "_" + kind + "_id"
}

// InstanceColumn is the column on the type's table that holds the row of one
// end it is on: a connection's is the port.
func (t Type) InstanceColumn(end string) string {
	if t.Name == TypeConnection {
		up, down := t.ends()
		if end == "upstream" {
			return up + "_port"
		}
		return down + "_port"
	}
	return end + "_instance"
}

// HasUpstreamInstance reports whether instances names a row noun the type's
// upstream may carry.
func (t Type) HasUpstreamInstance(instances string) bool {
	return slices.Contains(t.UpstreamInstances, instances)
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
	"kind":       {Name: "kind", Type: "text"},
	"key":        {Name: "key_id", Type: "uuid"},
	"value":      {Name: "value", Type: "text"},
	"is_primary": {Name: "is_primary", Type: "boolean"},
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
	// A link lets the upstream write about the downstream, so a reader of the
	// upstream may not decide where its values land (#3889).
	if t.Has(BehaviorRoutesValues) && t.UpstreamPermission != PermissionUpdate {
		return fmt.Errorf("relationship: type %q routes values, so making one needs update on the upstream", t.Name)
	}
	for _, d := range []string{t.OnDelete.Upstream, t.OnDelete.Downstream} {
		switch d {
		case OnDeleteRemoved, OnDeleteRefusedWhileFilling, OnDeleteRefused:
		default:
			return fmt.Errorf("relationship: type %q on_delete %q; want removed, refused_while_filling or refused", t.Name, d)
		}
	}
	if t.Has(BehaviorRoutesValues) && !(slices.Contains(t.ExtraColumns, "key") && slices.Contains(t.ExtraColumns, "value")) {
		return fmt.Errorf("relationship: type %q routes values, so it needs the key and value columns that name a record", t.Name)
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
