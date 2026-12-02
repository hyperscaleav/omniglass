// Package devseed installs a small example fleet (locations, users, grants, and a
// worked reachability check) for a dev environment, applied by a lab's first run through the
// trusted direct-DB lane. It is idempotent: rows that already exist are left untouched,
// so it runs safely on every start.
//
// It is deliberately separate from the boot seed (internal/seed), which installs
// ship-with reference data on every server start in every environment. These are
// operator rows, not reference data, and they must NEVER run in production. The
// grants and locations here reference boot-seed reference data (roles, location
// types) by foreign key, so the boot seed must run first.
package devseed

import (
	"context"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/template"
	"github.com/hyperscaleav/omniglass/sim/component"
	"gopkg.in/yaml.v3"
)

//go:embed fixtures.yaml
var fixturesYAML []byte

// Doc is the parsed example-data fixture.
type Doc struct {
	Locations         []Location        `yaml:"locations"`
	Users             []User            `yaml:"users"`
	Variables         []Variable        `yaml:"variables"`
	Tags              []Tag             `yaml:"tags"`
	TagBindings       []TagBinding      `yaml:"tag_bindings"`
	Files             []File            `yaml:"files"`
	ProductProperties []ProductProperty `yaml:"product_properties"`
	Components        []Component       `yaml:"components"`
	Systems           []System          `yaml:"systems"`
	Members           []Member          `yaml:"members"`
	SlotAssignments   []SlotAssignment  `yaml:"slot_assignments"`
	// ComponentDependencies are the fleet's dependency edges (#1648): a
	// component fed from a PDU's outlet, or hosted by another component.
	ComponentDependencies []ComponentDependency `yaml:"component_dependencies"`
	// Alarms are alarms the seed raises by hand. The example fleet declares
	// none (#2434): every alarm it shows is raised by a rule from a cause in
	// Faults. Only the degraded scenarios fill this, from AlarmTemplates.
	Alarms []Alarm `yaml:"alarms"`
	// AlarmTemplates are the conditions the degraded scenarios hand-raise
	// across the fleet (Degrade); the example fleet raises none of them.
	AlarmTemplates []Alarm `yaml:"alarm_templates"`
	// Faults are what is really wrong in the example fleet (#2434): a cause
	// the engine judges, so every alarm it raises is true.
	Faults []Fault `yaml:"faults"`
	// EventRules are the fleet's own event rules, beside the official ones
	// the boot seed ships: what judges a Fault no official rule reads.
	EventRules []EventRule `yaml:"event_rules"`
	// Subscriptions are a lab's people's own alarm subscriptions, seeded with
	// the simulated fleet only, so its faults reach their inboxes.
	Subscriptions []Subscription `yaml:"subscriptions"`
	// CalcRules are operator calc rules (#2430): one is enough to populate the
	// Calc rules page and the metrics list's Written by column in a lab.
	CalcRules      []CalcRuleFixture `yaml:"calc_rules"`
	PropertyValues []Property        `yaml:"property_values"`
	SimSecrets     []SimSecret       `yaml:"sim_secrets"`
	SimEndpoints   []SimEndpoint     `yaml:"sim_endpoints"`
	SimComponents  []Component       `yaml:"sim_components"`
	// SimIdentityBindings tie the simulated conduit's room ids to the
	// systems they are the rooms of (#1282).
	SimIdentityBindings []IdentityBinding `yaml:"sim_identity_bindings"`
	// SimPushers are the simulated fleet's outside actors (#1370, #1743),
	// granted with the simulated fleet only.
	SimPushers []SimPusher `yaml:"sim_pushers"`
}

// CalcRuleFixture is one fixture calc rule (#2430). Output is the metric it
// writes; the metric is created beside it (a rule may only write a key nothing
// collects, so the boot catalog has none to borrow), unlabelled units aside.
type CalcRuleFixture struct {
	Name        string `yaml:"name"`
	Label       string `yaml:"label"`
	Description string `yaml:"description"`
	OwnerKind   string `yaml:"owner_kind"`
	Inputs      []struct {
		Alias string `yaml:"alias"`
		Key   string `yaml:"key"`
	} `yaml:"inputs"`
	Reduce string `yaml:"reduce"`
	Output struct {
		Name  string `yaml:"name"`
		Label string `yaml:"label"`
		Unit  string `yaml:"unit"`
	} `yaml:"output"`
}

// seedCalcRules writes the fixture's calc rules through the gateway, each after
// its output metric. Both are idempotent: a rule or metric that already exists is
// left as it is, so a re-seed writes nothing.
func seedCalcRules(ctx context.Context, gw storage.Gateway, actorID string, doc Doc) error {
	all := scope.Set{All: true}
	for _, c := range doc.CalcRules {
		// Looked up first: a re-create would trip the one-writer check on its own
		// output before it could report that the name is taken.
		if _, err := gw.GetCalcRule(ctx, c.Name); err == nil {
			continue
		} else if !errors.Is(err, storage.ErrCalcRuleNotFound) {
			return fmt.Errorf("devseed: look up calc rule %q: %w", c.Name, err)
		}
		spec := storage.MetricTypeSpec{Name: c.Output.Name, Label: c.Output.Label, DataType: "float"}
		if c.Output.Unit != "" {
			u := c.Output.Unit
			spec.Unit = &u
		}
		if _, err := gw.CreateMetricType(ctx, actorID, spec); err != nil && !errors.Is(err, storage.ErrMetricTypeExists) {
			return fmt.Errorf("devseed: create metric %q for calc rule %q: %w", c.Output.Name, c.Name, err)
		}
		inputs := make([]rules.CalcInput, 0, len(c.Inputs))
		for _, in := range c.Inputs {
			inputs = append(inputs, rules.CalcInput{Alias: in.Alias, Key: in.Key})
		}
		_, err := gw.CreateCalcRule(ctx, actorID, storage.CalcRuleSpec{
			Name: c.Name, Label: c.Label, Description: c.Description, OwnerKind: c.OwnerKind,
			Inputs: inputs, Reduce: rules.CalcReduce{Expr: c.Reduce}, OutputKey: c.Output.Name,
		}, all)
		if err != nil && !errors.Is(err, storage.ErrCalcRuleExists) {
			return fmt.Errorf("devseed: create calc rule %q: %w", c.Name, err)
		}
	}
	return nil
}

// ComponentDependency is one fixture dependency edge (#1648): Component
// depends on Upstream by Kind (power, host or path), a power edge naming the
// Upstream's Outlet that feeds it. Both ends are fixture keys.
type ComponentDependency struct {
	Component string `yaml:"component"`
	Upstream  string `yaml:"upstream"`
	Kind      string `yaml:"kind"`
	Outlet    string `yaml:"outlet"`
}

// seedComponentDependencies records the fixture's dependency edges through
// the gateway's own write, each end by the uuid the seed made. An edge
// already recorded is a no-op, so a re-seed writes nothing.
func seedComponentDependencies(ctx context.Context, gw storage.Gateway, actorID string, doc Doc, compIDs map[string]string) error {
	all := scope.Set{All: true}
	for _, d := range doc.ComponentDependencies {
		comp, ok := compIDs[d.Component]
		if !ok {
			return fmt.Errorf("devseed: dependency names component key %q, which the fleet has no component for", d.Component)
		}
		up, ok := compIDs[d.Upstream]
		if !ok {
			return fmt.Errorf("devseed: dependency names upstream key %q, which the fleet has no component for", d.Upstream)
		}
		_, err := gw.CreateComponentDependency(ctx, actorID, comp, storage.ComponentDependencySpec{Upstream: up, Kind: d.Kind, Outlet: d.Outlet}, all, all)
		if err != nil && !errors.Is(err, storage.ErrDependencyExists) {
			return fmt.Errorf("devseed: record %s depends on %s by %s: %w", d.Component, d.Upstream, d.Kind, err)
		}
	}
	return nil
}

// SimSecret is a secret the simulated fleet's endpoints reference (#1059):
// seeded with the simulated fleet only, beside the SNMP community, so a fleet
// without the simulator (the docs screenshots) carries none. It is a platform
// secret unless OwnerKind says otherwise (#168): "location" or "component",
// with Owner the fixture KEY of that location or component. The same Name at
// more than one tier is the planted cascade the effective-secrets view reads.
type SimSecret struct {
	Name       string            `yaml:"name"`
	Label      string            `yaml:"label"`
	SecretType string            `yaml:"secret_type"`
	OwnerKind  string            `yaml:"owner_kind"`
	Owner      string            `yaml:"owner"`
	Fields     map[string]string `yaml:"fields"`
}

// secretSpec is the gateway spec for a fixture secret: a platform one when it
// names no owner kind, else owned by the location or component its Owner key
// resolves to (an id, a legal reference wherever a name is, ADR-0062).
func (s SimSecret) secretSpec(locIDs, compIDs map[string]string) (storage.SecretSpec, error) {
	spec := storage.SecretSpec{Name: s.Name, Label: s.Label, SecretType: s.SecretType, OwnerKind: "platform", Fields: s.Fields}
	var ids map[string]string
	switch s.OwnerKind {
	case "", "platform":
		if s.Owner != "" {
			return spec, fmt.Errorf("devseed: platform secret %q names owner %q", s.Name, s.Owner)
		}
		return spec, nil
	case "location":
		ids = locIDs
	case "component":
		ids = compIDs
	default:
		return spec, fmt.Errorf("devseed: secret %q has owner_kind %q, want platform, location or component", s.Name, s.OwnerKind)
	}
	id, ok := ids[s.Owner]
	if !ok {
		return spec, fmt.Errorf("devseed: secret %q names unknown %s key %q", s.Name, s.OwnerKind, s.Owner)
	}
	spec.OwnerKind, spec.OwnerName = s.OwnerKind, &id
	return spec, nil
}

