package lab

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeAlarmAPI answers the reads the alarm check makes, for one open alarm on
// a system raised by a system rule. A request for a component's events with
// no component is refused as the server refuses it (422).
func fakeAlarmAPI(t *testing.T, events []map[string]string) *httptest.Server {
	t.Helper()
	reply := func(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch p := r.URL.Path; {
		case p == "/api/v1/alarms":
			reply(w, map[string]any{"alarms": []map[string]string{{
				"id": "al-1", "owner_kind": "system", "component": "", "component_id": "",
				"system": "Podium", "system_id": "sys-1", "raised_by_rule": "mic-low",
				"raised_by_rule_id": "rule-1", "message": "mics low"}}})
		case p == "/api/v1/outposts/"+OutpostName+"/simulation":
			reply(w, map[string]any{"devices": []any{}})
		case p == "/api/v1/systems/sys-1/events":
			reply(w, map[string]any{"events": events})
		case p == "/api/v1/system-event-rules":
			reply(w, map[string]any{"system_event_rules": []map[string]string{
				{"id": "rule-1", "namespace": "local", "name": "mic-low"}}})
		case p == "/api/v1/system-event-rules/local/mic-low/state":
			reply(w, map[string]any{"firings": []map[string]string{{"system_id": "sys-1"}}})
		case strings.HasPrefix(p, "/api/v1/components//"):
			http.Error(w, "no component", http.StatusUnprocessableEntity)
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestUntrueAlarmsReadsASystemAlarmsEvents(t *testing.T) {
	srv := fakeAlarmAPI(t, []map[string]string{{"alarm_id": "al-1"}})
	defer srv.Close()
	bad, err := untrueAlarms(context.Background(), srv.Client(), srv.URL)
	if err != nil || len(bad) != 0 {
		t.Fatalf("a true system alarm: bad = %v, err = %v; want none", bad, err)
	}
}

func TestUntrueAlarmsFlagsASystemAlarmWithNoTriggeringEvent(t *testing.T) {
	srv := fakeAlarmAPI(t, []map[string]string{{"alarm_id": "some-other-alarm"}})
	defer srv.Close()
	bad, err := untrueAlarms(context.Background(), srv.Client(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if len(bad) != 1 || !strings.Contains(bad[0], "Podium") || !strings.Contains(bad[0], "no triggering event") {
		t.Fatalf("bad = %v, want Podium named with no triggering event", bad)
	}
}
