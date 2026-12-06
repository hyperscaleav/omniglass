package devseed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/sim/impair"
)

// A scene (#2932, ADR-2863, #2314's model) is content layered onto a
// scenario's world: the world is the rooms and what fills them, a scene what
// happens in them. The training scene carries the people, the configuration,
// the rules, the faults worth finding, the method zoo and the worked telemetry
// the dev fleet carried. Each is declared under internal/lab/scenario/scenes
// in the dev fixture's own vocabulary, naming the scenario it layers onto,
// every reference to the world a scenario.Role. ResolveScene turns it into a
// fixture document whose keys are the plan's own names, and SeedPlan seeds it
// through the dev fleet's own seeding functions.

// sceneDoc is a scene as written: the scenario it layers onto, the sections
// of a fixture document that reference no row but through a role, and the
// telemetry.
type sceneDoc struct {
	Scenario          string            `yaml:"scenario"`
	Label             string            `yaml:"label"`
	Description       string            `yaml:"description"`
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
	Telemetry         SceneTelemetry    `yaml:"telemetry"`
}

// SceneTelemetry is the worked telemetry a scene lands, each owner a role: the
// call events on a video bar, the device logs on a display, the site whose
// outpost narrates itself, the system whose KPI tiles carry a day of samples,
// and the breadth across the fleet (seedTelemetryBreadth).
type SceneTelemetry struct {
	Events          string `yaml:"events"`
	Logs            string `yaml:"logs"`
	OutpostLogs     string `yaml:"outpost_logs"`
	StandardMetrics string `yaml:"standard_metrics"`
	// MemberSeries are the series a room's members would have reported, landed
	// as their outpost would have only when no outpost runs (#2934).
	MemberSeries []MemberSeries `yaml:"member_series"`
	Breadth      struct {
		Calls       []string `yaml:"calls"`
		Inputs      []string `yaml:"inputs"`
		Logs        []string `yaml:"logs"`
		RTT         []string `yaml:"rtt"`
		HealedAlarm string   `yaml:"healed_alarm"`
	} `yaml:"breadth"`
}

// MemberSeries is one worked series a member reports (#2934): its key, the
// endpoint the outpost's task would have run against (named for its
// transport) and the source it names, a sample every Every, Values oldest first,
// the newest a moment before the seed. With no outpost running, it is what an
// outpost would have collected, so the member's metrics chart it and the room
// rules that read the key carry its newest up to the room.
type MemberSeries struct {
	Component string    `yaml:"component"`
	Key       string    `yaml:"key"`
	Endpoint  string    `yaml:"endpoint"`
	Source    string    `yaml:"source"`
	Every     string    `yaml:"every"`
	Values    []float64 `yaml:"values"`
}

// Scene is a scene resolved against a plan: a fixture document keyed by the
// plan's names (a location's, a system's, a component's), its telemetry's
// owners by the same names, and every item the plan does not place, skipped.
type Scene struct {
	Doc       Doc
	Telemetry sceneTelemetry
	// Skipped names each item whose role the plan does not place, with the
	// role: a size too small for the room it names.
	Skipped []string
}

// sceneTelemetry is SceneTelemetry resolved: owners by plan name, "" for none.
type sceneTelemetry struct {
	Events, Logs, OutpostLogs, StandardMetrics string
	// MemberSeries are the members' worked series, each component by name.
	MemberSeries []MemberSeries
	Breadth      breadth
}

// parseScene reads a scene's YAML, refusing a field it does not know.
func parseScene(data []byte) (sceneDoc, error) {
	var k sceneDoc
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&k); err != nil && !errors.Is(err, io.EOF) {
		return sceneDoc{}, fmt.Errorf("devseed: parse the scene: %w", err)
	}
	return k, nil
}

// shippedSceneDoc reads the shipped scene of that name, refusing one that
// layers onto another scenario than the plan's.
func shippedSceneDoc(name, plannedScenario string) (sceneDoc, error) {
	data, err := scenario.ShippedScene(name)
	if err != nil {
		return sceneDoc{}, err
	}
	k, err := parseScene(data)
	if err != nil {
		return sceneDoc{}, fmt.Errorf("devseed: scene %s: %w", name, err)
	}
	if k.Scenario != plannedScenario {
		return sceneDoc{}, fmt.Errorf("devseed: the %s scene layers onto the %s scenario, not %s", name, k.Scenario, plannedScenario)
	}
	return k, nil
}

// ShippedScene is the shipped scene of that name resolved against p.
func ShippedScene(name string, p *scenario.Plan) (Scene, error) {
	k, err := shippedSceneDoc(name, p.Scenario)
	if err != nil {
		return Scene{}, err
	}
	return ResolveScene(k, p)
}