// SimEndpoint is one more endpoint on a simulated component, beside the one
// the simulated fleet's plan gives it (#1059): a driver attach at the
// component's simulated address, its port the driver's declared default
// (lifted as the simulator lifts it), plus the inputs given here. Component
// is a fixture key. Seeded once: a component already holding an endpoint of
// the driver's transport is left alone.
type SimEndpoint struct {
	Component string `yaml:"component"`
	// Driver attaches a driver; Transport, with no driver, is a bare probe
	// of that transport at the component's simulated address (#1370: icmp,
	// which no driver speaks, since a ping has no device API to read).
	Driver    string            `yaml:"driver"`
	Transport string            `yaml:"transport"`
	Label     string            `yaml:"label"`
	Inputs    map[string]string `yaml:"inputs"`
	// HostKey pins an ssh endpoint's host key when it is created (#1078),
	// declared the way an operator declares one (endpoint retry with a host
	// key), so the simulated face's own key is refused until it is trusted.
	HostKey string `yaml:"host_key"`
	// PlantedFault, when set, says this endpoint is broken on purpose and
	// why: a fault for a learner to find and fix (#1193). The lab's readiness
	// does not wait for it to read up.
	PlantedFault string `yaml:"planted_fault"`
}

// PlantedFault is a simulated endpoint the seed breaks on purpose.
type PlantedFault struct {
	Component string
	Driver    string
	// Label is the endpoint's label, which the API reports beside its
	// reachability: how the lab tells a planted fault from a real one.
	Label string
	Why   string
}

// PlantedFaults lists the simulated endpoints a scenario breaks on purpose,
// read from its fixture.
func PlantedFaults(sc Scenario) ([]PlantedFault, error) {
	doc, err := sc.Doc()
	if err != nil {
		return nil, err
	}
	var out []PlantedFault
	for _, e := range doc.SimEndpoints {
		if e.PlantedFault != "" {
			out = append(out, PlantedFault{Component: e.Component, Driver: e.Driver, Label: e.Label, Why: e.PlantedFault})
		}
	}
	return out, nil
}

// System is one example system: a thing in a room that either works or does not.
// Key is the fixture-local identity (see identity.go); Name is optional and its
// absence asks the platform to mint one from the system_type's stem. Standard
// names a boot-seeded contract whose slots it inherits live; SystemType names a
// boot-seeded use classifier (what the system is for, a separate axis
// from the standard); Location names a fixture location BY KEY.
type System struct {
	Key        string `yaml:"key"`
	Name       string `yaml:"name"`
	Label      string `yaml:"label"`
	Standard   string `yaml:"standard"`
	SystemType string `yaml:"system_type"`
	Location   string `yaml:"location"`
}

// Member binds a component into a system without giving it a job. The dev fleet
// needs the case explicitly, because it is the one an assignment cannot produce: a
// component that is in the room and accounted for while filling no declared slot.
// Both ends are fixture KEYS.
type Member struct {
	System    string `yaml:"system"`
	Component string `yaml:"component"`
}

// SlotAssignment staffs one of a system's slots. It also produces membership as a
// side effect, which is the point: the seed shows both ways a component comes to
// be in a system. System and Component are fixture keys; Slot names a slot the
// system's standard declares.
type SlotAssignment struct {
	System    string `yaml:"system"`
	Slot      string `yaml:"slot"`
	Component string `yaml:"component"`
}

// ProductProperty is one line the dev fleet adds to a product's declared-property
// contract: the schema half of the property primitive. Property names a row in the
// boot-seed property catalog (which owns the data type and validation). Default is
// decoded from YAML and, when present, re-encoded to jsonb (like a Variable); an
// omitted default leaves the line with none, so the seed can teach a
// default-vs-plain contrast.
type ProductProperty struct {
	Product  string `yaml:"product"`
	Property string `yaml:"property"`
	Default  any    `yaml:"default"`
	Required bool   `yaml:"required"`
}

// Component is one example device placed in the fleet. Key is the
// fixture-local identity; Name is optional and its absence asks the platform to
// mint one from the product's resolved component_type stem. Location names a
// fixture location BY KEY, resolved to its id at seed time (empty for an
// unplaced component); Product names a catalog SKU, whose contract supplies the
// component's properties and whose classification supplies the name's stem. A
// system binding is omitted for now (optional on create).
type Component struct {
	Key      string `yaml:"key"`
	Name     string `yaml:"name"`
	Label    string `yaml:"label"`
	Product  string `yaml:"product"`
	Location string `yaml:"location"`
}

// Alarm is one example alarm standing open against a component, so a fresh
// dev fleet has something actually wrong in it. Without one, every shortfall in
// the seed is a commissioning gap and no surface ever renders a failure: the
// fleet reads healthy and incomplete and nothing else, which teaches an
// operator (and a reviewer looking at a screenshot) that the platform cannot
// show a fault.
//
// DedupKey names what the alarm is about, so a re-raise on a second devseed run
// returns the alarm already standing rather than a duplicate. That is what makes
// this section idempotent without a read-before-write of its own.
//
// AppliesTo names the component types the alarm is a template for (a type
// matches itself and its descendants), so the degraded scenario never plants a
// lamp warning on a microphone. Empty means any component. It only steers the
// scenario's expansion; the fixture's own alarms name their component directly.
type Alarm struct {
	Component string   `yaml:"component"`
	Severity  string   `yaml:"severity"`
	Message   string   `yaml:"message"`
	DedupKey  string   `yaml:"dedup_key"`
	AppliesTo []string `yaml:"applies_to"`
}

// PropertyValue is one example literal a component declares over its product's
// contract: an override so the effective-properties panel teaches
// direct-vs-inherited. Component is a fixture key. Value is decoded from YAML and
// re-encoded to jsonb, exactly like a Variable.
type Property struct {
	Component string `yaml:"component"`
	Property  string `yaml:"property"`
	Value     any    `yaml:"value"`
}

// File is one example file handle over the blob store: its bytes ride inline in
// the fixture (Content), hashed and deduplicated on create. Sensitive seeds a
// flagged file (admin-tier only) so the directory shows both kinds.
type File struct {
	Name        string `yaml:"name"`
	ContentType string `yaml:"content_type"`
	Content     string `yaml:"content"`
	Sensitive   bool   `yaml:"sensitive"`
}

// Tag is one example key in the governed vocabulary, optionally with a platform
// default value. Propagates is a pointer so an omitted field defaults to true (a
// tag cascades unless the fixture opts out).
type Tag struct {
	Name          string   `yaml:"name"`
	AppliesTo     []string `yaml:"applies_to"`
	Propagates    *bool    `yaml:"propagates"`
	PlatformValue string   `yaml:"platform_value"`
}

// TagBinding is one example scoped binding, setting a key's value at a fixture
// location so the effective-tags cascade comes up with an override to teach.
// Key is the TAG's name (the governed vocabulary); Location is a fixture key.
type TagBinding struct {
	Key      string `yaml:"key"`
	Location string `yaml:"location"`
	Value    string `yaml:"value"`
}

// Variable is one example platform variable (a macro). Value is decoded from YAML
// and re-encoded to jsonb, so `value: 30` seeds the number and `value: {a: 1}` the
// object. The platform tier keeps the fixture free of an owner dependency.
type Variable struct {
	Name      string `yaml:"name"`
	ValueType string `yaml:"value_type"`
	Value     any    `yaml:"value"`
}

// Location is one node of the example tree. Key is the fixture-local identity;
// Name is optional and its absence asks the platform to mint one from the
// location_type's name rule (only a POSITIONAL type has one, so a campus, a
// building and a room must each carry a name). Parent names a location declared
// earlier in the document BY KEY (empty for a root).
type Location struct {
	Key    string `yaml:"key"`
	Name   string `yaml:"name"`
	Label  string `yaml:"label"`
	Type   string `yaml:"type"`
	Parent string `yaml:"parent"`
}

// User is one example person with a known password and its grants.
type User struct {
	Username string  `yaml:"username"`
	Password string  `yaml:"password"`
	Label    string  `yaml:"label"`
	Grants   []Grant `yaml:"grants"`
}

// Grant assigns a role at a scope. ScopeRef names a fixture location BY KEY
// (resolved to its id at seed time) for a location-scoped grant; it is empty for
// the all scope.
type Grant struct {
	Role      string `yaml:"role"`
	ScopeKind string `yaml:"scope_kind"`
	ScopeRef  string `yaml:"scope_ref"`
	ScopeOp   string `yaml:"scope_op"`
}

// Fixtures parses the embedded example data. Exposed so a pure unit test can
// check the fixture's shape without a database.
func Fixtures() (Doc, error) {
	var doc Doc
	if err := yaml.Unmarshal(fixturesYAML, &doc); err != nil {
		return Doc{}, fmt.Errorf("devseed: parse fixtures: %w", err)
	}
	return doc, nil
}

