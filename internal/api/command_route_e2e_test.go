package api_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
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
	IssuerID    string          `json:"issuer_id"`
	Via         *struct {
		RelationshipType string `json:"relationship_type"`
		RelationshipID   string `json:"relationship_id"`
		Component        string `json:"component"`
		ComponentID      string `json:"component_id"`
		Hidden           bool   `json:"hidden"`
	} `json:"via"`
}

// routedHTTP is ucc-cloud, on outpost edge-cloud, managing panel-1 as record
// D-1, which it has reported, so a command to the panel can go through it.
type routedHTTP struct {
	*relationshipE2E
	pg       *storage.PG
	rel      relationshipWire
	endpoint string // the platform's endpoint
}

func newRoutedHTTP(t *testing.T) *routedHTTP {
	t.Helper()
	f := newRelationshipE2E(t)
	// A server with a key of its own, so a secret can be sealed on the platform.
	gw, err := storage.NewPG(f.ctx, f.dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	// A bus, so a value pushed to /telemetry:push lands as it does in a server.
	busSrv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, gw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(busSrv.Shutdown)
	srv := httptest.NewServer(api.NewHandler(gw, api.WithTelemetryPublisher(busSrv)))
	t.Cleanup(srv.Close)
	f.c = &apiClient{t: t, ctx: f.ctx, base: srv.URL}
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
	ep, err := gw.CreateEndpoint(f.ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp, Outpost: &outpost, Inputs: map[string]string{"host": "10.20.9.60"}}, all)
	if err != nil {
		t.Fatal(err)
	}
	r := &routedHTTP{relationshipE2E: f, pg: gw, endpoint: ep.Name}
	r.manage(t, "D-1", "panel-1")
	return r
}

// manage makes the platform manage a component as a record, and reports the
// record, so a command can go through it.
func (r *routedHTTP) manage(t *testing.T, record, component string) {
	t.Helper()
	mustJSON(t, r.c.do(r.owner, http.MethodPost, "/relationships", manageBody("ucc-cloud", record, component), http.StatusCreated), &r.rel)
	if _, err := r.pg.ResolveRecordOwners(r.ctx, map[string][]storage.IdentityKey{r.ids["ucc-cloud"]: {{Key: "ucc-room-id", Value: record}}}); err != nil {
		t.Fatal(err)
	}
}

// A command through the component that manages another, over HTTP (#3633): it
// needs command:issue on the component it is for and nothing on the manager
// (#3889), says which component sends it to a caller who may read that one, is
// refused with a plain reason while that one is down, and keeps its
// relationship from being purged until it ends.
func TestRoutedCommandOverHTTP(t *testing.T) {
	t.Parallel()
	r := newRoutedHTTP(t)
	f, gw, rel := r.relationshipE2E, r.pg, r.rel
	reboot := map[string]any{"command_type": "reboot"}
	const issue = "/components/panel-1/commands:issue"
	on := func(role, component string) grant {
		return grant{role: role, scopeKind: "component", scopeID: f.ids[component]}
	}

	// The platform alone is not enough: the panel is outside its read.
	uccOnly := f.user("ucc-commander", on("operator", "ucc-cloud"))
	st, raw := f.c.send(uccOnly, http.MethodPost, issue, reboot)
	missing, none := f.c.send(uccOnly, http.MethodPost, "/components/no-such/commands:issue", reboot)
	if st != http.StatusNotFound || missing != st || string(raw) != string(none) {
		t.Errorf("commanding the platform alone = %d %s, want the 404 an unknown component gets (%s)", st, raw, none)
	}
	panelOnly := f.user("panel-commander", on("operator", "panel-1"))

	// A commander of both: it is sent, and says through what.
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

	// A reader of the panel alone sees the command, and nothing of the platform.
	one := fmt.Sprintf("/components/panel-1/commands/%d", sent.ID)
	for name, body := range map[string][]byte{"the read": f.c.do(panelOnly, http.MethodGet, one, nil, http.StatusOK),
		"the list": f.c.do(panelOnly, http.MethodGet, "/components/panel-1/commands", nil, http.StatusOK)} {
		for _, secret := range []string{"ucc", "D-1", "edge-cloud", f.ids["ucc-cloud"], rel.ID} {
			if strings.Contains(string(body), secret) {
				t.Errorf("%s by someone who may not read the platform holds %q: %s", name, secret, body)
			}
		}
		if !strings.Contains(string(body), `"hidden":true`) || !strings.Contains(string(body), `"status":"failed"`) {
			t.Errorf("%s = %s, want the failed command with its sender hidden", name, body)
		}
	}
	var full routedWire
	mustJSON(t, f.c.do(both, http.MethodGet, one, nil, http.StatusOK), &full)
	if full.Reply == nil || full.ExecError == "" || full.Via == nil || full.Via.Component != "ucc-cloud" {
		t.Errorf("the read by a commander of both = %+v", full)
	}
	f.c.do(f.owner, http.MethodPost, "/relationships/"+rel.ID+":purge", nil, http.StatusNoContent)

	// A value through a new relationship, then a refusal while the platform is out.
	r.manage(t, "D-1", "panel-1")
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
}