// ScenePlantedFaults is every endpoint the scene breaks on purpose at the
// plan's size, by its label: what the lab's readiness does not wait for.
func ScenePlantedFaults(name string, p *scenario.Plan) ([]PlantedFault, error) {
	k, err := ShippedScene(name, p)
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

// ResolveScene resolves a scene's roles against a plan. A malformed role is an
// error; a role the plan does not place skips its item, named in Skipped. Pure.
func ResolveScene(k sceneDoc, p *scenario.Plan) (Scene, error) {
	var bad []string
	out := Scene{}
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
	out.Telemetry = sceneTelemetry{
		Events: one("telemetry events", t.Events, component), Logs: one("telemetry logs", t.Logs, component),
		OutpostLogs: one("telemetry outpost logs", t.OutpostLogs, site), StandardMetrics: one("telemetry standard metrics", t.StandardMetrics, system),
	}
	for _, ms := range t.MemberSeries {
		if _, err := time.ParseDuration(ms.Every); err != nil || len(ms.Values) == 0 || ms.Key == "" || ms.Endpoint == "" {
			bad = append(bad, fmt.Sprintf("member series %s on %q needs a key, an endpoint, values and an every (a duration)", ms.Key, ms.Component))
			continue
		}
		if c := one("member series "+ms.Key, ms.Component, component); c != "" {
			ms.Component = c
			out.Telemetry.MemberSeries = append(out.Telemetry.MemberSeries, ms)
		}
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
		return Scene{}, fmt.Errorf("devseed: the %s scene: %v", p.Scenario, bad)
	}
	return out, nil
}

// impairments maps each fault's component id to the impairment the
// simulator holds for it.
func (k Scene) impairments(compIDs map[string]string) (map[string]impair.Impairment, error) {
	return faultImpairments(k.Doc, compIDs)
}

// seedSceneConfig seeds the scene's people and configuration and its
// property values: what holds with or without a collecting outpost.
func seedSceneConfig(ctx context.Context, gw storage.Gateway, actorID string, k Scene, locIDs, compIDs map[string]string) error {
	if err := seedPeopleAndConfig(ctx, gw, actorID, k.Doc, locIDs); err != nil {
		return err
	}
	if err := seedPropertyValues(ctx, gw, actorID, k.Doc, compIDs); err != nil {
		return err
	}
	return seedSubscriptions(ctx, gw, actorID, k.Doc)
}

// seedSceneRules seeds the scene's calc and event rules and binds each where
// it fits, after every endpoint: a rule on a key only some transports' probes
// land fits only the products whose components have an endpoint on such a
// transport (#3257), so binding before the endpoints would bind nothing on a
// first seed and bind them on the next.
func seedSceneRules(ctx context.Context, gw storage.Gateway, actorID string, k Scene) error {
	if err := seedCalcRules(ctx, gw, actorID, k.Doc); err != nil {
		return err
	}
	return seedEventRules(ctx, gw, actorID, k.Doc)
}

// seedSceneTelemetry lands the scene's worked telemetry, each block its own
// sentinel, so a re-run writes nothing. The outpost's self-logs need its
// outpost, and the RTT series an endpoint, so with no outpost neither lands.
func seedSceneTelemetry(ctx context.Context, gw storage.Gateway, actorID string, k Scene, compIDs, sysIDs map[string]string, outpost string) error {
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

// SceneFaulted names the components the scene impairs on purpose at
// the plan's size: what a lab's readiness counts as up once listed. A
// component whose faults are all inside it (#3175) answers on every protocol,
// so the lab waits on it like any other and it is not listed.
func SceneFaulted(name string, p *scenario.Plan) ([]string, error) {
	k, err := ShippedScene(name, p)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(k.Doc.Faults))
	for _, f := range k.Doc.Faults {
		if f.Impairment.Impairment().Link() == (impair.Link{}) {
			continue
		}
		out = append(out, f.Component)
	}
	return out, nil
}

// SceneFact is one item of a scene as the lab guide lists it: what it is,
// the role it is declared at, and what the role resolves to at the learner's
// size ("" for an item that names no place).
type SceneFact struct {
	Section string `json:"section"`
	Item    string `json:"item"`
	Role    string `json:"role,omitempty"`
	At      string `json:"at,omitempty"`
}

// SceneFacts is one scene's items at SceneFactsSystems.
type SceneFacts struct {
	Name     string      `json:"name"`
	Label    string      `json:"label"`
	Scenario string      `json:"scenario"`
	Items    []SceneFact `json:"items"`
}

// ScenesFacts are every shipped scene's items, for the lab guide's generated
// tables (#2932).
type ScenesFacts struct {
	Systems int          `json:"systems"`
	Scenes  []SceneFacts `json:"scenes"`
}

// SceneFactsSystems is the size the lab guide's scene tables resolve at: the
// learner's lab.
const SceneFactsSystems = 20

// BuildScenesFacts lists every shipped scene's items, in name order.
func BuildScenesFacts() (ScenesFacts, error) {
	out := ScenesFacts{Systems: SceneFactsSystems}
	for _, name := range scenario.SceneNames() {
		f, err := BuildSceneFacts(name)
		if err != nil {
			return ScenesFacts{}, err
		}
		out.Scenes = append(out.Scenes, f)
	}
	return out, nil
}

// BuildSceneFacts lists a scene's items, each at the role it is declared at
// and what that resolves to on its scenario at SceneFactsSystems.
func BuildSceneFacts(name string) (SceneFacts, error) {
	raw, err := scenario.ShippedScene(name)
	if err != nil {
		return SceneFacts{}, err
	}
	k, err := parseScene(raw)
	if err != nil {
		return SceneFacts{}, err
	}
	p, err := scenarioPlan(k.Scenario, SceneFactsSystems)
	if err != nil {
		return SceneFacts{}, fmt.Errorf("devseed: scene %s: %w", name, err)
	}
	at := func(role string, comp bool) string {
		r, err := scenario.ParseRole(role)
		if err != nil {
			return ""
		}
		got, ok := p.Pick(r)
		switch {
		case !ok:
			return "(not placed at this size)"
		case comp:
			return got.Component
		case got.System != "":
			return got.System + " (" + got.Room + ")"
		case got.Building != "":
			return got.Building
		}
		return got.Site
	}
	out := SceneFacts{Name: name, Label: k.Label, Scenario: k.Scenario}
	add := func(section, item, role string, comp bool) {
		f := SceneFact{Section: section, Item: item, Role: role}
		if role != "" {
			f.At = at(role, comp)
		}
		out.Items = append(out.Items, f)
	}
	for _, u := range k.Users {
		for _, g := range u.Grants {
			role := ""
			if g.ScopeKind != "all" {
				role = g.ScopeRef
			}
			add("people", strings.TrimSpace(fmt.Sprintf("%s: %s, %s %s", u.Username, g.Role, g.ScopeKind, g.ScopeOp)), role, false)
		}
	}
	for _, v := range k.Variables {
		add("config", "variable "+v.Name, "", false)
	}
	for _, tg := range k.Tags {
		add("config", "tag "+tg.Name, "", false)
	}
	for _, b := range k.TagBindings {
		add("config", fmt.Sprintf("tag %s = %s", b.Key, b.Value), b.Location, false)
	}
	for _, f := range k.Files {
		add("config", "file "+f.Name, "", false)
	}
	for _, pp := range k.ProductProperties {
		add("config", fmt.Sprintf("contract line %s on %s", pp.Property, pp.Product), "", false)
	}
	for _, pv := range k.PropertyValues {
		add("config", fmt.Sprintf("property %s = %v", pv.Property, pv.Value), pv.Component, true)
	}
	for _, c := range k.CalcRules {
		add("rules", "calc rule "+c.Name, "", false)
	}
	for _, r := range k.EventRules {
		add("rules", "event rule "+r.Name, "", false)
	}
	for _, s := range k.Subscriptions {
		add("rules", fmt.Sprintf("subscription %s for %s", s.Name, s.User), "", false)
	}
	for _, f := range k.Faults {
		add("faults", f.Why, f.Component, true)
	}
	for _, s := range k.SimSecrets {
		tier := s.OwnerKind
		if tier == "" {
			tier = "platform"
		}
		add("secrets", fmt.Sprintf("%s (%s)", s.Name, tier), s.Owner, s.OwnerKind == "component")
	}
	for _, e := range k.SimEndpoints {
		what := e.Driver
		if what == "" {
			what = e.Transport
		}
		section := "method zoo"
		if e.PlantedFault != "" {
			section = "planted faults"
		}
		add(section, fmt.Sprintf("%s (%s)", e.Label, what), e.Component, true)
	}
	t := k.Telemetry
	add("telemetry", "call events", t.Events, true)
	add("telemetry", "device logs", t.Logs, true)
	add("telemetry", "outpost self-logs", t.OutpostLogs, false)
	for _, r := range t.Breadth.Calls {
		add("telemetry", "a day of calls", r, true)
	}
	for _, r := range t.Breadth.Inputs {
		add("telemetry", "an input change", r, true)
	}
	for _, r := range t.Breadth.Logs {
		add("telemetry", "link and clock logs", r, true)
	}
	for _, r := range t.Breadth.RTT {
		add("telemetry", "an RTT series", r, true)
	}
	add("telemetry", "a healed alarm", t.Breadth.HealedAlarm, true)
	for _, ms := range t.MemberSeries {
		add("telemetry", fmt.Sprintf("a %s series, with no outpost", ms.Key), ms.Component, true)
	}
	return out, nil
}

// scenarioPlan is the shipped scenario of that name resolved at systems.
func scenarioPlan(name string, systems int) (*scenario.Plan, error) {
	m, err := scenario.Shipped(name)
	if err != nil {
		return nil, err
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		return nil, err
	}
	return scenario.Resolve(m, cat, systems)
}

// sceneFactsPlan is the plan of the scenario a shipped scene layers onto, at
// SceneFactsSystems: the learner's world, where the docs read a scene.
func sceneFactsPlan(name string) (*scenario.Plan, error) {
	raw, err := scenario.ShippedScene(name)
	if err != nil {
		return nil, err
	}
	k, err := parseScene(raw)
	if err != nil {
		return nil, err
	}
	return scenarioPlan(k.Scenario, SceneFactsSystems)
}

// SceneFactsJSON is BuildScenesFacts rendered as the committed file.
func SceneFactsJSON() ([]byte, error) {
	f, err := BuildScenesFacts()
	if err != nil {
		return nil, err
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}