// Options tunes a Run. SimFleet wires the simulated fleet (addresses and
// endpoints on the dev outpost for every component the simulator serves).
// SimPortOffset is the lift the simulator applies to ports below 1024, which
// the endpoints target: 0 (the default) for one that binds the real ports, in
// a container as the lab's does; a lift for one run unprivileged on a host.
type Options struct {
	SimFleet      bool
	SimPortOffset int
}

// Run installs the example fleet idempotently through the Storage Gateway.
// actorID is the audit actor for the created rows (empty for a system actor). The
// trusted lane grants the all scope; callers are the direct-DB commands, never a
// request handler.
func Run(ctx context.Context, gw storage.Gateway, actorID string) error {
	return RunWith(ctx, gw, actorID, Options{SimFleet: true})
}

// RunWith is Run with options: the docs screenshot harness seeds without
// the simulated fleet, whose hundred-odd audited endpoint creates would
// fill the pages it photographs.
func RunWith(ctx context.Context, gw storage.Gateway, actorID string, opts Options) error {
	doc, err := Fixtures()
	if err != nil {
		return err
	}
	return runDoc(ctx, gw, actorID, doc, opts)
}

// runDoc seeds one fixture document: the example fleet, or a scenario's
// expansion of it (scenario.go).
func runDoc(ctx context.Context, gw storage.Gateway, actorID string, doc Doc, opts Options) error {
	all := scope.Set{All: true}

	// The standards the fleet\'s systems conform to, created from the template
	// catalog through the same primitive POST /standards:createFromTemplate uses (ADR-0827):
	// the boot seed plants none. A standard already held is left as it is.
	if _, err := template.CreateAllStandards(ctx, gw, template.Shipped(), actorID); err != nil {
		return fmt.Errorf("devseed: create the standards from their templates: %w", err)
	}

	// Locations first, parents before children (the fixture is ordered so) so a
	// child's parent resolves. locIDs maps a fixture KEY to the row's id, which is
	// what every later reference (a grant's scope, a tag binding, a component's
	// placement) is resolved through: an id is a legal reference wherever a name
	// is (ADR-0062), and two of these locations are called `1`.
	locIDs := map[string]string{}
	locIndex, err := locationGenIndex(ctx, gw, all)
	if err != nil {
		return err
	}
	for _, l := range doc.Locations {
		var parentID string
		if l.Parent != "" {
			id, ok := locIDs[l.Parent]
			if !ok {
				return fmt.Errorf("devseed: location %q references unknown parent key %q", l.Key, l.Parent)
			}
			parentID = id
		}
		slot := genSlot{bucket: bucketOf(parentID, ""), class: l.Type}
		id, err := existingRowID(l.Name, l.Key, slot, locIndex, func(name string) (string, error) {
			existing, err := gw.GetLocation(ctx, name, all)
			if errors.Is(err, storage.ErrLocationNotFound) {
				return "", nil
			}
			if err != nil {
				return "", err
			}
			return existing.ID, nil
		})
		if err != nil {
			return fmt.Errorf("devseed: check location %q: %w", l.Key, err)
		}
		if id != "" {
			locIDs[l.Key] = id
			continue
		}
		// An empty Name asks the platform to name the row, which only a
		// positional location_type can answer (#687), and no shipped one is
		// (ADR-0103). So every location in this fleet carries a name and the
		// spec below always supplies one; the components and the systems are
		// what demonstrate the generator.
		spec := storage.LocationSpec{Name: l.Name, Label: l.Label, LocationType: l.Type}
		if parentID != "" {
			p := parentID
			spec.ParentName = &p
		}
		created, err := gw.CreateLocation(ctx, actorID, spec, all, all)
		if err != nil {
			return fmt.Errorf("devseed: create location %q: %w", l.Key, err)
		}
		locIDs[l.Key] = created.ID
	}

	if err := seedPeopleAndConfig(ctx, gw, actorID, doc, locIDs); err != nil {
		return err
	}

	// Components: an example device placed in the fleet, so the Components directory
	// comes up populated. Locations and products must already be seeded (above, and the
	// boot seed) for the placement and the product binding to resolve. None of them
	// names itself, so none can be looked up by name on a second run: each is
	// recognised by its position among the platform-named rows of its product's
	// classification in its own room (see identity.go).
	compIDs := map[string]string{}
	compIndex, err := componentGenIndex(ctx, gw, all)
	if err != nil {
		return err
	}
	// A component staffing a slot is numbered within it, as the scale lab's are
	// (#2757): the platform's own counter spans a stem across the room, so the
	// only wireless microphone of a room with two ceiling ones read 3.
	slotLabel := slotLabels(doc, componentTypeLabelsByProduct())
	seedComponent := func(c Component) error {
		var locID string
		if c.Location != "" {
			id, ok := locIDs[c.Location]
			if !ok {
				return fmt.Errorf("devseed: component %q references unknown location key %q", c.Key, c.Location)
			}
			locID = id
		}
		slot := genSlot{bucket: bucketOf("", locID), class: productClass(c.Product)}
		id, err := existingRowID(c.Name, c.Key, slot, compIndex, func(name string) (string, error) {
			existing, err := gw.GetComponent(ctx, name, all)
			if errors.Is(err, storage.ErrComponentNotFound) {
				return "", nil
			}
			if err != nil {
				return "", err
			}
			return existing.ID, nil
		})
		if err != nil {
			return fmt.Errorf("devseed: check component %q: %w", c.Key, err)
		}
		if id != "" {
			compIDs[c.Key] = id
			return nil
		}
		spec := storage.ComponentSpec{Name: c.Name, Label: c.Label}
		if l, ok := slotLabel[c.Key]; ok {
			spec.Label = l
		}
		if locID != "" {
			l := locID
			spec.LocationName = &l
		}
		if c.Product != "" {
			prod := c.Product
			spec.ProductName = &prod
		}
		created, err := gw.CreateComponent(ctx, actorID, spec, all, all, all, all, all)
		if err != nil {
			return fmt.Errorf("devseed: create component %q: %w", c.Key, err)
		}
		compIDs[c.Key] = created.ID
		return nil
	}
	for _, c := range doc.Components {
		if err := seedComponent(c); err != nil {
			return err
		}
	}

	// Systems: the thing in the room that either works or does not, conforming to a
	// standard created from a template (above) whose slots it inherits live. Locations must already be
	// seeded for the placement to resolve. Recognised the same way a component is,
	// with the system_type as the classification whose stem is minted.
	sysIDs := map[string]string{}
	sysIndex, err := systemGenIndex(ctx, gw, all)
	if err != nil {
		return err
	}
	for _, s := range doc.Systems {
		var locID string
		if s.Location != "" {
			id, ok := locIDs[s.Location]
			if !ok {
				return fmt.Errorf("devseed: system %q references unknown location key %q", s.Key, s.Location)
			}
			locID = id
		}
		slot := genSlot{bucket: bucketOf("", locID), class: s.SystemType}
		id, err := existingRowID(s.Name, s.Key, slot, sysIndex, func(name string) (string, error) {
			existing, err := gw.GetSystem(ctx, name, all)
			if errors.Is(err, storage.ErrSystemNotFound) {
				return "", nil
			}
			if err != nil {
				return "", err
			}
			return existing.ID, nil
		})
		if err != nil {
			return fmt.Errorf("devseed: check system %q: %w", s.Key, err)
		}
		if id != "" {
			sysIDs[s.Key] = id
			continue
		}
		spec := storage.SystemSpec{Name: s.Name, Label: s.Label}
		if s.Standard != "" {
			std := s.Standard
			spec.StandardID = &std
		}
		if s.SystemType != "" {
			st := s.SystemType
			spec.SystemTypeID = &st
		}
		if locID != "" {
			l := locID
			spec.LocationName = &l
		}
		created, err := gw.CreateSystem(ctx, actorID, spec, all, all, all)
		if err != nil {
			return fmt.Errorf("devseed: create system %q: %w", s.Key, err)
		}
		sysIDs[s.Key] = created.ID
	}

	// Members: a component bound into a system without a job, which is the case an
	// assignment cannot produce. AddMember is idempotent, so a re-run changes
	// nothing and no existence check is needed. Both ends are addressed by id,
	// because a generated name is unique only within its own room.
	for _, m := range doc.Members {
		sysID, compID, err := memberEnds(sysIDs, compIDs, m.System, m.Component)
		if err != nil {
			return err
		}
		if err := gw.AddMember(ctx, actorID, sysID, compID, all, all, all, all); err != nil {
			return fmt.Errorf("devseed: add member %s/%s: %w", m.System, m.Component, err)
		}
	}

	// Slot assignments: staffing, which also creates the membership. Last of the
	// three, since it needs both ends to exist. Idempotent on conflict.
	for _, ra := range doc.SlotAssignments {
		sysID, compID, err := memberEnds(sysIDs, compIDs, ra.System, ra.Component)
		if err != nil {
			return err
		}
		if err := gw.AssignSlot(ctx, actorID, sysID, ra.Slot, compID, all, all, all, all); err != nil {
			return fmt.Errorf("devseed: assign %s to %s/%s: %w", ra.Component, ra.System, ra.Slot, err)
		}
	}

	// Dependency edges: after the components, so both ends resolve to the
	// uuids the seed made (a name is unique only in its placement).
	if err := seedComponentDependencies(ctx, gw, actorID, doc, compIDs); err != nil {
		return err
	}

	// Calc rules: catalog-level, so they need no fleet row; written before the
	// alarms only to keep the fleet writes together.
	if err := seedCalcRules(ctx, gw, actorID, doc); err != nil {
		return err
	}

	// Faults (#2434): the fleet's own event rules, then, with no simulator to
	// hold a fault, the reading each fault began with, landed through the
	// ingest so the rules judge it. Last of the fleet writes, since the
	// component must exist and be staffed for its alarm to reach anything above
	// it. Beside the simulator the fault is an impairment instead, held from
	// when the device is wired (seedSimFleet).
	if err := seedEventRules(ctx, gw, actorID, doc); err != nil {
		return err
	}
	if !opts.SimFleet {
		if err := seedFaultReadings(ctx, gw, doc, compIDs); err != nil {
			return err
		}
	}
	// Hand-raised alarms: the degraded scenarios' alarm storm alone (Degrade);
	// the example fleet raises none. RaiseAlarm recomputes health in the same
	// transaction. The fixture references the component BY KEY, resolved to
	// its uuid here: most components are platform-named, so the minted name is
	// not the fixture's to know, and a bare name could be ambiguous across
	// rooms anyway.
	// Beside the simulator a simulated component collects healthy, so an alarm
	// raised by hand on it has no rule behind it and contradicts the device
	// (#2468): those are left to the simulator's faults and the rules.
	alarms := doc.Alarms
	if opts.SimFleet {
		kept, err := simulatedAlarmsDropped(doc)
		if err != nil {
			return err
		}
		alarms = kept.Alarms
	}
	for _, a := range alarms {
		compID, ok := compIDs[a.Component]
		if !ok {
			return fmt.Errorf("devseed: alarm references unknown component key %q", a.Component)
		}
		if _, err := gw.RaiseAlarm(ctx, actorID, compID, storage.AlarmSpec{
			Severity: a.Severity, Message: a.Message, DedupKey: a.DedupKey,
		}); err != nil {
			return fmt.Errorf("devseed: raise alarm on %q: %w", a.Component, err)
		}
	}

	if err := seedPropertyValues(ctx, gw, actorID, doc, compIDs); err != nil {
		return err
	}
	// A worked reachability check on a component, so the console's Reachability panel
	// renders a real verdict + availability strip instead of an empty "unknown".
	if err := seedReachability(ctx, gw, actorID, locIDs); err != nil {
		return err
	}
	// A handful of native call-started events on a boardroom video bar, so the
	// console's event panel comes up populated instead of empty. Addressed by the
	// id its fixture key resolved to: the bar's name is the platform's.
	barID, ok := compIDs[eventComponent]
	if !ok {
		return fmt.Errorf("devseed: the event fixture component %q is not in the fleet", eventComponent)
	}
	if err := seedEvents(ctx, gw, barID); err != nil {
		return err
	}
	// Raw device log lines on the huddle room's display, so the console's log panel
	// (the ingest lane, ADR-0066) comes up populated. These are logs, not events.
	displayID, ok := compIDs[logComponent]
	if !ok {
		return fmt.Errorf("devseed: the log fixture component %q is not in the fleet", logComponent)
	}
	if err := seedLogs(ctx, gw, displayID); err != nil {
		return err
	}
	// The edge outpost's own self-logs, so the outpost blade's Self-logs panel comes up
	// populated: the outpost narrating itself (ADR-0066), owner-bound to the outpost.
	if err := seedOutpostLogs(ctx, gw, reachOutpost); err != nil {
		return err
	}
	// Samples on the huddle system for the metric contract its standard
	// declares (#790): the system zoom's KPI tiles render only what the
	// standard declares, and a tile reads its latest sample.
	if err := seedStandardMetrics(ctx, gw, sysIDs, kpiSystem); err != nil {
		return err
	}
	// The telemetry breadth (#796): events, logs, series, and alarm history
	// across the fleet, so the workspace views have something real to say on
	// more rooms than the two worked examples.
	if err := seedTelemetryBreadth(ctx, gw, actorID, compIDs, sysIDs, devBreadth()); err != nil {
		return err
	}
	// Last: the simulated fleet, addresses and endpoints on the dev outpost for
	// every component the simulator serves, so a lab's outpost collects for
	// real. Last, so a failure here cannot skip the seeding before it.
	if !opts.SimFleet {
		return nil
	}
	// Only the example fleet's own devices are simulated, never a scenario's
	// copies of them (scenario.go) nor a device added by hand: one simulator
	// and one outpost collecting from thousands of devices would turn a dev
	// start into a load test of the collector. Limited on every run, whatever
	// the scenario, so a plain re-seed of a database a large scenario filled
	// does not wire the copies after the fact.
	base, err := Fixtures()
	if err != nil {
		return err
	}
	// The components that exist only beside the simulator (#1024): a cloud
	// service the docs' screenshots, seeded without it, carry none of.
	for _, c := range base.SimComponents {
		if err := seedComponent(c); err != nil {
			return err
		}
	}
	only := map[string]bool{}
	for _, c := range append(append([]Component(nil), base.Components...), base.SimComponents...) {
		if id, ok := compIDs[c.Key]; ok {
			only[id] = true
		}
	}
	// The people's own subscriptions, before any fault's alarm raises, so the
	// first one reaches their inboxes. With the simulated fleet only: a
	// fleet that holds still for the docs' screenshots tells no one.
	if err := seedSubscriptions(ctx, gw, actorID, base); err != nil {
		return err
	}
	faults, err := faultImpairments(base, compIDs)
	if err != nil {
		return err
	}
	if err := seedSimFleet(ctx, gw, actorID, opts.SimPortOffset, only, faults); err != nil {
		return err
	}
	if err := seedSimEndpoints(ctx, gw, actorID, base, locIDs, compIDs, opts.SimPortOffset, devOutpost); err != nil {
		return err
	}
	if err := seedSimSecrets(ctx, gw, actorID, base, locIDs, compIDs, true); err != nil {
		return err
	}
	if err := seedIdentityBindings(ctx, gw, actorID, base, compIDs, sysIDs); err != nil {
		return err
	}
	for _, p := range base.SimPushers {
		if len(p.Systems) == 0 {
			return fmt.Errorf("devseed: the simulated pusher %s names no system", p.Name)
		}
		for _, key := range p.Systems {
			sysID, ok := sysIDs[key]
			if !ok {
				return fmt.Errorf("devseed: the simulated pusher %s names unknown system key %q", p.Name, key)
			}
			if err := GrantPusher(ctx, gw, actorID, p.Name, sysID); err != nil {
				return err
			}
		}
	}
	// The breadth RTT series, after the endpoints they are the outpost's account
	// of.
	return seedBreadthRTT(ctx, gw, compIDs, devBreadth().RTT)
}

