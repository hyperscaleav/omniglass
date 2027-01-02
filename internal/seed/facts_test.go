package seed

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/transport"
)

// TestSeedFactsGroundTruth pins the generated seed facts against what the
// embedded YAMLs actually ship: the property-type set the guides undercounted
// (the audit's finding), the transports with their built flags, and roles
// carrying effective (inheritance-resolved) permissions, not just declared.
func TestSeedFactsGroundTruth(t *testing.T) {
	raw, err := FactsJSON()
	if err != nil {
		t.Fatalf("FactsJSON: %v", err)
	}
	var doc struct {
		Roles []struct {
			ID        string   `json:"id"`
			Declared  []string `json:"declared"`
			Effective []string `json:"effective"`
		} `json:"roles"`
		PropertyTypes []struct {
			Name string `json:"name"`
		} `json:"property_types"`
		MetricTypes []struct {
			Name string `json:"name"`
		} `json:"metric_types"`
		Transports []struct {
			Name      string   `json:"name"`
			Built     bool     `json:"built"`
			Params    []string `json:"params"`
			ProbeKeys []string `json:"probe_keys"`
		} `json:"transports"`
		ComponentTypes []factsTypeNode `json:"component_types"`
		SystemTypes    []factsTypeNode `json:"system_types"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("facts JSON does not parse: %v", err)
	}

	props := map[string]bool{}
	for _, p := range doc.PropertyTypes {
		props[p.Name] = true
	}
	for _, want := range []string{"health", "video-input", "serial-number"} {
		if !props[want] {
			t.Errorf("property_types missing %q (the hand-written guides omitted it; the artifact must not)", want)
		}
	}
	// The numeric canon renders on its own lane (#587).
	metrics := map[string]bool{}
	for _, m := range doc.MetricTypes {
		metrics[m.Name] = true
	}
	for _, want := range []string{"icmp-rtt-avg", "tcp-connect-time"} {
		if !metrics[want] {
			t.Errorf("metric_types missing %q", want)
		}
	}
	// A probe's result is a state, so it renders on the property lane (#1592).
	for _, want := range []string{"icmp-reachable", "tcp-open"} {
		if !props[want] {
			t.Errorf("property_types missing %q (a probe's result is a state, not a number)", want)
		}
		if metrics[want] {
			t.Errorf("%q rendered under metric_types; a probe's result is a property", want)
		}
	}

	if len(doc.Roles) == 0 {
		t.Fatal("no roles in facts")
	}
	for _, r := range doc.Roles {
		if len(r.Effective) < len(r.Declared) {
			t.Errorf("role %s: effective (%d) smaller than declared (%d); inheritance not resolved", r.ID, len(r.Effective), len(r.Declared))
		}
	}

	builtICMP := false
	for _, tr := range doc.Transports {
		if tr.Name == "icmp" && tr.Built {
			builtICMP = true
		}
	}
	if !builtICMP {
		t.Error("transports: icmp missing or not built (the facts doc renders the code registry)")
	}
	// The collection page's probe table renders these (#1087): each dialed
	// transport carries its params and probe keys through, snmp included.
	probed := 0
	for _, tr := range doc.Transports {
		if len(tr.ProbeKeys) > 0 && len(tr.Params) > 0 {
			probed++
		}
		if tr.Name == "snmp" && !slices.Contains(tr.ProbeKeys, "snmp-response-time") {
			t.Errorf("transports: snmp probe keys = %v, want snmp-response-time (the probe table is generated from them)", tr.ProbeKeys)
		}
	}
	dialed := 0
	for _, tr := range transport.All() {
		if tr.Built && !tr.Push {
			dialed++
		}
	}
	if probed != dialed {
		t.Errorf("transports: %d carry probe facts, want the %d an outpost dials", probed, dialed)
	}

	// The two inheriting catalogs (#678). What the docs used to type out by
	// hand was the SHAPE, so that is what is checked: a child points at its
	// parent, and the blank facts a child leaves for its ancestor to supply
	// survive the render rather than being flattened into it. Flattening would
	// make the published tree teach the opposite of ADR-0095's walk.
	comps := indexTypeNodes(doc.ComponentTypes)
	if got := comps["ceiling-mic"].ParentID; got != "mic" {
		t.Errorf("component_types: ceiling-mic parent_id = %q, want %q", got, "mic")
	}
	// The OAVC tree (#802): mic sits under the audio-device category root.
	if got := comps["mic"].ParentID; got != "audio-device" {
		t.Errorf("component_types: mic parent_id = %q, want %q", got, "audio-device")
	}
	if comps["audio-device"].ParentID != "" {
		t.Errorf("component_types: audio-device parent_id = %q, want a root", comps["audio-device"].ParentID)
	}
	if comps["audio-device"].Stem == "" {
		t.Error("component_types: audio-device carries no stem; a root has no ancestor to inherit one from")
	}

	// The Service group (#3756): a slot names the kind of service it wants, or
	// the group for any of them. The generic service stays outside it, as the
	// other generics stay outside theirs, so a slot that wants a service of a
	// known kind never takes one that has none.
	for _, id := range []string{"ucc-service", "booking-service", "recording-service"} {
		if got := comps[id].ParentID; got != "service" {
			t.Errorf("component_types: %s parent_id = %q, want service", id, got)
		}
		if comps[id].Stem == "" {
			t.Errorf("component_types: %s carries no stem, so it would name its components after the group", id)
		}
	}
	for _, id := range []string{"service", "generic-service"} {
		if n, ok := comps[id]; !ok || n.ParentID != "" {
			t.Errorf("component_types: %s = %+v (there %v), want a root", id, n, ok)
		}
	}

	systems := indexTypeNodes(doc.SystemTypes)
	if got := systems["board"].ParentID; got != "collaboration" {
		t.Errorf("system_types: board parent_id = %q, want %q", got, "collaboration")
	}
	if systems["board"].Icon != "" {
		t.Errorf("system_types: board icon = %q, want empty; it inherits collaboration's and a render that flattened it would teach the wrong rule", systems["board"].Icon)
	}
	if systems["collaboration"].Icon == "" {
		t.Error("system_types: collaboration carries no icon of its own, which is the value board inherits")
	}
	if systems["av"].ParentID != "" {
		t.Errorf("system_types: av parent_id = %q, want the root", systems["av"].ParentID)
	}

	// A parent named before it is declared would render as an orphan, so the
	// tree the docs draw would silently lose a subtree.
	for _, set := range []struct {
		kind     string
		outposts []factsTypeNode
	}{{"component_types", doc.ComponentTypes}, {"system_types", doc.SystemTypes}} {
		seen := map[string]bool{}
		for _, n := range set.outposts {
			if n.ParentID != "" && !seen[n.ParentID] {
				t.Errorf("%s: %s names parent %q, which has not been declared yet", set.kind, n.ID, n.ParentID)
			}
			seen[n.ID] = true
		}
	}
}

func indexTypeNodes(outposts []factsTypeNode) map[string]factsTypeNode {
	out := make(map[string]factsTypeNode, len(outposts))
	for _, n := range outposts {
		out[n.ID] = n
	}
	return out
}

// TestSeedFactsMatchesCommitted is the drift gate: the committed
// docs/src/generated/seed.json must equal a fresh in-process render of the
// embedded YAMLs, or a seed change shipped without make gen. No database.
func TestSeedFactsMatchesCommitted(t *testing.T) {
	fresh, err := FactsJSON()
	if err != nil {
		t.Fatalf("FactsJSON: %v", err)
	}
	committed, err := os.ReadFile("../../docs/src/generated/seed.json")
	if err != nil {
		t.Fatalf("read committed seed.json (run make gen and commit it): %v", err)
	}
	if string(committed) != string(fresh) {
		t.Error("docs/src/generated/seed.json drifted from the embedded seed YAMLs: run make gen and commit the result")
	}
}

// TestSeedFactsSeverityAndRules pins the severity catalog and the official
// event rules into the facts artifact (#921), so the alarms page and the rules
// guide render the shipped levels and rules instead of restating them: each
// level with the health effect it declares.
func TestSeedFactsSeverityAndRules(t *testing.T) {
	raw, err := FactsJSON()
	if err != nil {
		t.Fatalf("FactsJSON: %v", err)
	}
	var doc struct {
		SeverityLevels []factsSeverityLevel `json:"severity_levels"`
		EventRules     []factsEventRule     `json:"event_rules"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("facts JSON does not parse: %v", err)
	}
	got := map[string]factsSeverityLevel{}
	for _, l := range doc.SeverityLevels {
		got[l.Name] = l
	}
	if len(got) != 5 || got["high"].Rank != 40 || got["high"].HealthEffect != "outage" || got["average"].HealthEffect != "degraded" || got["info"].HealthEffect != "none" || got["disaster"].Color != "darkred" {
		t.Errorf("severity_levels = %+v, want the five shipped levels with each level's declared health effect", doc.SeverityLevels)
	}
	var names []string
	rules := map[string]factsEventRule{}
	for _, r := range doc.EventRules {
		names = append(names, r.Name)
		rules[r.Name] = r
	}
	want := []string{"reachability-lost", "port-link-down", "outlet-off", "light-source-worn", "filter-due", "battery-low", "storage-full", "recorder-failed", "lamp-out", "agent-stale", "ingest-lag-high", "outpost-silent", "not-heard", "not-listed-by-service", "outpost-upgrade-required", "outpost-version-differs", "rule-sweep-stalled", "worklist-stale", "disk-nearly-full", "retention-behind",
		"process-heap-growing", "process-goroutines-growing", "db-size-growing", "queue-forecast-high", "queue-saturating"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("event_rules = %v, want the official rules %v in file order", names, want)
	}
	for _, w := range []factsEventRule{
		{Name: "reachability-lost", SampleKey: "endpoint-reachable", Fire: `value == "down"`, Clear: `value == "up"`, FireSustain: "15s", Severity: "high"},
		{Name: "ingest-lag-high", SampleKey: "ingest-lag-max", Fire: "value > 30", Clear: "value <= 30", FireSustain: "2m", Severity: "warning"},
		// An outpost three 30 s heartbeats quiet fires at once: the age already
		// is the sustain (#1707).
		{Name: "outpost-silent", SampleKey: "checkin-age", Fire: "value > 90", Clear: "value <= 90", Severity: "high"},
		// The age is in the service's own promised intervals, so it needs no
		// sustain either (#3633).
		{Name: "not-heard", SampleKey: "heard-age-ratio", Fire: "value > 1", Clear: "value <= 1", Severity: "high"},
		// A service that stopped listing a record raises a warning on the
		// component the record is about (#3633).
		{Name: "not-listed-by-service", SampleKey: "listed-by-service", Fire: `value == "missing"`, Clear: `value == "live" || value == "ended"`, Severity: "warning"},
		{Name: "outpost-upgrade-required", SampleKey: "release-skew", Fire: "value >= 2", Clear: "value < 2", Severity: "high"},
		{Name: "outpost-version-differs", SampleKey: "release-skew", Fire: "value == 1", Clear: "value != 1", Severity: "warning"},
		// Every worklist pull refused for a sustained stretch, so the outpost
		// runs its last worklist (#1868).
		{Name: "worklist-stale", SampleKey: "worklist-pull-loss-ratio", Fire: "value == 1", Clear: "value < 1", FireSustain: "2m", Severity: "warning"},
		// The data directory's disk past 90 percent used, cleared below 85 so
		// a disk hovering at the line does not flap (#1707).
		{Name: "disk-nearly-full", SampleKey: "data-dir-disk-used-ratio", Fire: "value > 0.9", Clear: "value <= 0.85", FireSustain: "2m", Severity: "warning"},
		// A server's event rule sweep stalled past several sweep periods
		// (#1986); no sustain, the age is already a stretch of time.
		{Name: "rule-sweep-stalled", SampleKey: "rule-sweep-age", Fire: "value > 30", Clear: "value <= 30", Severity: "high"},
		// The retention pass's lane behind past its catch-up passes (#1629).
		{Name: "retention-behind", SampleKey: "retention-behind", Fire: "value == 1", Clear: "value == 0", FireSustain: "5m", Severity: "warning"},
		// A process's heap or goroutines, or the database, growing steadily
		// across a window (#1985); the database's rule ships disabled, since
		// a fleet onboarded in its first week grows it as bloat would.
		{Name: "process-heap-growing", SampleKey: "process-heap-size", SampleWindow: "6h", Fire: "age >= 86400 && span(window) >= 18000 && growth(window) > 0.25",
			Clear: "growth(window) <= 0.1", FireSustain: "1h", Severity: "average"},
		{Name: "process-goroutines-growing", SampleKey: "process-goroutine-count", SampleWindow: "6h", Fire: "age >= 86400 && span(window) >= 18000 && growth(window) > 0.25",
			Clear: "growth(window) <= 0.1", FireSustain: "1h", Severity: "average"},
		{Name: "db-size-growing", SampleKey: "db-size", SampleWindow: "24h", Fire: "age >= 604800 && span(window) >= 72000 && growth(window) > 0.25",
			Clear: "growth(window) <= 0.1", FireSustain: "6h", Severity: "average", Disabled: true},
	} {
		w.FireEventType, w.ClearEventType = "rule-fired", "rule-cleared"
		r := rules[w.Name]
		if r.Label == "" || r.Description == "" {
			t.Errorf("event rule %s has no label or description: %+v", w.Name, r)
		}
		r.Label, r.Description = "", ""
		if r != w {
			t.Errorf("event rule %s = %+v, want %+v", w.Name, r, w)
		}
	}
}