// Access to a command a component hands to the platform that manages it is
// governed by the component (#3889): command:issue on one display sends its
// reboot through the platform, with no grant on the platform. It gains nothing
// else there: not the platform, its other displays, its endpoint or its
// secret. What it is told about the platform is its name, and no more. The
// audit row names the person, the display and the platform.
func TestACommandThroughAPlatformNeedsOnlyTheDisplay(t *testing.T) {
	t.Parallel()
	r := newRoutedHTTP(t)
	f := r.relationshipE2E
	f.component("panel-2", f.display)
	f.ids["panel-2"] = entityID(t, f.c, f.owner, "/components", "panel-2")
	r.manage(t, "D-2", "panel-2")
	all, platform := scope.Set{All: true}, "ucc-cloud"
	if _, err := r.pg.CreateSecret(f.ctx, "", storage.SecretSpec{Name: "ucc-api-key", SecretType: "hmac-key", OwnerKind: "component", OwnerName: &platform,
		Fields: map[string]string{"key": "sealed-key-material"}, OwnerRead: all}, all, true); err != nil {
		t.Fatal(err)
	}
	reboot := map[string]any{"command_type": "reboot"}
	panelOnly := f.user("panel-1-commander", grant{role: "operator", scopeKind: "component", scopeID: f.ids["panel-1"]})
	hidden := []string{f.ids["ucc-cloud"], r.rel.ID, "D-1", "D-2", "edge-cloud", r.endpoint, "ucc-proto", "sealed-key-material"}
	tells := func(what string, raw []byte) {
		t.Helper()
		for _, s := range hidden {
			if strings.Contains(string(raw), s) {
				t.Errorf("%s holds %q: %s", what, s, raw)
			}
		}
	}

	// The reboot is sent through the platform.
	raw := f.c.do(panelOnly, http.MethodPost, "/components/panel-1/commands:issue", reboot, http.StatusOK)
	var sent routedWire
	mustJSON(t, raw, &sent)
	if sent.CommandType != "reboot" || sent.Component != "panel-1" || sent.Status != "issued" || sent.Via == nil || !sent.Via.Hidden {
		t.Errorf("the reboot = %+v via %+v", sent, sent.Via)
	}
	tells("the reboot's answer", raw)
	pulled, err := r.pg.PendingOutpostCommands(f.ctx, "edge-cloud")
	if err != nil {
		t.Fatal(err)
	}
	if len(pulled) != 1 || pulled[0].ID != sent.ID || pulled[0].Line != "REBOOT D-1" {
		t.Errorf("the platform's outpost pulled %+v, want the reboot for D-1", pulled)
	}
	if n := f.count(`select count(*) from audit_log where resource = 'command' and resource_id = $1 and verb = 'issue'
		and actor_user_id = $2::uuid and new->>'owner' = $3 and new->>'via' = $4`,
		fmt.Sprint(sent.ID), sent.IssuerID, f.ids["panel-1"], f.ids["ucc-cloud"]); n != 1 {
		t.Errorf("%d audit rows name the person, the display and the platform, want 1", n)
	}

	// The platform's other display is not theirs to command.
	st, got := f.c.send(panelOnly, http.MethodPost, "/components/panel-2/commands:issue", reboot)
	missing, none := f.c.send(panelOnly, http.MethodPost, "/components/no-such/commands:issue", reboot)
	if st != http.StatusNotFound || missing != st || string(got) != string(none) {
		t.Errorf("commanding the platform's other display = %d %s, want the 404 an unknown component gets (%s)", st, got, none)
	}

	// Nor is anything else of the platform's theirs to read.
	for _, path := range []string{"/components/ucc-cloud", "/components/panel-2", "/endpoints/" + r.endpoint,
		"/components/ucc-cloud/commands", "/components/panel-2/commands"} {
		if st, got := f.c.send(panelOnly, http.MethodGet, path, nil); st != http.StatusNotFound {
			t.Errorf("GET %s = %d %s, want 404", path, st, got)
		}
	}
	if st, got := f.c.send(panelOnly, http.MethodPost, "/secrets/ucc-api-key:reveal", nil); st != http.StatusNotFound {
		t.Errorf("revealing the platform's secret = %d %s, want 404", st, got)
	}
	for _, path := range []string{"/secrets", "/endpoints", "/components"} {
		tells("GET "+path, f.c.do(panelOnly, http.MethodGet, path, nil, http.StatusOK))
	}

	// A refusal names the platform by its name, and nothing more of it.
	if _, err := r.pg.RaiseAlarm(f.ctx, "", "ucc-cloud", storage.AlarmSpec{Severity: "high", Message: "the platform is out"}); err != nil {
		t.Fatal(err)
	}
	st, got = f.c.send(panelOnly, http.MethodPost, "/components/panel-1/commands:issue", reboot)
	if st != http.StatusConflict || !strings.Contains(string(got), "ucc-cloud manages this component and has an open outage alarm") {
		t.Errorf("a reboot while the platform is out = %d %s, want a 409 naming it", st, got)
	}
	tells("the refusal", got)
}