// kpiSystem carries the sampled KPI values: the huddle room, the fleet's
// worked healthy example (and the docs shot's subject). Every other seeded
// room still carries the tiles' CONTRACT from its standard, unsampled, which
// is itself the teaching: contract first, sample when the room's build wires
// a source in.
const kpiSystem = "huddle-north"

// seedStandardMetrics lands one sample of the room-temperature and
// occupancy-count pair on the huddle system. The pair's contract is the
// standard templates' own (the occupied-space archetypes declare it, so every
// conforming system's zoom carries the tiles); the samples are append-only,
// so the sampled series is the sentinel: present means this ran, and a
// re-run writes nothing.
func seedStandardMetrics(ctx context.Context, gw storage.Gateway, sysIDs map[string]string, kpi string) error {
	sysID, ok := sysIDs[kpi]
	if !ok {
		return fmt.Errorf("devseed: the KPI fixture system %q is not in the fleet", kpi)
	}
	all := scope.Set{All: true}
	eff, err := gw.EffectiveMetrics(ctx, "system", sysID, all)
	if err != nil {
		return fmt.Errorf("devseed: check KPI samples: %w", err)
	}
	for _, m := range eff {
		if m.MetricTypeName == "room-temperature" && m.IsSampled {
			return nil
		}
	}
	// A day of temperature (a morning ramp, an afternoon peak) and a working
	// day of occupancy, newest last: enough shape for the Data tab's chart
	// to be judged, ending on the values the KPI tiles show.
	now := time.Now()
	writes := []storage.MetricSampleWrite{}
	temps := []float64{21.8, 21.6, 21.9, 22.4, 23.1, 23.8, 24.2, 23.9, 23.5}
	occ := []float64{0, 0, 4, 6, 6, 2, 5, 1, 0}
	for i := range temps {
		ts := now.Add(-time.Duration(len(temps)-1-i) * 3 * time.Hour).Add(-4 * time.Minute)
		writes = append(writes,
			storage.MetricSampleWrite{OwnerKind: "system", OwnerID: sysID, Key: "room-temperature", Value: temps[i], Source: "devseed", TS: ts},
			storage.MetricSampleWrite{OwnerKind: "system", OwnerID: sysID, Key: "occupancy-count", Value: occ[i], Source: "devseed", TS: ts},
		)
	}
	// The room's sensors are an outside producer: the push lane's writer.
	if err := gw.InsertMetricSamples(ctx, storage.PushWriter(), writes); err != nil {
		return fmt.Errorf("devseed: write KPI samples: %w", err)
	}
	return nil
}

// logComponent hangs the example log lines on the huddle room's display (a
// device that emits ordinary device logs: link, CEC, EDID, input, thermal). It
// is a fixture KEY, not a name: the platform names that display, and it names it
// display-1, which two other rooms also hold.
const logComponent = "huddle-display"

