package devseed

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sort"

	"gopkg.in/yaml.v3"

	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/sim/impair"
)

// A scenario's kit (#2932, ADR-2863) is what its world carries beside its
// rooms: the people, the configuration, the rules, the faults worth finding,
// the method zoo and the worked telemetry the dev fleet carried, declared
// beside the manifest (internal/lab/scenario/kits) in the dev fixture's own
// vocabulary, every reference to the world a scenario.Role. ResolveKit turns
// it into a fixture document whose keys are the plan's own names, and
// SeedPlan seeds it through the dev fleet's own seeding functions.

// kitDoc is a kit as written: the sections of a fixture document that
// reference no row but through a role, and the telemetry.
type kitDoc struct {
	Users             []User            `yaml:"users"`
	Variables         []Variable        `yaml:"variables"`
	Tags              []Tag             `yaml:"tags"`
	TagBindings       []TagBinding      `yaml:"tag_bindings"`
	Files             []File            `yaml:"files"`
	ProductProperties []ProductProperty `yaml:"product_properties"`
	PropertyValues    []Property        `yaml:"property_values"`
	CalcRules         []CalcRuleFixture `yaml:"calc_rules"`
	Faults            []Fault           `yaml:"faults"`
	EventRules        []EventRule       `yaml:"event_rules"`
	Subscriptions     []Subscription    `yaml:"subscriptions"`
	SimSecrets        []SimSecret       `yaml:"sim_secrets"`
	SimEndpoints      []SimEndpoint     `yaml:"sim_endpoints"`
	Telemetry         KitTelemetry      `yaml:"telemetry"`
}

// KitTelemetry is the worked telemetry a kit lands, each owner a role: the
// call events on a video bar, the device logs on a display, the site whose
// outpost narrates itself, the system whose KPI tiles carry a day of samples,
// and the breadth across the fleet (seedTelemetryBreadth).
type KitTelemetry struct {
	Events          string `yaml:"events"`
	Logs            string `yaml:"logs"`
	OutpostLogs     string `yaml:"outpost_logs"`
	StandardMetrics string `yaml:"standard_metrics"`
	Breadth         struct {
		Calls       []string `yaml:"calls"`
		Inputs      []string `yaml:"inputs"`
		Logs        []string `yaml:"logs"`
		RTT         []string `yaml:"rtt"`
		HealedAlarm string   `yaml:"healed_alarm"`
	} `yaml:"breadth"`
}

// Kit is a kit resolved against a plan: a fixture document keyed by the
// plan's names (a location's, a system's, a component's), its telemetry's
// owners by the same names, and every item the plan does not place, skipped.
type Kit struct {
	Doc       Doc
	Telemetry kitTelemetry
	// Skipped names each item whose role the plan does not place, with the
	// role: a size too small for the room it names.
	Skipped []string
}

// kitTelemetry is KitTelemetry resolved: owners by plan name, "" for none.
type kitTelemetry struct {
	Events, Logs, OutpostLogs, StandardMetrics string
	Breadth                                    breadth
}

// parseKit reads a kit's YAML, refusing a field it does not know.
func parseKit(data []byte) (kitDoc, error) {
	var k kitDoc
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&k); err != nil && !errors.Is(err, io.EOF) {
		return kitDoc{}, fmt.Errorf("devseed: parse the kit: %w", err)
	}
	return k, nil
}

// ShippedKit is the shipped scenario's kit resolved against p; a scenario
// with no kit resolves to an empty one.
func ShippedKit(p *scenario.Plan) (Kit, error) {
	data, ok := scenario.ShippedKit(p.Scenario)
	if !ok {
		return Kit{}, nil
	}
	k, err := parseKit(data)
	if err != nil {
		return Kit{}, err
	}
	return ResolveKit(k, p)
}

// KitPlantedFaults is every endpoint the scenario's kit breaks on purpose at
// the plan's size, by its label: what the lab's readiness does not wait for.
func KitPlantedFaults(p *scenario.Plan) ([]PlantedFault, error) {
	k, err := ShippedKit(p)
	if err != nil {
		return nil, err
	}
	var out []PlantedFault
	for _, e := range k.Doc.SimEndpoints {
		if e.PlantedFault != "" {
			out = append(out, PlantedFault{Component: e.Component, Driver: e.Driver, Label: e.Label, Why: e.PlantedFault})
		}
	}
	return out, nil
}

