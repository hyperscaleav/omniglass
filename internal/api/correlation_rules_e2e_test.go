package api_test

import (
	"encoding/json"
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// correlationWire is the read that says why an alarm is grouped, or is not.
type correlationWire struct {
	Caused    bool                 `json:"caused"`
	Cause     *causeWire           `json:"cause"`
	RootAlarm *struct{ ID string } `json:"root_alarm"`
	Rules     []struct {
		Rule         string         `json:"rule"`
		Failed       string         `json:"failed"`
		AlarmID      string         `json:"alarm_id"`
		Relationship *causeEdgeWire `json:"relationship"`
	} `json:"rules"`
}

type causeEdgeWire struct{ ID, Name, Protocol, Port string }

type causeWire struct {
	Component    string         `json:"component"`
	ComponentID  string         `json:"component_id"`
	AlarmID      string         `json:"alarm_id"`
	Rule         string         `json:"rule"`
	Relationship *causeEdgeWire `json:"relationship"`
}

func (f *dependencyE2E) correlation(tok, comp, alarm string) (correlationWire, string) {
	f.t.Helper()
	raw := f.c.do(tok, http.MethodGet, "/components/"+comp+"/alarms/"+alarm+":correlation", nil, http.StatusOK)
	var w correlationWire
	if err := json.Unmarshal(raw, &w); err != nil {
		f.t.Fatal(err)
	}
	return w, string(raw)
}

// The API answers "why was this grouped?" and "why was this not grouped?", and
// a reader who may not open the other component learns its name from a cause and
// nothing at all from a rule that did not fit (ADR-3869, ADR-3633).
func TestAnAlarmSaysWhyItIsGroupedOrNotOverHTTP(t *testing.T) {
	t.Parallel()
	f := newDependencyE2E(t)
	codecOnly := userWithGrants(t, f.ctx, f.dsn, "codec-viewer",
		[]grant{{role: "viewer", scopeKind: "component", scopeID: f.ids["codec-1"]}})
	f.c.do(f.owner, http.MethodPost, "/relationships", connectBody("power-cord", "pdu-1", "3", "codec-1"), http.StatusCreated)
	child := f.stopAnswering("codec-1", "codec unreachable")

	alone, _ := f.correlation(f.owner, "codec-1", child)
	said := map[string]string{}
	for _, r := range alone.Rules {
		said[r.Rule] = r.Failed
		if r.Rule == "upstream-power-lost" && (r.Relationship == nil || r.Relationship.Name != "pdu-1" || r.Relationship.Protocol != "ac_power" || r.Relationship.Port != "3") {
			t.Errorf("upstream-power-lost looked along %+v, want ac_power from pdu-1's 3", r.Relationship)
		}
	}
	if want := map[string]string{"connected-component-down": "event", "upstream-power-lost": "related_event", "upstream-down": "related_event", "upstream-network-lost": "relationship", "host-down": "relationship", "switch-port-down": "relationship", "source-down": "event"}; alone.Caused || alone.Cause != nil || !maps.Equal(said, want) {
		t.Errorf("an alarm that stands alone says %+v, want %v", alone, want)
	}
	hidden := func(raw string, names bool) {
		t.Helper()
		if strings.Contains(raw, f.ids["pdu-1"]) || strings.Contains(raw, "ac_power") || names && (strings.Contains(raw, "upstream-power-lost") || strings.Contains(raw, "upstream-down")) || !names && strings.Contains(raw, "pdu-1") {
			t.Errorf("a reader who may not open pdu-1 is told: %s", raw)
		}
	}
	scoped, raw := f.correlation(codecOnly, "codec-1", child)
	hidden(raw, false)
	for _, r := range scoped.Rules {
		if r.Rule == "upstream-power-lost" && r.Failed != "relationship" {
			t.Errorf("to a reader of the codec alone upstream-power-lost failed on %q, want relationship", r.Failed)
		}
	}

	root := f.stopAnswering("pdu-1", "secret pdu message")
	got, _ := f.correlation(f.owner, "codec-1", child)
	if !got.Caused || got.RootAlarm == nil || got.RootAlarm.ID != root || len(got.Rules) != 0 || got.Cause == nil ||
		got.Cause.AlarmID != root || got.Cause.Component != "pdu-1" || got.Cause.Rule != "upstream-down" ||
		got.Cause.Relationship == nil || *got.Cause.Relationship != (causeEdgeWire{f.ids["pdu-1"], "pdu-1", "ac_power", "3"}) {
		t.Errorf("a grouped alarm says %+v cause %+v, want pdu-1's alarm by upstream-down over ac_power from 3", got, got.Cause)
	}
	scoped, raw = f.correlation(codecOnly, "codec-1", child)
	hidden(raw, true)
	if !scoped.Caused || scoped.Cause == nil || scoped.Cause.Component != "pdu-1" || scoped.Cause.Rule != "" ||
		scoped.Cause.AlarmID != "" || scoped.Cause.ComponentID != "" || scoped.Cause.Relationship != nil {
		t.Errorf("a reader of the codec alone is told the cause %+v, want pdu-1 by name alone", scoped.Cause)
	}
	hidden(string(f.c.do(codecOnly, http.MethodGet, "/components/codec-1/alarms", nil, http.StatusOK)), true)
	hidden(string(f.c.do(codecOnly, http.MethodGet, "/alarms", nil, http.StatusOK)), true)

	f.c.do(codecOnly, http.MethodGet, "/components/pdu-1/alarms/"+root+":correlation", nil, http.StatusNotFound)
	f.c.do(f.owner, http.MethodGet, "/components/codec-1/alarms/"+root+":correlation", nil, http.StatusNotFound)
	f.c.do(f.owner, http.MethodGet, "/components/codec-1/alarms/nonsense:correlation", nil, http.StatusNotFound)
}

// A correlation rule is written like any other rule, on an all-scope grant. A
// key nothing reads yet is refused by name, and a shipped rule takes its switch
// alone.
func TestCorrelationRulesOverHTTP(t *testing.T) {
	t.Parallel()
	f := newDependencyE2E(t)
	viewer := userWithGrants(t, f.ctx, f.dsn, "viewer-1", []grant{{role: "viewer", scopeKind: "all"}})
	body := func(change map[string]any) map[string]any {
		b := map[string]any{"name": "not-a-shipped-rule", "event": []any{map[string]any{"sample_key": "signal-state"}},
			"related_event": []any{map[string]any{"sample_key": "endpoint-reachable", "alarm_effect": "outage"}},
			"relationship":  map[string]any{"side": "upstream", "protocols": []string{"network"}}, "time_limit": "10m", "type": "caused_by"}
		maps.Copy(b, change)
		return b
	}
	const rules = "/correlation-rules"
	for name, c := range map[string]struct {
		change map[string]any
		says   string
	}{
		"when":             {map[string]any{"when": "related.up"}, "when: "},
		"a port unnamed":   {map[string]any{"when": `related_event.value["link-state"] == "down"`}, "name one"},
		"on at once":       {map[string]any{"enabled": true}, "a new rule starts off"},
		"event_type":       {map[string]any{"event": []any{map[string]any{"event_type": "rule-fired"}}}, "Use type related_to"},
		"caused":           {map[string]any{"related_event": []any{map[string]any{"sample_key": "endpoint-reachable", "caused": true}}}, "caused is read with side downstream alone"},
		"downstream":       {map[string]any{"relationship": map[string]any{"side": "downstream", "protocols": []string{"network"}}}, "related_event 1: side downstream needs caused true"},
		"an empty side":    {map[string]any{"event": []any{}}, `"location":"body.event"`},
		"an old shape":     {map[string]any{"event": map[string]any{"sample_key": "signal-state"}}, `"location":"body.event"`},
		"an old same_port": {map[string]any{"relationship": map[string]any{"side": "upstream", "protocols": []string{"network"}, "same_port": true}}, `"location":"body.relationship.same_port"`},
		"listed twice":     {map[string]any{"event": []any{map[string]any{"sample_key": "signal-state"}, map[string]any{"sample_key": "signal-state"}}}, "event 2: the same event as event 1"},
		"same system":      {map[string]any{"relationship": map[string]any{"side": "same_system"}}, "related_to"},
		"another type":     {map[string]any{"type": "prevents"}, `type: \"prevents\" is not a type`},
		"the old cause":    {map[string]any{"cause": true}, `"location":"body.cause"`},
		"an old protocol":  {map[string]any{"relationship": map[string]any{"side": "upstream", "protocols": []string{"path"}}}, "is not one a connection carries"},
		"a bad limit":      {map[string]any{"time_limit": "soon"}, "is not a duration"},
		"an unknown key":   {map[string]any{"explains": []string{"x"}}, "unexpected property"},
	} {
		if raw := f.c.do(f.owner, http.MethodPost, rules, body(c.change), http.StatusUnprocessableEntity); !strings.Contains(string(raw), c.says) {
			t.Errorf("%s: %s, want it to say %q", name, raw, c.says)
		}
	}
	f.c.do(viewer, http.MethodPost, rules, body(nil), http.StatusForbidden)
	var made struct {
		Namespace string `json:"namespace"`
		TimeLimit string `json:"time_limit"`
		Enabled   bool   `json:"enabled"`
	}
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodPost, rules, body(nil), http.StatusCreated), &made); err != nil {
		t.Fatal(err)
	}
	if made.Namespace != "local" || made.TimeLimit != "10m0s" || made.Enabled {
		t.Errorf("made %+v, want a local rule of ten minutes, off", made)
	}
	f.c.do(f.owner, http.MethodPost, rules, body(nil), http.StatusConflict)
	f.c.do(f.owner, http.MethodPatch, rules+"/local/not-a-shipped-rule", map[string]any{"enabled": true, "time_limit": "5m"}, http.StatusOK)
	if raw := f.c.do(f.owner, http.MethodPatch, rules+"/local/not-a-shipped-rule", map[string]any{"when": "x"}, http.StatusUnprocessableEntity); !strings.Contains(string(raw), "when: ") {
		t.Errorf("a patch with a when that says nothing: %s", raw)
	}
	const when = `event.product == "codec-pro"`
	if raw := f.c.do(f.owner, http.MethodPatch, rules+"/local/not-a-shipped-rule", map[string]any{"when": when}, http.StatusOK); !strings.Contains(string(raw), `"when":"event.product == \"codec-pro\""`) {
		t.Errorf("a patch with when: %s", raw)
	}
	f.c.do(f.owner, http.MethodPatch, rules+"/local/not-a-shipped-rule", map[string]any{"include_open_alarms": true}, http.StatusUnprocessableEntity)
	f.c.do(f.owner, http.MethodPatch, rules+"/local/not-a-shipped-rule", map[string]any{"preview": "x"}, http.StatusUnprocessableEntity)

	f.c.do(f.owner, http.MethodPatch, rules+"/builtin/upstream-power-lost", map[string]any{"enabled": false}, http.StatusOK)
	f.c.do(f.owner, http.MethodPatch, rules+"/builtin/upstream-power-lost", map[string]any{"time_limit": "1h"}, http.StatusConflict)
	f.c.do(f.owner, http.MethodDelete, rules+"/builtin/upstream-power-lost", nil, http.StatusConflict)
	f.c.do(f.owner, http.MethodGet, rules+"/builtin/no-such-rule", nil, http.StatusNotFound)
	var port struct {
		Event []struct {
			SamePort bool `json:"same_port"`
		} `json:"event"`
		Related []struct {
			Caused bool `json:"caused"`
		} `json:"related_event"`
		Relationship struct {
			Side string `json:"side"`
		} `json:"relationship"`
	}
	if err := json.Unmarshal(f.c.do(viewer, http.MethodGet, rules+"/builtin/connected-component-down", nil, http.StatusOK), &port); err != nil {
		t.Fatal(err)
	}
	if len(port.Related) != 1 || !port.Related[0].Caused || port.Relationship.Side != "downstream" || len(port.Event) != 1 || !port.Event[0].SamePort {
		t.Errorf("connected-component-down = %+v, want caused, downstream, the same port", port)
	}
	var list struct {
		Rules []struct {
			Name     string `json:"name"`
			Enabled  bool   `json:"enabled"`
			Official bool   `json:"official"`
		} `json:"correlation_rules"`
	}
	if err := json.Unmarshal(f.c.do(viewer, http.MethodGet, rules, nil, http.StatusOK), &list); err != nil {
		t.Fatal(err)
	}
	on := map[string]bool{}
	for _, r := range list.Rules {
		on[r.Name] = r.Enabled
	}
	if want := map[string]bool{"connected-component-down": true, "not-a-shipped-rule": true, "source-down": true, "switch-port-down": true, "upstream-power-lost": false, "upstream-down": true, "upstream-network-lost": true, "host-down": true}; !maps.Equal(on, want) {
		t.Errorf("rules on = %v, want %v", on, want)
	}
	f.c.do(f.owner, http.MethodDelete, rules+"/local/not-a-shipped-rule", nil, http.StatusNoContent)
	f.c.do(f.owner, http.MethodGet, rules+"/local/not-a-shipped-rule", nil, http.StatusNotFound)
}