// exampleLogs are the display's recent raw log lines (ADR-0066), each offset back
// from now so the panel reads as a recent window (newest last). Two carry a higher
// severity so the panel's severity badges are visible; one carries a structured
// attributes payload. minsAgo is minutes before the seed's now.
var exampleLogs = []struct {
	message  string
	severity string
	facility string
	attrs    []byte
	labels   []byte
	minsAgo  int
}{
	{message: "power state changed to on", severity: "info", facility: "kern", minsAgo: 214},
	{message: "hdmi link state changed to up", severity: "info", facility: "kern", minsAgo: 212},
	{message: "edid read complete: 3840x2160@60", severity: "info", facility: "daemon", minsAgo: 211},
	{message: "cec handshake ok", severity: "info", facility: "daemon", minsAgo: 127},
	{message: "input switched to HDMI2", severity: "notice", facility: "daemon", attrs: []byte(`{"input":"hdmi2"}`), minsAgo: 46},
	// A classified line: a log line is untyped, but labels are how it gets sorted
	// into a class (system, firmware, application) without a catalog (ADR-0066).
	// This is the one seeded line carrying both structured columns.
	{message: "backlight temperature high, throttling", severity: "warning", facility: "kern", attrs: []byte(`{"celsius":71,"limit":68}`), labels: []byte(`{"class":"firmware"}`), minsAgo: 12},
}

// seedLogs installs the example log lines on the huddle display idempotently.
// The log_line table has an auto id and no natural unique key, so a naive
// re-insert would pile up duplicates on every seed-dev; guard on the component
// already carrying lines (ListComponentLogs unwindowed, limit 1) and skip
// when present. componentID is the row the fixture key resolved to.
func seedLogs(ctx context.Context, gw storage.Gateway, componentID string) error {
	existing, err := gw.ListComponentLogs(ctx, componentID, 0, 1, storage.LogFilter{})
	if err != nil {
		return fmt.Errorf("devseed: check logs: %w", err)
	}
	if len(existing) > 0 {
		return nil
	}
	now := time.Now().UTC()
	lines := make([]storage.LogLineWrite, 0, len(exampleLogs))
	for _, l := range exampleLogs {
		lines = append(lines, storage.LogLineWrite{
			OwnerKind:  "component",
			OwnerID:    componentID,
			Source:     "syslog",
			Severity:   l.severity,
			Facility:   l.facility,
			Message:    l.message,
			Attributes: l.attrs,
			Labels:     l.labels,
			TS:         now.Add(-time.Duration(l.minsAgo) * time.Minute),
		})
	}
	if err := gw.InsertLogLines(ctx, lines); err != nil {
		return fmt.Errorf("devseed: insert logs: %w", err)
	}
	return nil
}

// exampleOutpostLogs are the edge outpost's own operational self-logs (ADR-0066): the
// outpost narrating itself (connected, worklist pulled, a task skipped), not a
// component's device output. source and facility name the outpost subsystem; one
// carries a structured attributes payload and a higher severity so the panel's
// badge and disclosure both show. minsAgo is minutes before the seed's now.
var exampleOutpostLogs = []struct {
	message  string
	source   string
	severity string
	facility string
	attrs    []byte
	minsAgo  int
}{
	{message: "connected to bus", source: "outpost", severity: "info", facility: "enrollment", minsAgo: 63},
	{message: "worklist pulled", source: "outpost", severity: "info", facility: "collection", attrs: []byte(`{"tasks":2}`), minsAgo: 63},
	{message: "worklist pulled", source: "outpost", severity: "info", facility: "collection", attrs: []byte(`{"tasks":2}`), minsAgo: 33},
	{message: "task skipped", source: "collection", severity: "warning", facility: "collection", attrs: []byte(`{"task":"boardroom-a-hdmi","error":"unresolved host"}`), minsAgo: 12},
	{message: "worklist pulled", source: "outpost", severity: "info", facility: "collection", attrs: []byte(`{"tasks":2}`), minsAgo: 3},
}

// seedOutpostLogs installs an edge outpost's example self-logs idempotently, guarded on
// the outpost already carrying lines (ListOutpostLogs from the epoch, limit 1) the same
// way seedLogs guards, since outpost_log has an auto id and no natural unique key.
func seedOutpostLogs(ctx context.Context, gw storage.Gateway, outpost string) error {
	existing, err := gw.ListOutpostLogs(ctx, outpost, 0, 1)
	if err != nil {
		return fmt.Errorf("devseed: check outpost logs: %w", err)
	}
	if len(existing) > 0 {
		return nil
	}
	now := time.Now().UTC()
	lines := make([]storage.OutpostLogWrite, 0, len(exampleOutpostLogs))
	for _, l := range exampleOutpostLogs {
		lines = append(lines, storage.OutpostLogWrite{
			Outpost:    outpost,
			Source:     l.source,
			Severity:   l.severity,
			Facility:   l.facility,
			Message:    l.message,
			Attributes: l.attrs,
			TS:         now.Add(-time.Duration(l.minsAgo) * time.Minute),
		})
	}
	if err := gw.InsertOutpostLogs(ctx, lines); err != nil {
		return fmt.Errorf("devseed: insert outpost logs: %w", err)
	}
	return nil
}

// The worked reachability check the dev seed installs: an enrolled outpost and a lab
// DSP (a polaris-class 16-channel audio DSP) under the HQ boardroom, exposing two
// APIs. Each API is a transport-named endpoint: `web` (the HTTP
// management API) and `qrc` (the Q-SYS-style control protocol over raw tcp). Two
// endpoints on one device is the "APIs on this box" story: an endpoint is an API
// we intend to call, named by its protocol, not a network interface. Each has a poll
// task and enough samples for the panel to render a live verdict + availability
// strip.
// reachComponent is a NAME the operator typed, and the one component in the
// fleet that is not platform-named: there is no DSP product in the shipped
// catalog, so the generator would classify this box as a generic device and call
// it device-2, which says less than the operator's own word for it. It is
// therefore also the fleet's worked example of the name pen's other state,
// sitting beside six generated siblings. It needs no ancestry in it, because a
// component's name is unique within its room rather than across the fleet.
// reachLocation and reachOutpostLocation are fixture KEYS.
const (
	reachComponent       = "dsp"
	reachLocation        = "boardroom-a"
	reachOutpostLocation = "west"
	reachOutpost         = "edge-hq"
	reachHost            = "10.20.4.12"
	// reachProduct is what the demo DSP becomes with the simulated fleet: the
	// simulated DSP it was modeled on (HTTP 80, the line protocol on 1710).
	reachProduct = "polaris-dsp-16"
)

// reachChecks are the DSP's endpoints: each named by the transport it speaks and
// typed by its transport (the reachability axis; the driver that speaks the protocol
// over the transport is a later collection layer). flapped seeds the availability
// history with a brief-outage-then-recovered story (mostly up with a thin blip); an
// unflapped endpoint reads cleanly up. rttMs is the shared host ping; connMs is the
// per-port connect time.
var reachChecks = []struct {
	name    string
	itype   string
	port    int
	flapped bool
	rttMs   float64
	connMs  float64
}{
	{name: "web", itype: "http", port: 80, flapped: false, rttMs: 6.1, connMs: 2.2},
	{name: "qrc", itype: "tcp", port: 1710, flapped: true, rttMs: 6.1, connMs: 4.8},
}

