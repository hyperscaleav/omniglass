package api_test

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/jackc/pgx/v5"
)

// A display power cycled through the PDU outlet that feeds it, over HTTP
// (#3634): it needs command:issue on the display and on the PDU, tells only
// a reader of the PDU which one it is, and is refused with one plain sentence
// when the outlet cannot be cycled.
func TestPowerCycleOverHTTP(t *testing.T) {
	t.Parallel()
	f := newRelationshipE2E(t)
	gw, err := storage.NewPG(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(f.ctx) })
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(f.ctx, sql, args...); err != nil {
			t.Fatalf("%v\n%s", err, sql)
		}
	}
	for _, c := range []string{"pdu-1", "pdu-2", "display-1"} {
		f.component(c, f.display)
		f.ids[c] = entityID(t, f.c, f.owner, "/components", c)
	}
	exec(`update component set label = name`)
	all := scope.Set{All: true}
	if _, err := gw.CreateOutpost(f.ctx, "", storage.OutpostSpec{Name: "edge-pdu"}, all, all); err != nil {
		t.Fatal(err)
	}
	for name, spec := range map[string]string{
		"pdu-reader": `{"version": 1, "transport": "http", "inputs": [{"name": "host", "kind": "string", "required": true}],
			"polls": [{"name": "outlets", "schedule": {"every": "30s"}, "request": {"path": "/outlets"}, "records": "outlets", "row": "outlet",
				"instance": {"jsonpath": "id"}, "emits": [{"name": "outlet-state", "extract": {"jsonpath": "state"}}]}]}`,
		"pdu-api": `{"version": 1, "transport": "https", "inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "tls-mode", "kind": "string", "default": "pin"}],
			"commands": [{"command_type": "set-outlet", "request": {"method": "POST", "path": "/api/outlets/state", "body": {"outlet": "${arg.outlet}", "state": "${arg.state}"}}}],
			"provides": [{"type": "power", "instances": "outlets", "values": ["outlet-state"], "state": {"key": "outlet-state", "off": ["off"]},
				"operations": {"power-cycle": {"command": "set-outlet", "outlet": "$instance", "state": "reboot"}}}]}`,
	} {
		if _, err := gw.CreateDriver(f.ctx, "", storage.Driver{Name: name, Label: name, Version: "1.0.0", Spec: []byte(spec)}); err != nil {
			t.Fatal(err)
		}
		d, c, o := name, "pdu-1", "edge-pdu"
		if _, err := gw.CreateEndpoint(f.ctx, "", storage.EndpointSpec{Driver: &d, Component: &c, Outpost: &o, Inputs: map[string]string{"host": "10.20.9.71"}}, all); err != nil {
			t.Fatal(err)
		}
	}
	exec(`insert into power_relationship (upstream_component_id, upstream_instance, downstream_component_id, by) values ($1, '3', $2, 'hand')`, f.ids["pdu-1"], f.ids["display-1"])
	cycle := map[string]any{"command_type": "power-cycle"}
	const issue = "/components/display-1/commands:issue"
	on := func(role, component string) grant {
		return grant{role: role, scopeKind: "component", scopeID: f.ids[component]}
	}

	// One end is not enough, and what each is told is only what it may know.
	displayOnly := f.user("display-commander", on("operator", "display-1"))
	if st, raw := f.c.send(displayOnly, http.MethodPost, issue, cycle); st != http.StatusForbidden || strings.Contains(string(raw), "pdu-1") {
		t.Errorf("commanding the display alone = %d %s, want a 403 that does not name the PDU", st, raw)
	}
	pduOnly := f.user("pdu-commander", on("operator", "pdu-1"))
	st, raw := f.c.send(pduOnly, http.MethodPost, issue, cycle)
	missing, none := f.c.send(pduOnly, http.MethodPost, "/components/no-such/commands:issue", cycle)
	if st != http.StatusNotFound || missing != st || string(raw) != string(none) {
		t.Errorf("commanding the PDU alone = %d %s, want the 404 an unknown component gets (%s)", st, raw, none)
	}
	readsAll := f.user("display-commander-reads-all", on("operator", "display-1"), grant{role: "viewer", scopeKind: "all"})
	if st, raw := f.c.send(readsAll, http.MethodPost, issue, cycle); st != http.StatusForbidden || !strings.Contains(string(raw), "pdu-1") {
		t.Errorf("reading the PDU without commanding it = %d %s, want a 403 naming it", st, raw)
	}
	both := f.user("both-commander", on("operator", "display-1"), on("operator", "pdu-1"))

	// The console asks which cycles the display has before it offers one
	// (#3753): the same permissions, and a caller who may not command the PDU
	// reads why instead of an offer.
	exec(`update component set label = 'Power Conditioner' where id = $1::uuid`, f.ids["pdu-1"])
	const derived = "/components/display-1/commands:derived"
	type derivedWire struct {
		Component string `json:"component"`
		Commands  []struct {
			CommandType    string `json:"command_type"`
			Label          string `json:"label"`
			RelationshipID string `json:"relationship_id"`
			Via            struct {
				Component   string `json:"component"`
				ComponentID string `json:"component_id"`
			} `json:"via"`
			Noun     string `json:"noun"`
			Instance string `json:"instance"`
			Allowed  bool   `json:"allowed"`
			Reason   string `json:"reason"`
		} `json:"commands"`
	}
	var offered derivedWire
	mustJSON(t, f.c.do(both, http.MethodGet, derived, nil, http.StatusOK), &offered)
	if len(offered.Commands) != 1 || offered.Component != "display-1" {
		t.Fatalf("the cycles of a display with both grants = %+v", offered)
	}
	if c := offered.Commands[0]; c.CommandType != "power-cycle" || c.Label != "Power cycle through Power Conditioner, outlet 3" || c.Via.Component != "pdu-1" ||
		c.Via.ComponentID != f.ids["pdu-1"] || c.Noun != "outlet" || c.Instance != "3" || c.Allowed || !strings.Contains(c.Reason, "never reported") || c.RelationshipID == "" {
		t.Errorf("the offered cycle before the PDU lists its outlets = %+v, want it said no, with why", c)
	}
	offered = derivedWire{}
	mustJSON(t, f.c.do(readsAll, http.MethodGet, derived, nil, http.StatusOK), &offered)
	if len(offered.Commands) != 1 || offered.Commands[0].Allowed || !strings.Contains(offered.Commands[0].Reason, "Power Conditioner") {
		t.Errorf("the cycles for a caller who reads the PDU but may not command it = %+v, want one with a reason", offered)
	}
	if raw := f.c.do(displayOnly, http.MethodGet, derived, nil, http.StatusOK); strings.Contains(string(raw), "pdu-1") || strings.Contains(string(raw), f.ids["pdu-1"]) {
		t.Errorf("the cycles for a caller who may not read the PDU name it: %s", raw)
	}
	viewer := f.user("display-viewer", grant{role: "viewer", scopeKind: "all"})
	if st, raw := f.c.send(viewer, http.MethodGet, derived, nil); st != http.StatusForbidden {
		t.Errorf("the cycles for a caller who may command nothing = %d %s, want a 403", st, raw)
	}
	if st, raw := f.c.send(pduOnly, http.MethodGet, derived, nil); st != http.StatusNotFound {
		t.Errorf("the cycles of a display the caller cannot read = %d %s, want a 404", st, raw)
	}

	// An outlet the PDU never listed is not one it can cycle.
	if st, raw := f.c.send(both, http.MethodPost, issue, cycle); st != http.StatusConflict || !strings.Contains(string(raw), "never reported") {
		t.Errorf("before the PDU lists its outlets = %d %s, want a 409 saying it never reported it", st, raw)
	}
	exec(`insert into table_read (endpoint_id, function_name, read_at) select e.id, 'outlets', now() from endpoint e where e.component = $1::uuid and e.transport = 'http'`, f.ids["pdu-1"])
	exec(`insert into table_instance (endpoint_id, function_name, instance, last_observed_at) select e.id, 'outlets', '3', now() from endpoint e where e.component = $1::uuid and e.transport = 'http'`, f.ids["pdu-1"])
	offered = derivedWire{}
	mustJSON(t, f.c.do(both, http.MethodGet, derived, nil, http.StatusOK), &offered)
	if len(offered.Commands) != 1 || !offered.Commands[0].Allowed || offered.Commands[0].Reason != "" {
		t.Errorf("the cycle once the PDU has listed the outlet = %+v, want it allowed", offered)
	}

	// Both ends: it is sent, and says through what.
	var sent routedWire
	mustJSON(t, f.c.do(both, http.MethodPost, issue, cycle, http.StatusOK), &sent)
	if sent.CommandType != "power-cycle" || sent.Component != "display-1" || sent.Status != "issued" || sent.Outpost != "edge-pdu" || sent.Driver != "pdu-api" ||
		string(sent.Intended) != `"on"` || sent.Settlement != "pending" ||
		sent.Via == nil || sent.Via.Component != "pdu-1" || sent.Via.Label != "Power Conditioner" || sent.Via.ComponentID != f.ids["pdu-1"] || sent.Via.RelationshipType != "power" || sent.Via.Hidden {
		t.Errorf("the cycle = %+v via %+v", sent, sent.Via)
	}
	// A reader of the display alone sees the command and nothing of the PDU.
	body := f.c.do(displayOnly, http.MethodGet, "/components/display-1/commands", nil, http.StatusOK)
	for _, secret := range []string{"pdu-1", "edge-pdu", f.ids["pdu-1"]} {
		if strings.Contains(string(body), secret) {
			t.Errorf("the list for someone who may not read the PDU holds %q: %s", secret, body)
		}
	}

	// Cutting an outlet cuts everything on it: another component on outlet 3
	// refuses the cycle, which says the way forward and names only what the
	// caller may read.
	f.component("codec-9", f.display)
	f.ids["codec-9"] = entityID(t, f.c, f.owner, "/components", "codec-9")
	sharer := ""
	if err := conn.QueryRow(f.ctx, `insert into power_relationship (upstream_component_id, upstream_instance, downstream_component_id, by) values ($1, '3', $2, 'hand') returning id::text`,
		f.ids["pdu-1"], f.ids["codec-9"]).Scan(&sharer); err != nil {
		t.Fatal(err)
	}
	if st, raw := f.c.send(both, http.MethodPost, issue, cycle); st != http.StatusConflict || !strings.Contains(string(raw), "something else you cannot see") ||
		!strings.Contains(string(raw), "page") || !strings.Contains(string(raw), "out of date") || strings.Contains(string(raw), "codec-9") {
		t.Errorf("a cycle of an outlet that also feeds a component the caller cannot read = %d %s, want a 409 that hides it and says the way forward", st, raw)
	}
	exec(`update power_relationship set ended_at = now() where id = $1::uuid`, sharer)

	// Two supplies are not ours to choose between, and a PDU that is out cannot send.
	second := ""
	if err := conn.QueryRow(f.ctx, `insert into power_relationship (upstream_component_id, upstream_instance, downstream_component_id, by) values ($1, '1', $2, 'hand') returning id::text`,
		f.ids["pdu-2"], f.ids["display-1"]).Scan(&second); err != nil {
		t.Fatal(err)
	}
	if st, raw := f.c.send(both, http.MethodPost, issue, cycle); st != http.StatusConflict || !strings.Contains(string(raw), "more than one power supply") {
		t.Errorf("a display on two supplies = %d %s, want a 409 saying so", st, raw)
	}
	exec(`update power_relationship set ended_at = now() where id = $1::uuid`, second)
	if _, err := gw.RaiseAlarm(f.ctx, "", "pdu-1", storage.AlarmSpec{Severity: "high", Message: "the PDU is out"}); err != nil {
		t.Fatal(err)
	}
	if st, raw := f.c.send(both, http.MethodPost, issue, cycle); st != http.StatusConflict || !strings.Contains(string(raw), "open outage alarm") {
		t.Errorf("a cycle while the PDU is out = %d %s, want a 409 saying so", st, raw)
	}
}

// A command read says which kind of relationship it went through: the
// generated spec lists both.
func TestACommandSaysWhichRelationshipItWentThrough(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../api/openapi.json")
	if err != nil {
		t.Fatalf("read openapi.json (run make gen): %v", err)
	}
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]struct {
					Enum []string `json:"enum"`
				} `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	got := doc.Components.Schemas["CommandVia"].Properties["relationship_type"].Enum
	if len(got) != 2 || got[0] != "management" || got[1] != "power" {
		t.Errorf("CommandVia.relationship_type lists %v, want management and power", got)
	}
}