// previewWire is the part of a preview the tests read.
type previewWire struct {
	Rule       string `json:"rule"`
	EnabledNow bool   `json:"enabled_now"`
	Enabled    bool   `json:"enabled"`
	OpenAlarms struct {
		Evaluated int `json:"evaluated"`
		Grouped   int `json:"grouped"`
		Apart     int `json:"apart"`
		Relinked  int `json:"relinked"`
		Alarms    []struct {
			AlarmID   string `json:"alarm_id"`
			Component string `json:"component"`
			Change    string `json:"change"`
			To        *struct {
				Component string `json:"component"`
			} `json:"to"`
		} `json:"alarms"`
	} `json:"open_alarms"`
	Preview string `json:"preview"`
}

// A person writes a rule, sees what it would do, switches it on for the alarms
// already open, and takes it back the same way. One who may see a part of the fleet
// sees that part alone, and may change the rule for new alarms only.
func TestACorrelationRuleIsPreviewedAndThenApplied(t *testing.T) {
	t.Parallel()
	f := newDependencyE2E(t)
	const rules, mine = "/correlation-rules", "/correlation-rules/local/pdu-off"
	viewer := userWithGrants(t, f.ctx, f.dsn, "viewer-1", []grant{{role: "viewer", scopeKind: "all"}})
	codecOnly := userWithGrants(t, f.ctx, f.dsn, "codec-viewer", []grant{{role: "viewer", scopeKind: "component", scopeID: f.ids["codec-1"]}})
	preview := func(tok string, body map[string]any) (previewWire, string) {
		t.Helper()
		raw := f.c.do(tok, http.MethodPost, rules+":preview", body, http.StatusOK)
		var w previewWire
		if err := json.Unmarshal(raw, &w); err != nil {
			t.Fatal(err)
		}
		return w, string(raw)
	}
	f.c.do(f.owner, http.MethodPost, "/relationships", connectBody("power-cord", "pdu-1", "3", "codec-1"), http.StatusCreated)
	for _, shipped := range []string{"/builtin/upstream-power-lost", "/builtin/upstream-down"} {
		f.c.do(f.owner, http.MethodPatch, rules+shipped, map[string]any{"enabled": false}, http.StatusOK)
	}
	f.stopAnswering("pdu-1", "pdu unreachable")
	child := f.stopAnswering("codec-1", "codec unreachable")
	rule := map[string]any{"event": []any{map[string]any{"sample_key": "endpoint-reachable"}}, "related_event": []any{map[string]any{"sample_key": "endpoint-reachable", "alarm_effect": "outage"}},
		"relationship": map[string]any{"side": "upstream", "protocols": []string{"ac_power"}}, "time_limit": "10m", "type": "caused_by"}
	if p, raw := preview(f.owner, rule); p.OpenAlarms.Grouped != 1 || p.OpenAlarms.Alarms[0].AlarmID != child || p.OpenAlarms.Alarms[0].To == nil || p.OpenAlarms.Alarms[0].To.Component != "pdu-1" || !p.Enabled || p.EnabledNow {
		t.Errorf("a new rule's preview says %s, want the codec grouped under pdu-1", raw)
	}
	f.c.do(f.owner, http.MethodPost, rules+":preview", map[string]any{"delete": true}, http.StatusUnprocessableEntity)
	f.c.do(f.owner, http.MethodPost, rules+":preview", map[string]any{"name": "upstream-power-lost", "time_limit": "1h"}, http.StatusConflict)
	f.c.do(f.owner, http.MethodPost, rules+":preview", map[string]any{"name": "no-such-rule"}, http.StatusNotFound)
	rule["name"] = "pdu-off"
	f.c.do(f.owner, http.MethodPost, rules, rule, http.StatusCreated)

	on := map[string]any{"name": "pdu-off", "enabled": true}
	p, _ := preview(f.owner, on)
	if p.Preview == "" || p.OpenAlarms.Grouped != 1 {
		t.Fatalf("the owner's preview = %+v, want one grouped and a preview to send", p)
	}
	if v, _ := preview(viewer, on); v.Preview != p.Preview {
		t.Errorf("a viewer of the whole fleet gets the preview %q, want the owner's %q", v.Preview, p.Preview)
	}
	if v, raw := preview(codecOnly, on); v.Preview != "" || v.OpenAlarms.Evaluated != 1 || v.OpenAlarms.Grouped != 0 || strings.Contains(raw, "pdu-1") || strings.Contains(raw, f.ids["pdu-1"]) {
		t.Errorf("a reader of the codec alone is told %s, want its own alarm, standing alone", raw)
	}
	f.c.do(f.owner, http.MethodPatch, mine, map[string]any{"enabled": true, "include_open_alarms": true, "preview": "another"}, http.StatusConflict)
	f.c.do(viewer, http.MethodPatch, mine, map[string]any{"enabled": true}, http.StatusForbidden)
	if w, _ := f.correlation(f.owner, "codec-1", child); w.Caused {
		t.Fatal("the codec is grouped after two refusals")
	}
	f.c.do(f.owner, http.MethodPatch, mine, map[string]any{"enabled": true, "include_open_alarms": true, "preview": p.Preview}, http.StatusOK)
	if w, raw := f.correlation(f.owner, "codec-1", child); !w.Caused || w.Cause == nil || w.Cause.Rule != "pdu-off" {
		t.Errorf("after the switch the codec says %s, want it grouped by pdu-off", raw)
	}
	gone, raw := preview(f.owner, map[string]any{"name": "pdu-off", "delete": true})
	if gone.OpenAlarms.Apart != 1 || gone.Enabled || !gone.EnabledNow {
		t.Errorf("a preview of the delete says %s, want the codec apart", raw)
	}
	f.c.do(f.owner, http.MethodDelete, mine+"?include_open_alarms=true", nil, http.StatusUnprocessableEntity)
	f.c.do(f.owner, http.MethodDelete, mine+"?include_open_alarms=true&preview="+gone.Preview, nil, http.StatusNoContent)
	if w, raw := f.correlation(f.owner, "codec-1", child); w.Caused {
		t.Errorf("after the delete the codec says %s, want it alone", raw)
	}
}