// seedReachability installs the worked reachability checks idempotently through the
// Storage Gateway. Its sentinel is the first endpoint: samples are append-only,
// so once it exists the whole block has run and a re-run is a no-op (a second
// a second seed-dev must not double the samples). It authors each check the way an outpost
// runs one (endpoint + poll task) and writes a handful of samples keyed by the
// component (owner) and endpoint (instance), using ONLY registered canonical
// property_type names, so a wrong name would reject-not-project.
func seedReachability(ctx context.Context, gw storage.Gateway, actorID string, locIDs map[string]string) error {
	all := scope.Set{All: true}
	roomID, ok := locIDs[reachLocation]
	if !ok {
		return fmt.Errorf("devseed: the reachability location key %q is not in the fleet", reachLocation)
	}
	closetID, ok := locIDs[reachOutpostLocation]
	if !ok {
		return fmt.Errorf("devseed: the reachability outpost location key %q is not in the fleet", reachOutpostLocation)
	}

	// Sentinel: the first endpoint. Present means this block ran on an earlier start.
	existing, err := gw.ListComponentEndpoints(ctx, reachComponent)
	if err != nil {
		return fmt.Errorf("devseed: check reachability endpoints: %w", err)
	}
	for _, it := range existing {
		if it.Name == reachChecks[0].itype {
			return nil
		}
	}

	// The DSP the checks hang on, placed in the HQ boardroom. Tolerate an existing
	// component from a partial earlier run.
	if _, err := gw.GetComponent(ctx, reachComponent, all); errors.Is(err, storage.ErrComponentNotFound) {
		if _, err := gw.CreateComponent(ctx, actorID, storage.ComponentSpec{
			Name:         reachComponent,
			Label:        "Boardroom DSP",
			LocationName: &roomID,
		}, all, all, all, all, all); err != nil {
			return fmt.Errorf("devseed: create reachability component: %w", err)
		}
	} else if err != nil {
		return fmt.Errorf("devseed: check reachability component: %w", err)
	}

	// The outpost, created then enrolled and claimed so it reads as enrolled in the
	// console (enrolled_at is stamped by a claim). The token lives only long enough to
	// claim; it is never returned or stored in cleartext. Tolerate an existing outpost.
	if _, err := gw.GetOutpost(ctx, reachOutpost, all); errors.Is(err, storage.ErrOutpostNotFound) {
		if _, err := gw.CreateOutpost(ctx, actorID, storage.OutpostSpec{
			Name:         reachOutpost,
			Label:        "HQ Edge Outpost",
			Description:  "HQ network closet",
			LocationName: &closetID,
		}, all, all); err != nil {
			return fmt.Errorf("devseed: create reachability outpost: %w", err)
		}
		token, hash, _, err := auth.NewBearerToken()
		if err != nil {
			return fmt.Errorf("devseed: mint outpost token: %w", err)
		}
		if _, err := gw.SetEnrollmentToken(ctx, actorID, reachOutpost, hex.EncodeToString(hash), all); err != nil {
			return fmt.Errorf("devseed: enroll reachability outpost: %w", err)
		}
		if _, err := gw.ClaimOutpost(ctx, reachOutpost, hex.EncodeToString(auth.HashToken(token))); err != nil {
			return fmt.Errorf("devseed: claim reachability outpost: %w", err)
		}
		// Outpost tags (N2): a couple of governed tags so the console shows the outpost's
		// Tags panel and the list's Tags column populated. Idempotent upserts.
		outpostName := reachOutpost
		if _, err := gw.SetTagBinding(ctx, actorID, "environment", "outpost", &outpostName, "prod", all, all); err != nil {
			return fmt.Errorf("devseed: tag reachability outpost environment: %w", err)
		}
		if _, err := gw.SetTagBinding(ctx, actorID, "asset-id", "outpost", &outpostName, "OUTPOST-EDGE-HQ", all, all); err != nil {
			return fmt.Errorf("devseed: tag reachability outpost asset-id: %w", err)
		}
	} else if err != nil {
		return fmt.Errorf("devseed: check reachability outpost: %w", err)
	}

	// Each endpoint: named by its transport, target = the DSP
	// host at the transport's port. A poll task rides each; samples tell its story.
	comp := reachComponent
	outpost := reachOutpost
	now := time.Now().UTC()
	for _, c := range reachChecks {
		// The endpoint is transport-named: its name is DERIVED from its transport
		// (c.itype). Its poll task derives automatically from creating it, so the
		// samples are instanced by the endpoint name (the transport).
		if _, err := gw.CreateEndpoint(ctx, actorID, storage.EndpointSpec{
			Transport: c.itype,
			Component: &comp,
			Outpost:   &outpost,
			Params:    []byte(fmt.Sprintf(`{"target":"%s:%d"}`, reachHost, c.port)),
		}, all); err != nil {
			return fmt.Errorf("devseed: create %s endpoint: %w", c.itype, err)
		}
		if err := seedReachSamples(ctx, gw, c.itype, c.flapped, c.rttMs, c.connMs, now); err != nil {
			return err
		}
	}
	return nil
}

// seedReachSamples writes one endpoint's reachability samples: the
// endpoint-reachable state (a fresh "up"; when flapped, an up baseline then a brief
// outage then the recovery, so the strip reads mostly up with a thin blip), the
// probe-layer results (ping + port, states) and their timings (metrics). Owner =
// the component, instance = the endpoint
// name. Only canonical property_type names are used (reject-not-project).
func seedReachSamples(ctx context.Context, gw storage.Gateway, iface string, flapped bool, rttMs, connMs float64, now time.Time) error {
	recovered := now.Add(-30 * time.Second)
	states := []storage.PropertySampleWrite{}
	if flapped {
		states = append(states,
			storage.PropertySampleWrite{OwnerKind: "component", OwnerID: reachComponent, Key: "endpoint-reachable", Instance: iface, Value: "up", Source: iface, TS: now.Add(-2 * time.Hour)},
			storage.PropertySampleWrite{OwnerKind: "component", OwnerID: reachComponent, Key: "endpoint-reachable", Instance: iface, Value: "down", Source: iface, TS: now.Add(-6 * time.Minute)},
		)
	}
	states = append(states,
		storage.PropertySampleWrite{OwnerKind: "component", OwnerID: reachComponent, Key: "endpoint-reachable", Instance: iface, Value: "up", Source: iface, TS: recovered},
		// The probe results beside the verdict: states, not numbers (#1592).
		storage.PropertySampleWrite{OwnerKind: "component", OwnerID: reachComponent, Key: "icmp-reachable", Instance: iface, Value: "up", Source: iface, TS: recovered},
		storage.PropertySampleWrite{OwnerKind: "component", OwnerID: reachComponent, Key: "tcp-open", Instance: iface, Value: "open", Source: iface, TS: recovered},
	)
	// Native probe keys: written as the outpost that holds the endpoint would,
	// under that endpoint alone (ADR-0161), naming it as their observer in
	// source (ADR-2877), which liveness reads.
	outpost := storage.OutpostWriter(reachComponent, iface)
	if err := gw.InsertPropertySamples(ctx, outpost, states); err != nil {
		return fmt.Errorf("devseed: insert %s property samples: %w", iface, err)
	}
	if err := gw.InsertMetricSamples(ctx, outpost, []storage.MetricSampleWrite{
		{OwnerKind: "component", OwnerID: reachComponent, Key: "icmp-rtt-avg", Instance: iface, Value: rttMs, Source: iface, TS: recovered},
		{OwnerKind: "component", OwnerID: reachComponent, Key: "tcp-connect-time", Instance: iface, Value: connMs, Source: iface, TS: recovered},
	}); err != nil {
		return fmt.Errorf("devseed: insert %s metric samples: %w", iface, err)
	}
	return nil
}

// The example events the dev seed installs on a boardroom video bar: a conferencing
// endpoint publishes call-started natively (an xAPI event) so the console's event
// panel comes up populated instead of empty. eventComponent is the fixture KEY of
// the boardroom's video bar (the platform names it videobar-1), resolved to an id so
// the event's component_id foreign key resolves. Every row uses the registered
// event_type key call-started (reject-not-project) and is stamped origin=caught: the
// device reported it, the platform did not derive it. Raw device logs are a separate
// ingest lane (ADR-0066), not seeded here.
const eventComponent = "bar-a"

// exampleEvents are the bar's recent call-started occurrences, each offset back from
// now so the panel reads as a recent window (spread over the last day, newest last).
// Two rows carry a structured attributes payload (the call's peer and protocol); the
// rest are plain messages. minsAgo is minutes before the seed's now.
var exampleEvents = []struct {
	message string
	attrs   []byte
	minsAgo int
}{
	{message: "call started with sip:room-204@hq.example", attrs: []byte(`{"peer":"sip:room-204@hq.example","protocol":"sip"}`), minsAgo: 1290},
	{message: "inbound call answered", minsAgo: 642},
	{message: "joined Teams meeting: Weekly Standup", attrs: []byte(`{"peer":"teams:weekly-standup","protocol":"msteams"}`), minsAgo: 213},
	{message: "call started with 4 participants", minsAgo: 27},
}

// seedEvents installs the example events on the video bar idempotently.
// The event table has an auto id (bigint identity) and no natural unique key, so a
// naive re-insert would pile up duplicates on every seed-dev; guard on the component
// already carrying events (ListComponentEvents from the epoch, limit 1) and skip when
// present, so a second run is a no-op. Owner = the component, instance empty (a
// device-level log, not per-interface). Mirrors seedReachability's sentinel pattern.
// componentID is the row the fixture key resolved to.
func seedEvents(ctx context.Context, gw storage.Gateway, componentID string) error {
	// Sentinel: any existing event on the component means this block already ran.
	existing, err := gw.ListComponentEvents(ctx, componentID, 0, 1, storage.EventFilter{})
	if err != nil {
		return fmt.Errorf("devseed: check events: %w", err)
	}
	if len(existing) > 0 {
		return nil
	}
	now := time.Now().UTC()
	evs := make([]storage.EventWrite, 0, len(exampleEvents))
	for _, e := range exampleEvents {
		evs = append(evs, storage.EventWrite{
			OwnerKind:  "component",
			OwnerID:    componentID,
			Key:        "call-started",
			Origin:     "caught",
			Message:    e.message,
			Attributes: e.attrs,
			Source:     "xapi",
			TS:         now.Add(-time.Duration(e.minsAgo) * time.Minute),
		})
	}
	if err := gw.InsertEvents(ctx, storage.PushWriter(), evs); err != nil {
		return fmt.Errorf("devseed: insert events: %w", err)
	}
	return nil
}

// breadthEventComponents are the bars that carry a day of call activity
// beside the boardroom's worked example: enough rooms that the Events tab
// reads populated wherever an operator lands. Fixture keys.

