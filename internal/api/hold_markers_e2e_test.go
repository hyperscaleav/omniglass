package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// What a hold set reads beside the relationships themselves (#1648), and who
// may make one it follows.

type dependencyE2E struct {
	*staffingFixture
	ids map[string]string
}

// newDependencyE2E is a PDU, a codec on its outlet, a touch panel the codec
// hosts, and a role that reads and writes components, inserted before the
// first request builds the role index.
func newDependencyE2E(t *testing.T) *dependencyE2E {
	f := &dependencyE2E{staffingFixture: newStaffingFixture(t), ids: map[string]string{}}
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if _, err := conn.Exec(f.ctx, `insert into role (name, official, permissions, inherits) values ('dependency-editor', false, '{"component:read,update"}', '{}')`); err != nil {
		t.Fatalf("insert role: %v", err)
	}
	conn.Close(f.ctx)
	for _, c := range []string{"pdu-1", "codec-1", "panel-1"} {
		f.component(c, f.display)
		f.ids[c] = entityID(t, f.c, f.owner, "/components", c)
	}
	return f
}

// relate makes a relationship as tok, and wants the status.
func (f *dependencyE2E) relate(tok, relType, upstream, instance, downstream string, want int) string {
	f.t.Helper()
	return string(f.c.do(tok, http.MethodPost, "/relationships", joinBody(relType, upstream, instance, downstream), want))
}

// upstreams is what a component is the downstream of, as tok reads it.
func (f *dependencyE2E) upstreams(tok, component string) []relationshipWire {
	f.t.Helper()
	var l relationshipListWire
	if err := json.Unmarshal(f.c.do(tok, http.MethodGet, "/components/"+component+"/relationships", nil, http.StatusOK), &l); err != nil {
		f.t.Fatalf("decode relationships: %v", err)
	}
	var out []relationshipWire
	for _, r := range l.Relationships {
		if r.Downstream == component {
			out = append(out, r)
		}
	}
	return out
}

// A power relationship lets a command on the upstream cut the downstream's
// power, so making one needs update on both ends. The retired dependency route asked for it on the downstream
// alone. A host relationship, which the downstream alone can say, needs read
// on the upstream.
func TestPowerNeedsUpdateOnBothEndsOverHTTP(t *testing.T) {
	t.Parallel()
	f := newDependencyE2E(t)
	codecOnly := userWithGrants(t, f.ctx, f.dsn, "codec-only",
		[]grant{{role: "dependency-editor", scopeKind: "component", scopeID: f.ids["codec-1"]}})
	readsAll := userWithGrants(t, f.ctx, f.dsn, "codec-editor-reads-all",
		[]grant{{role: "dependency-editor", scopeKind: "component", scopeID: f.ids["codec-1"]}, {role: "viewer", scopeKind: "all"}})

	if raw := f.relate(codecOnly, "power", "pdu-1", "1", "codec-1", http.StatusNotFound); strings.Contains(raw, f.ids["pdu-1"]) {
		t.Errorf("an upstream outside read = %s, want it not told apart from one that is not there", raw)
	}
	if raw := f.relate(readsAll, "power", "pdu-1", "1", "codec-1", http.StatusForbidden); !strings.Contains(raw, "the upstream component is outside the component:update scope") {
		t.Errorf("update on the downstream alone = %s, want the upstream named", raw)
	}
	if raw := f.relate(readsAll, "power", "codec-1", "1", "panel-1", http.StatusForbidden); !strings.Contains(raw, "the downstream component is outside the component:update scope") {
		t.Errorf("update on the upstream alone = %s, want the downstream named", raw)
	}
	f.relate(readsAll, "host", "panel-1", "", "codec-1", http.StatusCreated)
}

// The two markers a hold set reads ride the API: an endpoint's out_of_band
// flag and a disruptive command type's power_outlet_param, which a type that
// is not disruptive cannot carry.
func TestHoldMarkersOverHTTP(t *testing.T) {
	t.Parallel()
	f := newDependencyE2E(t)
	var ep struct {
		ID        string `json:"id"`
		OutOfBand bool   `json:"out_of_band"`
	}
	if err := json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/endpoints", map[string]any{
		"transport": "http", "component": "codec-1", "out_of_band": true, "params": map[string]any{"target": "127.0.0.1:1"},
	}, http.StatusCreated), &ep); err != nil {
		t.Fatalf("decode endpoint: %v", err)
	}
	if !ep.OutOfBand {
		t.Fatalf("endpoint create = %+v, want out_of_band", ep)
	}
	json.Unmarshal(f.c.do(f.owner, http.MethodPatch, "/endpoints/"+ep.ID, map[string]any{"out_of_band": false}, http.StatusOK), &ep)
	if ep.OutOfBand {
		t.Fatalf("endpoint patch = %+v, want out_of_band cleared", ep)
	}
	json.Unmarshal(f.c.do(f.owner, http.MethodPatch, "/endpoints/"+ep.ID, map[string]any{"out_of_band": true}, http.StatusOK), &ep)
	if !ep.OutOfBand {
		t.Fatalf("endpoint patch = %+v, want out_of_band set again", ep)
	}

	var ct struct {
		PowerOutletParam string `json:"power_outlet_param"`
	}
	json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/command-types", map[string]any{
		"name": "outlet-cycle", "disruptive": true, "quiet_seconds": 10, "hold_seconds": 60, "power_outlet_param": "outlet",
	}, http.StatusCreated), &ct)
	if ct.PowerOutletParam != "outlet" {
		t.Fatalf("command type create = %+v, want power_outlet_param outlet", ct)
	}
	if raw := f.c.do(f.owner, http.MethodPost, "/command-types", map[string]any{
		"name": "outlet-set", "power_outlet_param": "outlet",
	}, http.StatusUnprocessableEntity); !strings.Contains(string(raw), "disruptive") {
		t.Fatalf("power marker on a non-disruptive type = %s, want a 422 naming disruptive", raw)
	}
	// The cleared marker is omitted on the wire, so decode into a fresh value.
	ct.PowerOutletParam = ""
	json.Unmarshal(f.c.do(f.owner, http.MethodPatch, "/command-types/local/outlet-cycle", map[string]any{"power_outlet_param": ""}, http.StatusOK), &ct)
	if ct.PowerOutletParam != "" {
		t.Fatalf("command type patch = %+v, want the marker cleared", ct)
	}
}
