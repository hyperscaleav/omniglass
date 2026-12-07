// Package devseed installs the simulated world (ADR-2863) for a dev environment:
// a scenario's plan (SeedPlan) and the scene layered onto it (people, grants,
// config, rules, faults, worked telemetry), applied by a lab's first run through
// the trusted direct-DB lane. It is idempotent: rows that already exist are left
// untouched, so it runs safely on every start.
//
// It is deliberately separate from the boot seed (internal/seed), which installs
// ship-with reference data on every server start in every environment. These are
// operator rows, not reference data, and they must NEVER run in production. The
// grants and locations here reference boot-seed reference data (roles, location
// types) by foreign key, so the boot seed must run first.
package devseed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Doc is the example data a scene resolves to: the people, config, rules and
// faults the seed lands on a world.
type Doc struct {
	Users             []User            `yaml:"users"`
	Variables         []Variable        `yaml:"variables"`
	Tags              []Tag             `yaml:"tags"`
	TagBindings       []TagBinding      `yaml:"tag_bindings"`
	Files             []File            `yaml:"files"`
	ProductProperties []ProductProperty `yaml:"product_properties"`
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
		// Looked up first, so a re-seed writes nothing.
		if _, err := gw.GetCalcRule(ctx, c.OwnerKind, c.Name); err == nil {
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
			Inputs: inputs, Reduce: rules.CalcReduce{Expr: c.Reduce}, OutputKey: c.Output.Name, ComponentRead: all,
		}, all)
		if err != nil && !errors.Is(err, storage.ErrCalcRuleExists) {
			return fmt.Errorf("devseed: create calc rule %q: %w", c.Name, err)
		}
		if err := bindCalcRuleWhereItFits(ctx, gw, actorID, c.OwnerKind, c.Name); err != nil {
			return fmt.Errorf("devseed: bind calc rule %q: %w", c.Name, err)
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
			storage.MetricSampleWrite{OwnerKind: "system", OwnerID: sysID, Key: "room-temperature", Value: temps[i], Source: "training-scene", TS: ts},
			storage.MetricSampleWrite{OwnerKind: "system", OwnerID: sysID, Key: "occupancy-count", Value: occ[i], Source: "training-scene", TS: ts},
		)
	}
	// The room's sensors are an outside producer: the push lane's writer.
	if err := gw.InsertMetricSamples(ctx, storage.PushWriter(), writes); err != nil {
		return fmt.Errorf("devseed: write KPI samples: %w", err)
	}
	return nil
}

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
	existing, err := gw.ListComponentLogs(ctx, componentID, storage.HistoryRange{}, 1, storage.LogFilter{})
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
	existing, err := gw.ListOutpostLogs(ctx, outpost, storage.HistoryRange{}, 1)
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
	existing, err := gw.ListComponentEvents(ctx, componentID, storage.HistoryRange{}, 1, storage.EventFilter{})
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
			series = append(series, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: id, Key: "icmp-rtt-avg", Instance: ep, Value: 4.5 + float64(i) + 0.3*float64(j%3), Source: "training-scene", TS: ts})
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
	existing, err := gw.ListComponentEvents(ctx, first, storage.HistoryRange{}, 200, storage.EventFilter{})
	if err != nil {
		return fmt.Errorf("devseed: check breadth events: %w", err)
	}
	for _, e := range existing {
		if e.Source == "training-scene" || e.Source == "devseed-breadth" {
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
			storage.EventWrite{OwnerKind: "component", OwnerID: id, Key: "call-started", Message: "call started", Source: "training-scene", TS: base},
			storage.EventWrite{OwnerKind: "component", OwnerID: id, Key: "call-ended", Message: fmt.Sprintf("call ended after %d minutes", 24+7*i), Source: "training-scene", TS: base.Add(time.Duration(24+7*i) * time.Minute)},
		)
	}
	// Input changes and a firmware update on displays.
	for i, key := range b.Inputs {
		id, ok := compIDs[key]
		if !ok {
			continue
		}
		events = append(events, storage.EventWrite{OwnerKind: "component", OwnerID: id, Key: "input-changed", Message: "HDMI 2 to HDMI 1", Source: "training-scene", TS: now.Add(-time.Duration(5+i) * time.Hour)})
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
				storage.MetricSampleWrite{OwnerKind: "system", OwnerID: id, Key: "room-temperature", Value: 21.0 + float64(i%5)*0.4 + 0.5*float64(j%2), Source: "training-scene", TS: ts},
				storage.MetricSampleWrite{OwnerKind: "system", OwnerID: id, Key: "occupancy-count", Value: float64((i + j) % 7), Source: "training-scene", TS: ts},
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

// sortStrings is sort.Strings without dragging the import to one call site.
func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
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