// seedBreadthRTT writes RTT series on a few components, so leaves beyond the
// DSP chart. A native probe key is the outpost's account of one of the
// component's endpoints (ADR-0161), so it runs after the simulated fleet gave
// each its endpoint, lands under that endpoint as the outpost would, and skips a
// component with none. Sentinel: a component whose endpoint already carries
// the series is left alone.
func seedBreadthRTT(ctx context.Context, gw storage.Gateway, compIDs map[string]string, keys []string) error {
	now := time.Now().UTC()
	for i, key := range keys {
		id, ok := compIDs[key]
		if !ok {
			continue
		}
		eps, err := gw.ListComponentEndpoints(ctx, id)
		if err != nil {
			return fmt.Errorf("devseed: breadth rtt endpoints: %w", err)
		}
		if len(eps) == 0 {
			continue
		}
		names := make([]string, len(eps))
		for k, ep := range eps {
			names[k] = ep.Name
		}
		sortStrings(names)
		ep := names[0]
		if had, err := gw.LatestMetricInstance(ctx, id, "icmp-rtt-avg", ep); err != nil {
			return fmt.Errorf("devseed: check breadth rtt: %w", err)
		} else if had != nil {
			continue
		}
		var series []storage.MetricSampleWrite
		for j := 0; j < 8; j++ {
			ts := now.Add(-time.Duration(7-j) * 3 * time.Hour)
			series = append(series, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: id, Key: "icmp-rtt-avg", Instance: ep, Value: 4.5 + float64(i) + 0.3*float64(j%3), Source: "devseed-breadth", TS: ts})
		}
		if err := gw.InsertMetricSamples(ctx, storage.OutpostWriter(id, ep), series); err != nil {
			return fmt.Errorf("devseed: breadth rtt samples: %w", err)
		}
	}
	return nil
}

// seedTelemetryBreadth writes the fleet-wide example telemetry (#796):
// call events on several bars, log lines on several devices, room series on
// every system whose standard declares them (the RTT series wait for their
// endpoints, seedBreadthRTT), and a raised-then-cleared alarm pair so the
// history surfaces show a healed
// alarm beside the standing ones. Sentinel: the breadth marker event on
// the first breadth bar; present means the whole block ran.
func seedTelemetryBreadth(ctx context.Context, gw storage.Gateway, actorID string, compIDs, sysIDs map[string]string, b breadth) error {
	if len(b.Calls) == 0 {
		return nil
	}
	first, ok := compIDs[b.Calls[0]]
	if !ok {
		return fmt.Errorf("devseed: the breadth fixture component %q is not in the fleet", b.Calls[0])
	}
	existing, err := gw.ListComponentEvents(ctx, first, 0, 200, storage.EventFilter{})
	if err != nil {
		return fmt.Errorf("devseed: check breadth events: %w", err)
	}
	for _, e := range existing {
		if e.Source == "devseed-breadth" {
			return nil
		}
	}
	now := time.Now().UTC()

	// Calls on the bars: a working day per room, offsets varied by index so
	// no two rooms tell the identical story.
	var events []storage.EventWrite
	for i, key := range b.Calls {
		id, ok := compIDs[key]
		if !ok {
			continue
		}
		base := now.Add(-time.Duration(2+i) * time.Hour)
		events = append(events,
			storage.EventWrite{OwnerKind: "component", OwnerID: id, Key: "call-started", Message: "call started", Source: "devseed-breadth", TS: base},
			storage.EventWrite{OwnerKind: "component", OwnerID: id, Key: "call-ended", Message: fmt.Sprintf("call ended after %d minutes", 24+7*i), Source: "devseed-breadth", TS: base.Add(time.Duration(24+7*i) * time.Minute)},
		)
	}
	// Input changes and a firmware update on displays.
	for i, key := range b.Inputs {
		id, ok := compIDs[key]
		if !ok {
			continue
		}
		events = append(events, storage.EventWrite{OwnerKind: "component", OwnerID: id, Key: "input-changed", Message: "HDMI 2 to HDMI 1", Source: "devseed-breadth", TS: now.Add(-time.Duration(5+i) * time.Hour)})
	}
	if err := gw.InsertEvents(ctx, storage.PushWriter(), events); err != nil {
		return fmt.Errorf("devseed: breadth events: %w", err)
	}

	// Log lines on a few devices beside the huddle display's worked set.
	var lines []storage.LogLineWrite
	for i, key := range b.Logs {
		id, ok := compIDs[key]
		if !ok {
			continue
		}
		base := now.Add(-time.Duration(30+10*i) * time.Minute)
		lines = append(lines,
			storage.LogLineWrite{OwnerKind: "component", OwnerID: id, Severity: "info", Message: "link established, 1Gb full duplex", Source: "device", TS: base},
			storage.LogLineWrite{OwnerKind: "component", OwnerID: id, Severity: "warning", Message: "ntp drift 210ms, resyncing", Source: "device", TS: base.Add(9 * time.Minute)},
			storage.LogLineWrite{OwnerKind: "component", OwnerID: id, Severity: "info", Message: "telemetry session established", Source: "device", TS: base.Add(11 * time.Minute)},
		)
	}
	if err := gw.InsertLogLines(ctx, lines); err != nil {
		return fmt.Errorf("devseed: breadth logs: %w", err)
	}

	var samples []storage.MetricSampleWrite
	// Room series on every system whose standard declares the pair, varied by
	// index; the huddle keeps its own worked pattern from seedStandardMetrics.
	roomStds := map[string]bool{"mr55": true, "mr65": true, "mr75": true, "mr86": true, "mr98": true, "divisible-conference": true, "huddle-room": true, "classroom": true, "training-room": true, "auditorium": true}
	keys := make([]string, 0, len(sysIDs))
	for k := range sysIDs {
		keys = append(keys, k)
	}
	sortStrings(keys)
	for i, k := range keys {
		if !b.RoomSeries || k == b.KPI || !roomStds[b.StandardOf[k]] {
			continue
		}
		id := sysIDs[k]
		for j := 0; j < 5; j++ {
			ts := now.Add(-time.Duration(4-j) * 5 * time.Hour)
			samples = append(samples,
				storage.MetricSampleWrite{OwnerKind: "system", OwnerID: id, Key: "room-temperature", Value: 21.0 + float64(i%5)*0.4 + 0.5*float64(j%2), Source: "devseed-breadth", TS: ts},
				storage.MetricSampleWrite{OwnerKind: "system", OwnerID: id, Key: "occupancy-count", Value: float64((i + j) % 7), Source: "devseed-breadth", TS: ts},
			)
		}
	}
	if err := gw.InsertMetricSamples(ctx, storage.PushWriter(), samples); err != nil {
		return fmt.Errorf("devseed: breadth samples: %w", err)
	}

	// A healed alarm: raised and cleared in the same seed, so the history
	// surfaces show a cleared row beside the standing alarms. Honest about
	// its age (the record cannot be backdated through the write path).
	if hl, ok := compIDs[b.HealedAlarm]; ok {
		a, err := gw.RaiseAlarm(ctx, actorID, hl, storage.AlarmSpec{Severity: "warning", Message: "Packet loss above threshold on the media port", DedupKey: "media-loss"})
		if err != nil {
			return fmt.Errorf("devseed: breadth raise: %w", err)
		}
		if err := gw.ClearAlarm(ctx, actorID, hl, a.ID); err != nil {
			return fmt.Errorf("devseed: breadth clear: %w", err)
		}
	}
	return nil
}

// breadth is the fleet-wide example telemetry's owners (#796), by the keys
// compIDs and sysIDs resolve: the bars that carry a day of calls, the
// displays that change input, the devices that log, the endpoints that carry
// an RTT series, the component whose healed alarm the history shows, the KPI
// system (which keeps its own worked series) and each system's standard.
type breadth struct {
	Calls, Inputs, Logs, RTT []string
	HealedAlarm, KPI         string
	StandardOf               map[string]string
	// RoomSeries lands the room-temperature and occupancy-count series on
	// each system: the dev fleet's, whose rooms have no rule that writes
	// them. A plan's rooms derive both from their members (roomRules), and a
	// rule's output takes no other writer.
	RoomSeries bool
}

// devBreadth is the dev fleet's breadth, by fixture key.
func devBreadth() breadth {
	b := breadth{
		Calls: []string{"huddle-bar", "briefing-bar", "ann-c1a", "wl3-c1a", "pava-c1a"}, Inputs: []string{"hl2-c3d", "wl3-c1d", "panel-a"},
		Logs: []string{"huddle-bar", "wl3-c1a", "aud-dsp"}, RTT: []string{"huddle-bar", "wl3-c1a", "briefing-bar"},
		HealedAlarm: "wl3-c1a", KPI: kpiSystem, StandardOf: map[string]string{}, RoomSeries: true,
	}
	if fx, err := Fixtures(); err == nil {
		for _, sy := range fx.Systems {
			b.StandardOf[sy.Key] = sy.Standard
		}
	}
	return b
}

// devOutpost places a dev fleet endpoint on the dev outpost.
func devOutpost(string) *string {
	o := reachOutpost
	return &o
}

// sortStrings is sort.Strings without dragging the import to one call site.
func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// slotLabels is the label of each fixture component that staffs a slot and
// names none of its own (#2757): its component type's label, and the place it
// holds among the slot's components when the slot holds several, so a lone one
// is unnumbered (the scale lab's rule, plan.go). A component in several slots
// reads by the first it is assigned to; one in no slot, or of a product the
// catalog does not label, is left to the shipped rule. typeLabels is the label
// of each product's component type. Pure.
func slotLabels(doc Doc, typeLabels map[string]string) map[string]string {
	product := map[string]string{}
	named := map[string]bool{}
	for _, c := range doc.Components {
		product[c.Key] = c.Product
		named[c.Key] = c.Label != ""
	}
	type slot struct{ system, slot string }
	members := map[slot][]string{}
	var firstSlot = map[string]slot{}
	for _, a := range doc.SlotAssignments {
		k := slot{a.System, a.Slot}
		dup := false
		for _, m := range members[k] {
			dup = dup || m == a.Component
		}
		if dup {
			continue
		}
		members[k] = append(members[k], a.Component)
		if _, ok := firstSlot[a.Component]; !ok {
			firstSlot[a.Component] = k
		}
	}
	out := map[string]string{}
	for key, k := range firstSlot {
		base := typeLabels[product[key]]
		if base == "" || named[key] {
			continue
		}
		if len(members[k]) == 1 {
			out[key] = base
			continue
		}
		for i, m := range members[k] {
			if m == key {
				out[key] = fmt.Sprintf("%s %d", base, i+1)
			}
		}
	}
	return out
}