// TestTheFactsListTheShippedSystemRules pins the shipped system rules in the
// seed facts (#3656), so the standards page renders them from the seed and
// never restates them.
func TestTheFactsListTheShippedSystemRules(t *testing.T) {
	raw, err := FactsJSON()
	if err != nil {
		t.Fatalf("FactsJSON: %v", err)
	}
	var doc struct {
		SystemEventRules []factsSystemEventRule `json:"system_event_rules"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("facts JSON does not parse: %v", err)
	}
	want := []factsSystemEventRule{
		{Name: "component-outage", Label: "Component outage", Fire: `any(slots, .satisfying < .quorum && any(.members, .product_kind != "service" && .alarm_effect == "outage")) || any(unslotted, .product_kind != "service" && .alarm_effect == "outage")`, Severity: "high", FireEventType: "rule-fired", ClearEventType: "rule-cleared"},
		{Name: "component-degraded", Label: "Component degraded", Fire: `any(slots, .healthy < .quorum && any(.members, .product_kind != "service" && .alarm_effect == "degraded")) || any(unslotted, .product_kind != "service" && .alarm_effect == "degraded")`, Severity: "average", FireEventType: "rule-fired", ClearEventType: "rule-cleared"},
		{Name: "service-outage", Label: "Service outage", Fire: `any(slots, .satisfying < .quorum && any(.members, .product_kind == "service" && .alarm_effect == "outage")) || any(unslotted, .product_kind == "service" && .alarm_effect == "outage")`, Severity: "average", FireEventType: "rule-fired", ClearEventType: "rule-cleared"},
		{Name: "not-listed-by-needed-service", Label: "Not listed by a service it needs", Fire: `any(slots, .satisfying < .quorum && any(.members, .presence == "missing"))`,
			Clear: `!any(slots, .satisfying < .quorum && any(.members, .presence == "missing" || .presence == "unknown"))`, Severity: "average", FireEventType: "rule-fired", ClearEventType: "rule-cleared"},
		{Name: "system-incomplete", Label: "System incomplete", Fire: `any(slots, len(.members) < .quorum)`, Severity: "warning", FireEventType: "rule-fired", ClearEventType: "rule-cleared"},
	}
	if len(doc.SystemEventRules) != len(want) {
		t.Fatalf("system_event_rules = %+v, want the %d shipped rules", doc.SystemEventRules, len(want))
	}
	for i, w := range want {
		g := doc.SystemEventRules[i]
		g.Description = ""
		if g != w {
			t.Errorf("system_event_rules[%d] = %+v, want %+v", i, g, w)
		}
	}
}