// A property or a metric type a correlation rule that is on reads is not deleted, and
// the refusal names the rule.
func TestAKeyACorrelationRuleReadsIsAConflictToDelete(t *testing.T) {
	t.Parallel()
	f := newDependencyE2E(t)
	f.c.do(f.owner, http.MethodPost, "/property-types", map[string]any{"name": "own-key", "label": "Own key", "data_type": "string"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/metric-types", map[string]any{"name": "own-metric", "label": "Own metric", "data_type": "float"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/correlation-rules", map[string]any{"name": "reads-both", "event": []any{map[string]any{"sample_key": "endpoint-reachable"}},
		"related_event": []any{map[string]any{"sample_key": "endpoint-reachable", "alarm_effect": "outage"}}, "relationship": map[string]any{"side": "upstream", "protocols": []string{"ac_power"}},
		"time_limit": "10m", "type": "caused_by", "when": `event.has["own-key"] && event.value["own-metric"] > 1`}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPatch, "/correlation-rules/local/reads-both", map[string]any{"enabled": true}, http.StatusOK)
	for _, path := range []string{"/property-types/local/own-key", "/metric-types/local/own-metric"} {
		if raw := f.c.do(f.owner, http.MethodDelete, path, nil, http.StatusConflict); !strings.Contains(string(raw), "reads-both") {
			t.Errorf("deleting %s is refused with %s, want the rule named", path, raw)
		}
	}
}

// A copy remembers the shipped rule it was made from, and switching it on can
// switch the original off in the same write (#3759). What the preview lists is
// what the two changes do together.
func TestTurningOnACopyTurnsOffItsOriginal(t *testing.T) {
	t.Parallel()
	f := newDependencyE2E(t)
	const rules, mine, original = "/correlation-rules", "/correlation-rules/local/pdu-off", "/correlation-rules/builtin/upstream-power-lost"
	type rule struct {
		Enabled bool   `json:"enabled"`
		CopyOf  string `json:"copy_of"`
	}
	read := func(path string) rule {
		t.Helper()
		var r rule
		if err := json.Unmarshal(f.c.do(f.owner, http.MethodGet, path, nil, http.StatusOK), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	body := map[string]any{"name": "pdu-off", "copy_of": "upstream-power-lost",
		"event": []any{map[string]any{"sample_key": "endpoint-reachable"}}, "related_event": []any{map[string]any{"sample_key": "endpoint-reachable", "alarm_effect": "outage"}},
		"relationship": map[string]any{"side": "upstream", "protocols": []string{"ac_power"}}, "time_limit": "10m", "type": "caused_by"}

	// Only a shipped rule can be copied from.
	body["copy_of"] = "no-such-rule"
	f.c.do(f.owner, http.MethodPost, rules, body, http.StatusUnprocessableEntity)
	body["copy_of"] = "upstream-power-lost"
	f.c.do(f.owner, http.MethodPost, rules, body, http.StatusCreated)
	if r := read(mine); r.CopyOf != "upstream-power-lost" {
		t.Fatalf("the copy says copy_of %q", r.CopyOf)
	}
	if r := read(original); r.CopyOf != "" || !r.Enabled {
		t.Fatalf("the original reads %+v", r)
	}

	// Without an original there is nothing to turn off.
	other := map[string]any{"name": "plain", "event": body["event"], "related_event": body["related_event"], "relationship": body["relationship"], "time_limit": "10m", "type": "caused_by"}
	f.c.do(f.owner, http.MethodPost, rules, other, http.StatusCreated)
	f.c.do(f.owner, http.MethodPatch, "/correlation-rules/local/plain", map[string]any{"enabled": true, "turn_off_original": true}, http.StatusUnprocessableEntity)
	// Nor is the original turned off by a change that leaves the copy off.
	f.c.do(f.owner, http.MethodPatch, mine, map[string]any{"turn_off_original": true}, http.StatusUnprocessableEntity)
	if r := read(original); !r.Enabled {
		t.Fatal("a refused change turned the original off")
	}

	f.c.do(f.owner, http.MethodPost, "/relationships", connectBody("power-cord", "pdu-1", "3", "codec-1"), http.StatusCreated)
	root := f.stopAnswering("pdu-1", "pdu unreachable")
	child := f.stopAnswering("codec-1", "codec unreachable")

	// Switching the copy on and the original off moves the alarm from one rule to
	// the other under the same root, which the preview says.
	preview := func(body map[string]any) previewWire {
		t.Helper()
		var w previewWire
		if err := json.Unmarshal(f.c.do(f.owner, http.MethodPost, rules+":preview", body, http.StatusOK), &w); err != nil {
			t.Fatal(err)
		}
		return w
	}
	both := preview(map[string]any{"name": "pdu-off", "enabled": true, "turn_off_original": true})
	if both.OpenAlarms.Relinked != 1 || both.OpenAlarms.Apart != 0 || both.Preview == "" {
		t.Fatalf("the preview of both = %+v, want the codec relinked", both)
	}
	// The mark of a preview without the second change does not stand for it.
	alone := preview(map[string]any{"name": "pdu-off", "enabled": true})
	f.c.do(f.owner, http.MethodPatch, mine, map[string]any{"enabled": true, "turn_off_original": true, "include_open_alarms": true, "preview": alone.Preview}, http.StatusConflict)
	if r, o := read(mine), read(original); r.Enabled || !o.Enabled {
		t.Fatalf("a refused change left the copy %v and the original %v", r.Enabled, o.Enabled)
	}
	f.c.do(f.owner, http.MethodPatch, mine, map[string]any{"enabled": true, "turn_off_original": true, "include_open_alarms": true, "preview": both.Preview}, http.StatusOK)
	if r, o := read(mine), read(original); !r.Enabled || o.Enabled {
		t.Fatalf("after the switch the copy is %v and the original %v", r.Enabled, o.Enabled)
	}
	if w, raw := f.correlation(f.owner, "codec-1", child); !w.Caused || w.Cause == nil || w.Cause.Rule != "pdu-off" || w.RootAlarm == nil || w.RootAlarm.ID != root {
		t.Errorf("the codec says %s, want it under the strip by the copy", raw)
	}
	// A preview of a rule not saved yet can say the same of the original.
	delete(body, "name")
	body["turn_off_original"], body["time_limit"] = true, "1h"
	f.c.do(f.owner, http.MethodPost, rules+":preview", body, http.StatusOK)
}

// A rule that is not saved yet gets the newest id once it is, so it loses a tie to
// every saved rule. Its preview must say the same, or it promises a change that
// saving the rule and turning it on does not make.
func TestAnUnsavedRulesPreviewMatchesTheSavedRules(t *testing.T) {
	t.Parallel()
	f := newDependencyE2E(t)
	f.c.do(f.owner, http.MethodPost, "/relationships", connectBody("power-cord", "pdu-1", "3", "codec-1"), http.StatusCreated)
	f.stopAnswering("pdu-1", "pdu unreachable")
	f.stopAnswering("codec-1", "codec unreachable")
	// Off for new alarms only: the open codec alarm still goes by the shipped rule.
	f.c.do(f.owner, http.MethodPatch, "/correlation-rules/builtin/upstream-power-lost", map[string]any{"enabled": false}, http.StatusOK)

	body := map[string]any{"event": []any{map[string]any{"sample_key": "endpoint-reachable"}}, "related_event": []any{map[string]any{"sample_key": "endpoint-reachable", "alarm_effect": "outage"}},
		"relationship": map[string]any{"side": "upstream", "protocols": []string{"ac_power"}}, "time_limit": "10m", "type": "caused_by"}
	preview := func(body map[string]any) previewWire {
		t.Helper()
		var w previewWire
		if err := json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/correlation-rules:preview", body, http.StatusOK), &w); err != nil {
			t.Fatal(err)
		}
		return w
	}
	draft := preview(body)
	body["name"] = "a-feed"
	f.c.do(f.owner, http.MethodPost, "/correlation-rules", body, http.StatusCreated)
	saved := preview(map[string]any{"name": "a-feed", "enabled": true})
	if d, s := draft.OpenAlarms.Relinked, saved.OpenAlarms.Relinked; d != s {
		t.Errorf("the draft previewed %d alarms relinked and the saved rule %d", d, s)
	}
}

// Two alarms of one event rule on one component read alike, so a preview says
// what each is about, as the alarm list does.
func TestAPreviewNamesWhatEachAlarmIsAbout(t *testing.T) {
	t.Parallel()
	f := newDependencyE2E(t)
	f.c.do(f.owner, http.MethodPost, "/relationships", connectBody("power-cord", "pdu-1", "3", "codec-1"), http.StatusCreated)
	f.stopAnswering("pdu-1", "pdu unreachable")
	f.stopAnswering("codec-1", "codec unreachable")
	var alarms struct {
		Alarms []struct{ Instance string } `json:"alarms"`
	}
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodGet, "/components/codec-1/alarms", nil, http.StatusOK), &alarms); err != nil {
		t.Fatal(err)
	}
	if len(alarms.Alarms) != 1 || alarms.Alarms[0].Instance == "" {
		t.Fatalf("the codec's alarms = %+v, want one with an instance", alarms.Alarms)
	}
	var w struct {
		OpenAlarms struct {
			Alarms []struct{ Instance string } `json:"alarms"`
		} `json:"open_alarms"`
	}
	raw := f.c.do(f.owner, http.MethodPost, "/correlation-rules:preview", map[string]any{"name": "upstream-power-lost", "enabled": false}, http.StatusOK)
	if err := json.Unmarshal(raw, &w); err != nil {
		t.Fatal(err)
	}
	if len(w.OpenAlarms.Alarms) != 1 || w.OpenAlarms.Alarms[0].Instance != alarms.Alarms[0].Instance {
		t.Errorf("the preview = %s, want the codec's alarm with instance %q", raw, alarms.Alarms[0].Instance)
	}
}