// A match never does what you could not do by hand (#3889, ADR-3889.2): an
// operator who may edit and command one display types on it the id of a
// record the platform lists that nothing matched, a device they hold no grant
// on, then pushes it as the display's own reading. They could not link the platform to their display by hand, so the match
// makes no link: the record waits in Approvals for someone who may, nothing
// the platform reports on that record reaches their display, and a reboot of
// their display does not go through the platform to the device. Someone who
// may update the platform approves it, and then the link stands.
func TestATypedOrPushedValueDoesNotPointThePlatformAtAnotherDevice(t *testing.T) {
	t.Parallel()
	r := newRoutedHTTP(t)
	f := r.relationshipE2E
	all := scope.Set{All: true}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	f.component("panel-2", f.display)
	f.ids["panel-2"] = entityID(t, f.c, f.owner, "/components", "panel-2")

	// The platform matches its records by the room id a component says.
	name := "ucc-matching"
	spec := `{"version": 1, "transport": "tcp", "inputs": [{"name": "host", "kind": "string", "required": true}],
		"polls": [{"name": "status", "schedule": {"every": "30s"}, "request": {"line": "GET"}, "emits": [{"name": "volume", "extract": {"regex": "^VOL (\\S+)$"}}]}],
		"provides": [{"type": "manages", "instances": "records", "for": "component", "record_key": {"key": "ucc-room-id", "unique": true},
			"match": ["record[\"ucc-room-id\"] == component[\"ucc-room-id\"]"]}]}`
	_, err := r.pg.CreateDriver(f.ctx, "", storage.Driver{Name: name, Label: name, Version: "1.0.0", Spec: []byte(spec)})
	must(err)
	_, err = r.pg.CreateProduct(f.ctx, "", storage.Product{Name: name, Label: name, Kind: string(storage.ProductService), DriverID: &name, ComponentType: "display"})
	must(err)
	_, err = r.pg.UpdateComponent(f.ctx, "", "ucc-cloud", storage.ComponentPatch{ProductName: &name, Match: storage.MatchUse{ComponentUpdate: all, SystemUpdate: all}}, all, all)
	must(err)
	// It lists D-9, a device nothing in the inventory is.
	now := time.Now()
	_, err = r.pg.LandBatch(f.ctx, storage.IngestBatch{BatchID: "records", Writer: storage.PushWriter(),
		Unmatched: []storage.UnmatchedRecordWrite{{ManagedByID: f.ids["ucc-cloud"], Key: "ucc-room-id", Value: "D-9", Count: 1, FirstAt: now, LastAt: now}},
		Records:   []storage.ServiceRecordWrite{{ServiceID: f.ids["ucc-cloud"], Key: "ucc-room-id", Value: "D-9", Fields: map[string]string{"ucc-room-id": "D-9"}}}})
	must(err)
	links := func() int {
		t.Helper()
		return f.count(`select count(*) from manages_relationship where ended_at is null and value = 'D-9' and downstream_component_id = $1`, f.ids["panel-2"])
	}
	ownerOfD9 := func() string {
		t.Helper()
		res, err := r.pg.ResolveRecordOwners(f.ctx, map[string][]storage.IdentityKey{f.ids["ucc-cloud"]: {{Key: "ucc-room-id", Value: "D-9"}}})
		must(err)
		if o, ok := res[f.ids["ucc-cloud"]].Owners[storage.IdentityKey{Key: "ucc-room-id", Value: "D-9"}]; ok {
			return o.ID
		}
		return ""
	}

	// nothingReaches checks that the match linked nothing, that nothing the
	// platform reports on D-9 lands on the panel, and that a reboot of the
	// panel does not go through the platform.
	nothingReaches := func(when string, as string) {
		t.Helper()
		_, err := r.pg.MatchRecords(f.ctx)
		must(err)
		if n := links(); n != 0 {
			t.Fatalf("%s: the match made %d links from D-9 to the panel, want none", when, n)
		}
		if o := ownerOfD9(); o != "" {
			t.Errorf("%s: what the platform reports on D-9 lands on %s, want nowhere", when, o)
		}
		var sent routedWire
		mustJSON(t, f.c.do(as, http.MethodPost, "/components/panel-2/commands:issue", map[string]any{"command_type": "reboot"}, http.StatusOK), &sent)
		if sent.Via != nil {
			t.Errorf("%s: the reboot of the panel went through %+v, want the panel's own", when, sent.Via)
		}
		pulled, err := r.pg.PendingOutpostCommands(f.ctx, "edge-cloud")
		must(err)
		if len(pulled) != 0 {
			t.Errorf("%s: the platform's outpost pulled %+v, want nothing", when, pulled)
		}
	}

	// The panel's editor types D-9 on the panel.
	editor := f.user("panel-2-operator", grant{role: "operator", scopeKind: "component", scopeID: f.ids["panel-2"]})
	f.c.do(editor, http.MethodPut, "/components/panel-2/properties/ucc-room-id", map[string]any{"value": "D-9"}, http.StatusOK)
	nothingReaches("typed", editor)

	// The same operator pushes D-9 as the panel's own reading.
	f.c.do(editor, http.MethodPost, "/telemetry:push", map[string]any{
		"owner":      map[string]any{"kind": "component", "ref": "panel-2"},
		"properties": []map[string]any{{"name": "ucc-room-id", "value": "D-9"}},
	}, http.StatusAccepted)
	waitFor(t, "the pushed room id", func() bool {
		return f.count(`select count(*) from match_value where owner_id = $1 and not declared and value = 'D-9'`, f.ids["panel-2"]) == 1
	})
	nothingReaches("pushed", editor)

	// The record waits in Approvals, for someone who may update the platform:
	// not the panel's operator.
	var mine approvalsList
	must(json.Unmarshal(f.c.do(editor, http.MethodGet, "/approvals", nil, http.StatusOK), &mine))
	if len(mine.Approvals) != 0 {
		t.Errorf("the panel's operator reads %+v, want nothing", mine)
	}
	var list approvalsList
	must(json.Unmarshal(f.c.do(f.owner, http.MethodGet, "/approvals?kind=typed_match", nil, http.StatusOK), &list))
	if len(list.Approvals) != 1 || list.Approvals[0].Subject.Name != "D-9" || len(list.Approvals[0].Choices) != 1 ||
		list.Approvals[0].Choices[0].Name != "panel-2" || !list.Approvals[0].CanApprove {
		t.Fatalf("the owner reads %+v, want D-9 waiting to link to panel-2", list)
	}

	// The owner approves it: the link stands, and D-9's values reach the panel.
	var res approvalResults
	must(json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/approvals:approve", map[string]any{"items": []map[string]any{{"id": list.Approvals[0].ID}}}, http.StatusOK), &res))
	if len(res.Results) != 1 || res.Results[0].Outcome != "approved" || res.Results[0].RelationshipID == "" {
		t.Fatalf("approving D-9: %+v", res)
	}
	if n := links(); n != 1 {
		t.Errorf("after the approval %d links from D-9 to the panel, want one", n)
	}
	if o := ownerOfD9(); o != f.ids["panel-2"] {
		t.Errorf("after the approval what the platform reports on D-9 lands on %q, want the panel", o)
	}
}
