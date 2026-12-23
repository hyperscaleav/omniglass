package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// routedWire is a command read back with the component it was sent through.
type routedWire struct {
	ID          int64           `json:"id"`
	CommandType string          `json:"command_type"`
	Component   string          `json:"component"`
	Status      string          `json:"status"`
	Phase       string          `json:"phase"`
	Settlement  string          `json:"settlement"`
	Endpoint    string          `json:"endpoint"`
	Outpost     string          `json:"outpost"`
	Driver      string          `json:"driver"`
	Reply       *string         `json:"reply"`
	ExecError   string          `json:"exec_error"`
	Reason      string          `json:"reason"`
	Intended    json.RawMessage `json:"intended"`
	Via         *struct {
		RelationshipType string `json:"relationship_type"`
		RelationshipID   string `json:"relationship_id"`
		Component        string `json:"component"`
		ComponentID      string `json:"component_id"`
		Hidden           bool   `json:"hidden"`
	} `json:"via"`
}

// A command through the component that manages another, over HTTP (#3633): it
// needs command:issue on both, says which component sends it to a caller who
// may read that one, is refused with a plain reason while that one is down,
// and keeps its relationship from being purged until it ends.
func TestRoutedCommandOverHTTP(t *testing.T) {
	t.Parallel()
	f := newRelationshipE2E(t)
	gw, err := storage.NewPG(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	all := scope.Set{All: true}
	if _, err := gw.CreateOutpost(f.ctx, "", storage.OutpostSpec{Name: "edge-cloud"}, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateDriver(f.ctx, "", storage.Driver{Name: "ucc-proto", Label: "UCC", Version: "1.0.0", Spec: []byte(`{"version": 1, "transport": "tcp",
		"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "port", "kind": "number", "default": "4998"}],
		"polls": [{"name": "status", "schedule": {"every": "30s"}, "request": {"line": "GET"}, "emits": [{"name": "volume", "extract": {"regex": "^VOL (\\S+)$"}}]}],
		"commands": [{"command_type": "device-reboot", "request": {"line": "REBOOT ${arg.record}"}}, {"command_type": "set-device-volume", "request": {"line": "VOL ${arg.record} ${value}"}}],
		"provides": [{"type": "manages", "instances": "records", "for": "component", "record_key": {"key": "ucc-room-id", "unique": true},
			"operations": {"reboot": {"command": "device-reboot", "record": "$instance"}},
			"declared_value_writes": {"volume": {"command": "set-device-volume", "record": "$instance"}}}]}`)}); err != nil {
		t.Fatal(err)
	}
	drv, comp, outpost := "ucc-proto", "ucc-cloud", "edge-cloud"
	if _, err := gw.CreateEndpoint(f.ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp, Outpost: &outpost, Inputs: map[string]string{"host": "10.20.9.60"}}, all); err != nil {
		t.Fatal(err)
	}
	var rel relationshipWire
	mustJSON(t, f.c.do(f.owner, http.MethodPost, "/relationships", manageBody("ucc-cloud", "D-1", "panel-1"), http.StatusCreated), &rel)
	// The platform has reported the record, so a command can go through it.
	if _, err := gw.ResolveRecordOwners(f.ctx, map[string][]storage.IdentityKey{f.ids["ucc-cloud"]: {{Key: "ucc-room-id", Value: "D-1"}}}); err != nil {
		t.Fatal(err)
	}
	reboot := map[string]any{"command_type": "reboot"}
	const issue = "/components/panel-1/commands:issue"
	on := func(role, component string) grant {
		return grant{role: role, scopeKind: "component", scopeID: f.ids[component]}
	}

	// One end is not enough, and what each is told is only what it may know.
	panelOnly := f.user("panel-commander", on("operator", "panel-1"))
	if st, raw := f.c.send(panelOnly, http.MethodPost, issue, reboot); st != http.StatusForbidden || strings.Contains(string(raw), "ucc") || strings.Contains(string(raw), "D-1") {
		t.Errorf("commanding the panel alone = %d %s, want a 403 that does not name the platform", st, raw)
	}
	uccOnly := f.user("ucc-commander", on("operator", "ucc-cloud"))
	st, raw := f.c.send(uccOnly, http.MethodPost, issue, reboot)
	missing, none := f.c.send(uccOnly, http.MethodPost, "/components/no-such/commands:issue", reboot)
	if st != http.StatusNotFound || missing != st || string(raw) != string(none) {
		t.Errorf("commanding the platform alone = %d %s, want the 404 an unknown component gets (%s)", st, raw, none)
	}
	readsAll := f.user("panel-commander-reads-all", on("operator", "panel-1"), grant{role: "viewer", scopeKind: "all"})
	if st, raw := f.c.send(readsAll, http.MethodPost, issue, reboot); st != http.StatusForbidden || !strings.Contains(string(raw), "ucc-cloud") {
		t.Errorf("reading the platform without commanding it = %d %s, want a 403 naming it", st, raw)
	}

	// Both ends: it is sent, and says through what.
	both := f.user("both-commander", on("operator", "panel-1"), on("operator", "ucc-cloud"))
	var sent routedWire
	mustJSON(t, f.c.do(both, http.MethodPost, issue, reboot, http.StatusOK), &sent)
	if sent.CommandType != "reboot" || sent.Component != "panel-1" || sent.Status != "issued" || sent.Outpost != "edge-cloud" || sent.Driver != "ucc-proto" ||
		sent.Via == nil || sent.Via.Component != "ucc-cloud" || sent.Via.ComponentID != f.ids["ucc-cloud"] || sent.Via.RelationshipID != rel.ID || sent.Via.RelationshipType != "manages" || sent.Via.Hidden {
		t.Errorf("the reboot = %+v via %+v", sent, sent.Via)
	}
	if _, err := gw.PendingOutpostCommands(f.ctx, "edge-cloud"); err != nil {
		t.Fatal(err)
	}

	// The relationship it went through cannot be purged while it is in flight.
	f.c.do(f.owner, http.MethodDelete, "/relationships/"+rel.ID, nil, http.StatusNoContent)
	if st, raw := f.c.send(f.owner, http.MethodPost, "/relationships/"+rel.ID+":purge", nil); st != http.StatusConflict || !strings.Contains(string(raw), fmt.Sprintf("%d (reboot)", sent.ID)) {
		t.Errorf("purge with the reboot in flight = %d %s, want a 409 naming it", st, raw)
	}
	if err := gw.RecordCommandExecution(f.ctx, "edge-cloud", sent.ID, "dial ucc.example: refused", "no such device D-1"); err != nil {
		t.Fatal(err)
	}

	// A reader of the panel alone sees the command and what it was sent through,
	// by its name and label (ADR-3869), and nothing else of the platform.
	f.c.do(f.owner, http.MethodPatch, "/components/ucc-cloud", map[string]any{"label": "Meeting Platform"}, http.StatusOK)
	one := fmt.Sprintf("/components/panel-1/commands/%d", sent.ID)
	for name, body := range map[string][]byte{"the read": f.c.do(panelOnly, http.MethodGet, one, nil, http.StatusOK),
		"the list": f.c.do(panelOnly, http.MethodGet, "/components/panel-1/commands", nil, http.StatusOK)} {
		for _, secret := range []string{"ucc-proto", "ucc.example", "D-1", "edge-cloud", f.ids["ucc-cloud"], rel.ID} {
			if strings.Contains(string(body), secret) {
				t.Errorf("%s by someone who may not read the platform holds %q: %s", name, secret, body)
			}
		}
		if !strings.Contains(string(body), `"via":{"component":"ucc-cloud","component_label":"Meeting Platform","hidden":true,"relationship_type":"manages"}`) &&
			!strings.Contains(string(body), `"via":{"relationship_type":"manages","component":"ucc-cloud","component_label":"Meeting Platform","hidden":true}`) {
			t.Errorf("%s = %s, want the sender named by its name and label and nothing more", name, body)
		}
		if !strings.Contains(string(body), `"status":"failed"`) {
			t.Errorf("%s = %s, want the failed command", name, body)
		}
	}
	var full routedWire
	mustJSON(t, f.c.do(both, http.MethodGet, one, nil, http.StatusOK), &full)
	if full.Reply == nil || full.ExecError == "" || full.Via == nil || full.Via.Component != "ucc-cloud" {
		t.Errorf("the read by a commander of both = %+v", full)
	}
	f.c.do(f.owner, http.MethodPost, "/relationships/"+rel.ID+":purge", nil, http.StatusNoContent)

	// A value through a new relationship, then a refusal while the platform is out.
	mustJSON(t, f.c.do(f.owner, http.MethodPost, "/relationships", manageBody("ucc-cloud", "D-1", "panel-1"), http.StatusCreated), &rel)
	if _, err := gw.ResolveRecordOwners(f.ctx, map[string][]storage.IdentityKey{f.ids["ucc-cloud"]: {{Key: "ucc-room-id", Value: "D-1"}}}); err != nil {
		t.Fatal(err)
	}
	var volume routedWire
	mustJSON(t, f.c.do(both, http.MethodPost, issue, map[string]any{"command_type": "set-volume", "value": 0.4}, http.StatusOK), &volume)
	if string(volume.Intended) != "0.4" || volume.Settlement != "pending" || volume.Via == nil || volume.Via.Component != "ucc-cloud" {
		t.Errorf("the volume = %+v", volume)
	}
	if _, err := gw.RaiseAlarm(f.ctx, "", "ucc-cloud", storage.AlarmSpec{Severity: "high", Message: "the platform is out"}); err != nil {
		t.Fatal(err)
	}
	if st, raw := f.c.send(both, http.MethodPost, issue, reboot); st != http.StatusConflict || !strings.Contains(string(raw), "open outage alarm") {
		t.Errorf("a reboot while the platform is out = %d %s, want a 409 saying so", st, raw)
	}
	if st, raw := f.c.send(panelOnly, http.MethodPost, issue, reboot); st != http.StatusForbidden || strings.Contains(string(raw), "alarm") {
		t.Errorf("the same from someone who may not command the platform = %d %s, want only the 403", st, raw)
	}
}