// The reason an alarm is grouped by can be read off components the reader may
// not open (#4578): a reader who cannot open one of them is told the cause and
// no reason.
func TestAReasonReadFromAHiddenComponentIsNotTold(t *testing.T) {
	t.Parallel()
	f := newDependencyE2E(t)
	f.c.do(f.owner, http.MethodPost, "/relationships", connectBody("power-cord", "pdu-1", "3", "codec-1"), http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/relationships", connectBody("power-cord", "pdu-1", "4", "panel-1"), http.StatusCreated)
	viewer := func(name string, comps ...string) string {
		var g []grant
		for _, c := range comps {
			g = append(g, grant{role: "viewer", scopeKind: "component", scopeID: f.ids[c]})
		}
		return userWithGrants(t, f.ctx, f.dsn, name, g)
	}
	both := viewer("sees-both", "codec-1", "pdu-1")
	three := viewer("sees-three", "codec-1", "pdu-1", "panel-1")
	f.stopAnswering("pdu-1", "pdu unreachable")
	child := f.stopAnswering("codec-1", "codec unreachable")

	for tok, want := range map[string]string{f.owner: "upstream-down", three: "upstream-down", both: ""} {
		got, raw := f.correlation(tok, "codec-1", child)
		if got.Cause == nil || got.Cause.Component != "pdu-1" || got.Cause.AlarmID == "" || got.Cause.Rule != want {
			t.Errorf("the cause reads %+v, want pdu-1's alarm with the rule %q", got.Cause, want)
		}
		if want == "" && strings.Contains(raw, "upstream-down") {
			t.Errorf("the rule is told: %s", raw)
		}
		list := string(f.c.do(tok, http.MethodGet, "/alarms", nil, http.StatusOK))
		if strings.Contains(list, "upstream-down") != (want != "") {
			t.Errorf("the alarm list, for the rule %q: %s", want, list)
		}
	}
}

// A rule that reads no list names the alarm only because no rule that reads one
// fitted, so its name tells as much and is withheld alike. That holds after the
// list rules are switched off, changed or deleted, and after their earlier forms
// are gone: the name was chosen under the rules of its time.
func TestARuleNamedBecauseNoListRuleFittedIsNotToldEither(t *testing.T) {
	t.Parallel()
	const listRule, rules = "/correlation-rules/local/net-list", "/correlation-rules"
	rule := func(name, protocol, when string) map[string]any {
		return map[string]any{"name": name, "event": []any{map[string]any{"sample_key": "endpoint-reachable"}},
			"related_event": []any{map[string]any{"sample_key": "endpoint-reachable", "alarm_effect": "outage"}},
			"relationship":  map[string]any{"side": "upstream", "protocols": []string{protocol}},
			"time_limit":    "10m", "type": "caused_by", "when": when}
	}
	netList := func(f *dependencyE2E) {
		f.c.do(f.owner, http.MethodPost, rules, rule("net-list", "network", `all(related_event.component.downstream.network, .down)`), http.StatusCreated)
		f.c.do(f.owner, http.MethodPatch, listRule, map[string]any{"enabled": true}, http.StatusOK)
	}
	off := func(f *dependencyE2E, name string) {
		f.c.do(f.owner, http.MethodPatch, rules+"/builtin/"+name, map[string]any{"enabled": false}, http.StatusOK)
	}
	for name, then := range map[string]func(f *dependencyE2E){
		"the list rules in force": func(*dependencyE2E) {},
		"one switched off, another on a different protocol": func(f *dependencyE2E) {
			netList(f)
			off(f, "upstream-power-lost")
		},
		"all switched off and their history gone": func(f *dependencyE2E) {
			off(f, "upstream-power-lost")
			forgetPastRules(t, f)
		},
		"one deleted and its history gone": func(f *dependencyE2E) {
			netList(f)
			off(f, "upstream-power-lost")
			f.c.do(f.owner, http.MethodDelete, listRule, nil, http.StatusNoContent)
			forgetPastRules(t, f)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newDependencyE2E(t)
			f.c.do(f.owner, http.MethodPost, "/relationships", connectBody("power-cord", "pdu-1", "3", "codec-1"), http.StatusCreated)
			f.c.do(f.owner, http.MethodPost, "/relationships", connectBody("power-cord", "pdu-1", "4", "panel-1"), http.StatusCreated)
			off(f, "upstream-down")
			f.c.do(f.owner, http.MethodPost, rules, rule("power-cut", "ac_power", ""), http.StatusCreated)
			f.c.do(f.owner, http.MethodPatch, rules+"/local/power-cut", map[string]any{"enabled": true}, http.StatusOK)
			both := userWithGrants(t, f.ctx, f.dsn, "sees-both", []grant{
				{role: "viewer", scopeKind: "component", scopeID: f.ids["codec-1"]}, {role: "viewer", scopeKind: "component", scopeID: f.ids["pdu-1"]}})
			f.stopAnswering("pdu-1", "pdu unreachable")
			child := f.stopAnswering("codec-1", "codec unreachable")
			then(f)

			for tok, want := range map[string]string{f.owner: "power-cut", both: ""} {
				got, raw := f.correlation(tok, "codec-1", child)
				if got.Cause == nil || got.Cause.Component != "pdu-1" || got.Cause.Rule != want {
					t.Errorf("the cause reads %+v, want pdu-1's alarm with the rule %q", got.Cause, want)
				}
				if want == "" && strings.Contains(raw, "power-cut") {
					t.Errorf("the rule is told: %s", raw)
				}
			}
		})
	}
}

// forgetPastRules drops the earlier forms of rules, as the sweep does once no
// open alarm needs them.
func forgetPastRules(t *testing.T, f *dependencyE2E) {
	t.Helper()
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(f.ctx) }()
	if _, err := conn.Exec(f.ctx, `delete from past_correlation_rule`); err != nil {
		t.Fatal(err)
	}
}