// ResolveKit resolves a kit's roles against a plan. A malformed role is an
// error; a role the plan does not place skips its item, named in Skipped. Pure.
func ResolveKit(k kitDoc, p *scenario.Plan) (Kit, error) {
	var bad []string
	out := Kit{}
	pick := func(role string) (scenario.Picked, bool) {
		r, err := scenario.ParseRole(role)
		if err != nil {
			bad = append(bad, err.Error())
			return scenario.Picked{}, false
		}
		return p.Pick(r)
	}
	location := func(role string) (string, bool) {
		got, ok := pick(role)
		return got.Location(), ok
	}
	component := func(role string) (string, bool) {
		got, ok := pick(role)
		if ok && got.Component == "" {
			bad = append(bad, fmt.Sprintf("role %q names no component: it needs a slot", role))
			return "", false
		}
		return got.Component, ok
	}
	system := func(role string) (string, bool) {
		got, ok := pick(role)
		if ok && got.System == "" {
			bad = append(bad, fmt.Sprintf("role %q names no system: it needs a standard", role))
			return "", false
		}
		return got.System, ok
	}
	skip := func(what, role string) { out.Skipped = append(out.Skipped, what+" ("+role+")") }

	d := Doc{Variables: k.Variables, Tags: k.Tags, Files: k.Files, ProductProperties: k.ProductProperties,
		CalcRules: k.CalcRules, EventRules: k.EventRules, Subscriptions: k.Subscriptions}
users:
	for _, u := range k.Users {
		grants := make([]Grant, 0, len(u.Grants))
		for _, g := range u.Grants {
			if g.ScopeKind != "all" {
				loc, ok := location(g.ScopeRef)
				if !ok {
					skip("user "+u.Username, g.ScopeRef)
					continue users
				}
				g.ScopeRef = loc
			}
			grants = append(grants, g)
		}
		u.Grants = grants
		d.Users = append(d.Users, u)
	}
	for _, b := range k.TagBindings {
		loc, ok := location(b.Location)
		if !ok {
			skip("tag binding "+b.Key, b.Location)
			continue
		}
		b.Location = loc
		d.TagBindings = append(d.TagBindings, b)
	}
	for _, pv := range k.PropertyValues {
		c, ok := component(pv.Component)
		if !ok {
			skip("property value "+pv.Property, pv.Component)
			continue
		}
		pv.Component = c
		d.PropertyValues = append(d.PropertyValues, pv)
	}
	for _, f := range k.Faults {
		c, ok := component(f.Component)
		if !ok {
			skip("fault", f.Component)
			continue
		}
		f.Component = c
		d.Faults = append(d.Faults, f)
	}
	for _, s := range k.SimSecrets {
		switch s.OwnerKind {
		case "location":
			loc, ok := location(s.Owner)
			if !ok {
				skip("secret "+s.Name, s.Owner)
				continue
			}
			s.Owner = loc
		case "component":
			c, ok := component(s.Owner)
			if !ok {
				skip("secret "+s.Name, s.Owner)
				continue
			}
			s.Owner = c
		}
		d.SimSecrets = append(d.SimSecrets, s)
	}
	for _, e := range k.SimEndpoints {
		c, ok := component(e.Component)
		if !ok {
			skip("endpoint "+e.Label, e.Component)
			continue
		}
		e.Component = c
		d.SimEndpoints = append(d.SimEndpoints, e)
	}
	out.Doc = d

	t := k.Telemetry
	one := func(what, role string, resolve func(string) (string, bool)) string {
		if role == "" {
			return ""
		}
		v, ok := resolve(role)
		if !ok {
			skip(what, role)
		}
		return v
	}
	many := func(what string, roles []string) []string {
		var vs []string
		for _, r := range roles {
			if v := one(what, r, component); v != "" {
				vs = append(vs, v)
			}
		}
		return vs
	}
	site := func(role string) (string, bool) {
		got, ok := pick(role)
		return got.Site, ok
	}
	out.Telemetry = kitTelemetry{
		Events: one("telemetry events", t.Events, component), Logs: one("telemetry logs", t.Logs, component),
		OutpostLogs: one("telemetry outpost logs", t.OutpostLogs, site), StandardMetrics: one("telemetry standard metrics", t.StandardMetrics, system),
	}
	b := breadth{Calls: many("breadth calls", t.Breadth.Calls), Inputs: many("breadth inputs", t.Breadth.Inputs),
		Logs: many("breadth logs", t.Breadth.Logs), RTT: many("breadth rtt", t.Breadth.RTT),
		HealedAlarm: one("breadth healed alarm", t.Breadth.HealedAlarm, component), KPI: out.Telemetry.StandardMetrics,
		StandardOf: map[string]string{}}
	for _, s := range p.Sites {
		for _, sys := range s.Systems {
			b.StandardOf[sys.Name] = sys.Standard
		}
	}
	out.Telemetry.Breadth = b
	if len(bad) > 0 {
		sort.Strings(bad)
		return Kit{}, fmt.Errorf("devseed: the %s kit: %v", p.Scenario, bad)
	}
	return out, nil
}

