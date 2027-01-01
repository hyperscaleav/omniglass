package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

type relatedWire struct {
	Rule      string `json:"rule"`
	RuleLabel string `json:"rule_label"`
	EventID   string `json:"event_id"`
	EventType string `json:"event_type"`
	Message   string `json:"message"`
	AlarmID   string `json:"alarm_id"`
	Component string `json:"component"`
}

type relatedReadWire struct {
	Alarms []struct {
		ID      string        `json:"id"`
		Caused  bool          `json:"caused"`
		Related []relatedWire `json:"related"`
	} `json:"alarms"`
	Events []struct {
		ID      string        `json:"id"`
		Message string        `json:"message"`
		Related []relatedWire `json:"related"`
	} `json:"events"`
}

func (f *dependencyE2E) related(tok, path string) (relatedReadWire, string) {
	f.t.Helper()
	raw := f.c.do(tok, http.MethodGet, path, nil, http.StatusOK)
	var w relatedReadWire
	if err := json.Unmarshal(raw, &w); err != nil {
		f.t.Fatal(err)
	}
	return w, string(raw)
}

// A related_to rule is written over the API, an alarm read and an event read
// each name the other with the rule, and a reader who may not open one end is
// told its component's or system's name alone.
func TestRelatedEventsOverHTTP(t *testing.T) {
	t.Parallel()
	f := newDependencyE2E(t)
	codecOnly := userWithGrants(t, f.ctx, f.dsn, "codec-viewer", []grant{{role: "viewer", scopeKind: "component", scopeID: f.ids["codec-1"]}})
	pduOnly := userWithGrants(t, f.ctx, f.dsn, "pdu-viewer", []grant{{role: "viewer", scopeKind: "component", scopeID: f.ids["pdu-1"]}})
	f.c.do(f.owner, http.MethodPost, "/event-types", map[string]any{"name": "test-firmware-changed"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/relationships", connectBody("power-cord", "pdu-1", "3", "codec-1"), http.StatusCreated)

	rule := map[string]any{"name": "unreachable-after-firmware", "event": []any{map[string]any{"sample_key": "endpoint-reachable"}},
		"related_event": []any{map[string]any{"event_type": "test-firmware-changed"}},
		"relationship":  map[string]any{"side": "upstream", "protocols": []string{"ac_power"}}, "time_limit": "10m", "type": "related_to"}
	made := string(f.c.do(f.owner, http.MethodPost, "/correlation-rules", rule, http.StatusCreated))
	if !strings.Contains(made, `"event_type":"test-firmware-changed"`) || !strings.Contains(made, `"type":"related_to"`) {
		t.Errorf("the created rule reads %s", made)
	}
	// Leaving the relationship out is same_system, as the issue's example does.
	bare := map[string]any{"name": "same-box", "event": []any{map[string]any{"sample_key": "link-state"}},
		"related_event": []any{map[string]any{"event_type": "test-firmware-changed"}}, "time_limit": "10m", "type": "related_to"}
	if got := string(f.c.do(f.owner, http.MethodPost, "/correlation-rules", bare, http.StatusCreated)); !strings.Contains(got, `"side":"same_system"`) {
		t.Errorf("a rule with no relationship reads %s", got)
	}
	bare["name"], bare["type"] = "not-a-cause", "caused_by"
	if got := string(f.c.do(f.owner, http.MethodPost, "/correlation-rules", bare, http.StatusUnprocessableEntity)); !strings.Contains(got, "related_to") {
		t.Errorf("a caused_by rule naming an event type is refused with %s", got)
	}
	f.c.do(f.owner, http.MethodPatch, "/correlation-rules/local/unreachable-after-firmware", map[string]any{"enabled": true}, http.StatusOK)

	if err := insertEvents(f.ctx, f.gw, []storage.EventWrite{{OwnerKind: "component", OwnerID: "pdu-1", Key: "test-firmware-changed", Message: "pdu firmware 9", TS: time.Now().Add(-72 * time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	alarm := f.stopAnswering("codec-1", "codec unreachable")
	if err := f.gw.LinkRelated(f.ctx); err != nil {
		t.Fatal(err)
	}

	got, _ := f.related(f.owner, "/components/codec-1/alarms")
	if len(got.Alarms) != 1 || got.Alarms[0].Caused || len(got.Alarms[0].Related) != 1 {
		t.Fatalf("the codec's alarms read %+v, want one, not caused, related to one event", got.Alarms)
	}
	end := got.Alarms[0].Related[0]
	if end.Message != "pdu firmware 9" || end.Component != "pdu-1" || end.Rule != "unreachable-after-firmware" || end.AlarmID != "" {
		t.Errorf("the alarm is related to %+v", end)
	}
	// The rule's label is the one it has now, its name when it has none.
	if end.RuleLabel != "unreachable-after-firmware" {
		t.Errorf("a rule with no label reads %q", end.RuleLabel)
	}
	f.c.do(f.owner, http.MethodPatch, "/correlation-rules/local/unreachable-after-firmware", map[string]any{"label": "Unreachable after firmware"}, http.StatusOK)
	if named, _ := f.related(f.owner, "/components/codec-1/alarms"); named.Alarms[0].Related[0].RuleLabel != "Unreachable after firmware" {
		t.Errorf("a labelled rule reads %+v", named.Alarms[0].Related[0])
	}
	fleet, _ := f.related(f.owner, "/alarms")
	if len(fleet.Alarms) != 1 || len(fleet.Alarms[0].Related) != 1 {
		t.Errorf("the fleet's alarms read %+v", fleet.Alarms)
	}
	acked := string(f.c.do(f.owner, http.MethodPost, "/components/codec-1/alarms/"+alarm+":acknowledge", nil, http.StatusOK))
	if !strings.Contains(acked, "pdu firmware 9") {
		t.Errorf("the acknowledged alarm reads %s", acked)
	}
	events, _ := f.related(f.owner, "/components/pdu-1/events?key=test-firmware-changed&since=2026-01-01T00:00:00Z")
	if len(events.Events) != 1 || len(events.Events[0].Related) != 1 || events.Events[0].Related[0].AlarmID != alarm ||
		events.Events[0].Related[0].Component != "codec-1" || events.Events[0].ID != end.EventID {
		t.Errorf("the pdu's events read %+v, want the codec's alarm", events.Events)
	}
	// The codec's own event read of the alarm's opening event names the other too.
	own, _ := f.related(f.owner, "/components/codec-1/events")
	found := false
	for _, e := range own.Events {
		found = found || len(e.Related) == 1 && e.Related[0].EventID == end.EventID
	}
	if !found {
		t.Errorf("the codec's events read %+v, want one related to the firmware change", own.Events)
	}

	// A reader of one end alone is told the other's name, and nothing else of it.
	for _, path := range []string{"/components/codec-1/alarms", "/alarms", "/components/codec-1/events"} {
		_, raw := f.related(codecOnly, path)
		namedOnly(t, "GET "+path, raw, "component", "pdu-1")
		for _, leak := range []string{f.ids["pdu-1"], "pdu firmware 9", "unreachable-after-firmware"} {
			if strings.Contains(raw, leak) {
				t.Errorf("GET %s tells a reader of the codec alone %q: %s", path, leak, raw)
			}
		}
	}
	_, raw := f.related(pduOnly, "/components/pdu-1/events?since=2026-01-01T00:00:00Z")
	namedOnly(t, "the pdu's events", raw, "component", "codec-1")
	for _, leak := range []string{f.ids["codec-1"], "codec unreachable", alarm} {
		if strings.Contains(raw, leak) {
			t.Errorf("a reader of the pdu alone is told %q: %s", leak, raw)
		}
	}
	// A reader who may not open the alarm or the event itself gets nothing.
	f.c.do(pduOnly, http.MethodGet, "/components/codec-1/alarms", nil, http.StatusNotFound)
	f.c.do(pduOnly, http.MethodGet, "/components/codec-1/events", nil, http.StatusNotFound)

	// A system's event: its system's name to a reader of the component alone.
	all := scope.Set{All: true}
	sys, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: "hall"}, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.gw.AddMember(f.ctx, "", "hall", "codec-1", all, all, all, all); err != nil {
		t.Fatal(err)
	}
	f.c.do(f.owner, http.MethodPost, "/event-types", map[string]any{"name": "test-button-pressed"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/correlation-rules", map[string]any{"name": "press-after-firmware", "time_limit": "10m", "type": "related_to",
		"event": []any{map[string]any{"event_type": "test-button-pressed"}}, "related_event": []any{map[string]any{"event_type": "test-firmware-changed"}}}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPatch, "/correlation-rules/local/press-after-firmware", map[string]any{"enabled": true}, http.StatusOK)
	if err := insertEvents(f.ctx, f.gw, []storage.EventWrite{
		{OwnerKind: "system", OwnerID: "hall", Key: "test-firmware-changed", Message: "hall firmware 3", TS: time.Now()},
		{OwnerKind: "component", OwnerID: "codec-1", Key: "test-button-pressed", Message: "codec press", TS: time.Now()},
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.LinkRelated(f.ctx); err != nil {
		t.Fatal(err)
	}
	_, raw = f.related(codecOnly, "/components/codec-1/events?key=test-button-pressed")
	namedOnly(t, "the codec's press", raw, "system", "hall")
	for _, leak := range []string{sys.ID, "hall firmware 3", "press-after-firmware"} {
		if strings.Contains(raw, leak) {
			t.Errorf("a reader of the codec alone is told %q: %s", leak, raw)
		}
	}

	// The question of why an alarm is not grouped is not about this rule.
	if w, _ := f.correlation(f.owner, "codec-1", alarm); len(w.Rules) == 0 {
		t.Error("the alarm says nothing of the caused_by rules")
	} else {
		for _, r := range w.Rules {
			if r.Rule == "unreachable-after-firmware" || r.Rule == "same-box" {
				t.Errorf("why not grouped names a related_to rule: %+v", r)
			}
		}
	}
}

// namedOnly checks that every related entry in a read is hidden and carries the
// name of its component or system and nothing else, and that one names name.
func namedOnly(t *testing.T, read, raw, kind, name string) {
	t.Helper()
	var body struct {
		Alarms, Events []struct {
			Related []map[string]any `json:"related"`
		}
	}
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatalf("%s: %v", read, err)
	}
	found := false
	for _, row := range append(body.Alarms, body.Events...) {
		for _, r := range row.Related {
			for k := range r {
				if k != "hidden" && k != kind && k != kind+"_label" {
					t.Errorf("%s: a hidden end carries %q: %v", read, k, r)
				}
			}
			if r["hidden"] != true {
				t.Errorf("%s: an end is not marked hidden: %v", read, r)
			}
			found = found || r[kind] == name
		}
	}
	if !found {
		t.Errorf("%s does not name %s: %s", read, name, raw)
	}
}