// seedPeopleAndConfig seeds a document's people and their grants, its platform
// variables, tags and their bindings, files and product contract lines: the
// rows that reference no fleet row but a location (a grant's scope, a tag
// binding), resolved through locIDs. Idempotent, row by row. The dev fleet and
// a scenario's scene (#2932) both seed through it.
func seedPeopleAndConfig(ctx context.Context, gw storage.Gateway, actorID string, doc Doc, locIDs map[string]string) error {
	all := scope.Set{All: true}
	// Users next. A user that already exists (ErrUsernameTaken) is left as is,
	// grants included: those were created alongside the user on the first run, so a
	// re-run neither re-creates the user nor duplicates its grants. A user and its
	// grants are not one transaction (the Gateway has no cross-entity write), so an
	// infra fault between them could leave a user under-granted, and a re-run would
	// skip it. That is an accepted limit of dev-only fixture data: reset with
	// `omniglass lab run --fresh`.
	for _, u := range doc.Users {
		hash, err := auth.HashPassword(u.Password)
		if err != nil {
			return fmt.Errorf("devseed: hash password for %q: %w", u.Username, err)
		}
		pr, err := gw.CreatePerson(ctx, actorID, storage.PersonSpec{
			Username:     u.Username,
			Label:        u.Label,
			PasswordHash: hash,
		}, all)
		if errors.Is(err, storage.ErrUsernameTaken) {
			continue
		}
		if err != nil {
			return fmt.Errorf("devseed: create user %q: %w", u.Username, err)
		}
		for _, g := range u.Grants {
			spec := storage.GrantSpec{Role: g.Role, ScopeKind: g.ScopeKind, ScopeOp: g.ScopeOp}
			if g.ScopeKind != "all" {
				id, ok := locIDs[g.ScopeRef]
				if !ok {
					return fmt.Errorf("devseed: user %q grant references unknown location key %q", u.Username, g.ScopeRef)
				}
				spec.ScopeID = id
			}
			if _, err := gw.CreateGrant(ctx, actorID, pr.ID, spec, all); err != nil {
				return fmt.Errorf("devseed: grant %s to %q: %w", g.Role, u.Username, err)
			}
		}
	}

	// Platform variables: a couple of example macros so the Variables directory
	// comes up populated. A variable that already exists (ErrVariableExists) is
	// left as is, so a re-run adds nothing.
	for _, v := range doc.Variables {
		raw, err := json.Marshal(v.Value)
		if err != nil {
			return fmt.Errorf("devseed: encode variable %q: %w", v.Name, err)
		}
		_, err = gw.CreateVariable(ctx, actorID, storage.VariableSpec{
			Name: v.Name, ValueType: v.ValueType, OwnerKind: "platform", Value: raw,
		}, all)
		if errors.Is(err, storage.ErrVariableExists) {
			continue
		}
		if err != nil {
			return fmt.Errorf("devseed: create variable %q: %w", v.Name, err)
		}
	}

	// Tag keys, then their example bindings, so the Tags vocabulary and the
	// effective-tags cascade come up populated. A key that already exists
	// (ErrTagExists) is left as is; a binding is an upsert, so a re-run is a no-op.
	for _, tg := range doc.Tags {
		propagates := true
		if tg.Propagates != nil {
			propagates = *tg.Propagates
		}
		_, err := gw.CreateTag(ctx, actorID, storage.TagSpec{
			Name: tg.Name, AppliesTo: tg.AppliesTo, Propagates: propagates,
		}, all)
		if err != nil && !errors.Is(err, storage.ErrTagExists) {
			return fmt.Errorf("devseed: create tag %q: %w", tg.Name, err)
		}
		if tg.PlatformValue != "" {
			if err := bindTagOnce(ctx, gw, actorID, tg.Name, "platform", nil, tg.PlatformValue); err != nil {
				return fmt.Errorf("devseed: set platform tag %q: %w", tg.Name, err)
			}
		}
	}
	for _, b := range doc.TagBindings {
		loc, ok := locIDs[b.Location]
		if !ok {
			return fmt.Errorf("devseed: tag %q binds at unknown location key %q", b.Key, b.Location)
		}
		if err := bindTagOnce(ctx, gw, actorID, b.Key, "location", &loc, b.Value); err != nil {
			return fmt.Errorf("devseed: bind tag %q at %q: %w", b.Key, b.Location, err)
		}
	}

	// Files: a few example handles so the Files directory comes up populated.
	// A file handle has no natural unique key (the id is a uuid; the name is not
	// unique), so a plain re-create would duplicate rows; skip a fixture whose
	// name is already present to keep the seed idempotent. canAdmin is true here
	// (the seed runs at system scope) so a sensitive fixture can be created.
	existingFiles, err := gw.ListFiles(ctx, true)
	if err != nil {
		return fmt.Errorf("devseed: list files: %w", err)
	}
	haveFile := make(map[string]bool, len(existingFiles))
	for _, f := range existingFiles {
		haveFile[f.Name] = true
	}
	for _, f := range doc.Files {
		if haveFile[f.Name] {
			continue
		}
		if _, err := gw.CreateFile(ctx, actorID, storage.FileSpec{
			Name: f.Name, ContentType: f.ContentType, Data: []byte(f.Content), Sensitive: f.Sensitive,
		}, true); err != nil {
			return fmt.Errorf("devseed: create file %q: %w", f.Name, err)
		}
	}
	// Product contract lines: an extra property the dev fleet declares on a catalog
	// product, so the contract editor comes up with an operator-added line beside the
	// boot-seed ones. The product and the property catalog must already be seeded (the
	// boot seed runs first). A default is encoded to jsonb like a variable; an omitted
	// default stays nil. The upsert is keyed on (product, property), so a re-run
	// rewrites the same row rather than adding one.
	for _, pp := range doc.ProductProperties {
		spec := storage.ProductPropertySpec{PropertyTypeName: pp.Property, Required: pp.Required}
		if pp.Default != nil {
			raw, err := json.Marshal(pp.Default)
			if err != nil {
				return fmt.Errorf("devseed: encode contract default %s/%s: %w", pp.Product, pp.Property, err)
			}
			spec.DefaultValue = raw
		}
		if err := gw.UpsertProductProperty(ctx, pp.Product, spec); err != nil {
			return fmt.Errorf("devseed: declare contract %s/%s: %w", pp.Product, pp.Property, err)
		}
	}
	return nil
}

// seedPropertyValues sets each property value a document declares on its
// component, resolved through compIDs. The set is idempotent.
func seedPropertyValues(ctx context.Context, gw storage.Gateway, actorID string, doc Doc, compIDs map[string]string) error {
	all := scope.Set{All: true}
	// Property values: an override a component declares over its product's contract
	// (last, since both the component and the contract line must exist first), so the
	// effective-properties panel teaches direct-vs-inherited. The value is encoded to
	// jsonb like a variable. The set is idempotent, so a re-run changes nothing.
	for _, pv := range doc.PropertyValues {
		raw, err := json.Marshal(pv.Value)
		if err != nil {
			return fmt.Errorf("devseed: encode property value %s/%s: %w", pv.Component, pv.Property, err)
		}
		compID, ok := compIDs[pv.Component]
		if !ok {
			return fmt.Errorf("devseed: property value references unknown component key %q", pv.Component)
		}
		if _, err := gw.SetProperty(ctx, actorID, "component", compID, pv.Property, "", raw, all, all); err != nil {
			return fmt.Errorf("devseed: set property value %s/%s: %w", pv.Component, pv.Property, err)
		}
	}
	return nil
}

// bindTagOnce binds a tag on an owner that holds no binding of the key yet: a
// re-seed writes nothing (#2932), and a value an operator set since stands.
func bindTagOnce(ctx context.Context, gw storage.Gateway, actorID, key, ownerKind string, ownerName *string, value string) error {
	all := scope.Set{All: true}
	have, err := gw.ListEntityTags(ctx, ownerKind, ownerName, all)
	if err != nil {
		return err
	}
	for _, b := range have {
		same := ownerName == nil || (b.OwnerID != nil && *b.OwnerID == *ownerName) || b.OwnerName == *ownerName
		if b.Key == key && b.OwnerKind == ownerKind && same {
			return nil
		}
	}
	_, err = gw.SetTagBinding(ctx, actorID, key, ownerKind, ownerName, value, all, all)
	return err
}

// simulatedAlarmsDropped is doc without its hand-raised alarms on the example
// fleet's simulated components (WithoutSimulatedAlarms), read against the
// simulator's own catalog.
func simulatedAlarmsDropped(doc Doc) (Doc, error) {
	base, err := Fixtures()
	if err != nil {
		return Doc{}, err
	}
	cat, err := component.Catalog()
	if err != nil {
		return Doc{}, fmt.Errorf("devseed: load simulator catalog: %w", err)
	}
	return WithoutSimulatedAlarms(doc, base, func(product string) bool {
		_, ok := cat.ProfileFor(product)
		return ok
	}), nil
}