// kitImpairments maps each fault's component id to the impairment the
// simulator holds for it.
func (k Kit) impairments(compIDs map[string]string) (map[string]impair.Impairment, error) {
	return faultImpairments(k.Doc, compIDs)
}

// seedKitConfig seeds the kit's people and configuration, its rules and its
// property values: what holds with or without a collecting outpost.
func seedKitConfig(ctx context.Context, gw storage.Gateway, actorID string, k Kit, locIDs, compIDs map[string]string) error {
	if err := seedPeopleAndConfig(ctx, gw, actorID, k.Doc, locIDs); err != nil {
		return err
	}
	if err := seedPropertyValues(ctx, gw, actorID, k.Doc, compIDs); err != nil {
		return err
	}
	if err := seedCalcRules(ctx, gw, actorID, k.Doc); err != nil {
		return err
	}
	if err := seedEventRules(ctx, gw, actorID, k.Doc); err != nil {
		return err
	}
	return seedSubscriptions(ctx, gw, actorID, k.Doc)
}

// seedKitTelemetry lands the kit's worked telemetry, each block its own
// sentinel, so a re-run writes nothing. The outpost's self-logs need its
// outpost, and the RTT series an endpoint, so with no outpost neither lands.
func seedKitTelemetry(ctx context.Context, gw storage.Gateway, actorID string, k Kit, compIDs, sysIDs map[string]string, outpost string) error {
	t := k.Telemetry
	if id, ok := compIDs[t.Events]; ok {
		if err := seedEvents(ctx, gw, id); err != nil {
			return err
		}
	}
	if id, ok := compIDs[t.Logs]; ok {
		if err := seedLogs(ctx, gw, id); err != nil {
			return err
		}
	}
	if outpost != "" {
		if _, err := gw.GetOutpost(ctx, outpost, scope.Set{All: true}); err == nil {
			if err := seedOutpostLogs(ctx, gw, outpost); err != nil {
				return err
			}
		} else if !errors.Is(err, storage.ErrOutpostNotFound) {
			return err
		}
	}
	if t.StandardMetrics != "" {
		if err := seedStandardMetrics(ctx, gw, sysIDs, t.StandardMetrics); err != nil {
			return err
		}
	}
	if err := seedTelemetryBreadth(ctx, gw, actorID, compIDs, sysIDs, t.Breadth); err != nil {
		return err
	}
	return seedBreadthRTT(ctx, gw, compIDs, t.Breadth.RTT)
}

// KitFaulted names the components the scenario's kit impairs on purpose at
// the plan's size: what a lab's readiness counts as up once listed.
func KitFaulted(p *scenario.Plan) ([]string, error) {
	k, err := ShippedKit(p)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(k.Doc.Faults))
	for _, f := range k.Doc.Faults {
		out = append(out, f.Component)
	}
	return out, nil
}
