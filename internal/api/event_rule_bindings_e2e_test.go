package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

type bindingResp struct {
	ID        string `json:"id"`
	Point     string `json:"point"`
	Address   string `json:"address"`
	Official  bool   `json:"official"`
	Overrides struct {
		Enabled  *bool   `json:"enabled"`
		Severity *string `json:"severity"`
	} `json:"overrides"`
}

type effectiveResp struct {
	EventRules []struct {
		Rule     string `json:"rule"`
		Severity string `json:"severity"`
		Enabled  bool   `json:"enabled"`
		Fields   map[string]struct {
			From string `json:"from"`
		} `json:"fields"`
		BoundVia []string `json:"bound_via"`
	} `json:"event_rules"`
}

// TestEventRuleBindingAPI drives every binding route as each kind of caller
// (#3252): a rule:read holder lists bindings and effective rules; binding to
// a component takes component:update over it (an operator scoped to one site
// binds there and nowhere else), to a product product:update, to a
// transport rule:update; a binding that does not fit is a 422 naming the
// key, a duplicate a 409, a shipped binding refuses a delete (409) and takes
// an override; every write is audited.
func TestEventRuleBindingAPI(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	ownerTok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	all := scope.Set{All: true}
	var compA string
	for _, site := range []string{"bind-site-a", "bind-site-b"} {
		if _, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: site, LocationType: "campus"}, all, all); err != nil {
			t.Fatal(err)
		}
		s := site
		comp, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: site + "-c", LocationName: &s}, all, all, all, all, all)
		if err != nil {
			t.Fatal(err)
		}
		if compA == "" {
			compA = comp.ID
		}
	}
	viewer := setupAllViewer(t, ctx, dsn, "binding-viewer")
	// An operator over one component: it binds rules there and nowhere else.
	operator := setupScopedUser(t, ctx, dsn, "binding-operator", grantSpec{role: "operator", scopeKind: "component", scopeID: compA})
	for _, rule := range []map[string]any{
		{"name": "bind-me", "sample_key": "endpoint-reachable", "fire_criteria": map[string]any{"op": "eq", "value": "down"},
			"severity": "high", "fire_event_type": "rule-fired"},
		{"name": "lamp-me", "sample_key": "lamp-state", "fire_criteria": map[string]any{"op": "eq", "value": "failed"},
			"fire_event_type": "rule-fired"},
	} {
		c.do(ownerTok, http.MethodPost, "/event-rules", rule, http.StatusCreated)
	}
	const bindings = "/event-rules/local/bind-me/bindings"

	// Writing a binding takes the point's own write permission.
	c.do(viewer, http.MethodPost, bindings, map[string]any{"component": "bind-site-a-c"}, http.StatusForbidden)
	c.do(operator, http.MethodPost, bindings, map[string]any{"product": "generic-device"}, http.StatusForbidden)
	c.do(operator, http.MethodPost, bindings, map[string]any{"transport": "tcp"}, http.StatusForbidden)
	// A component binding is scoped: the operator binds its own component
	// and cannot reach another.
	var made bindingResp
	if err := json.Unmarshal(c.do(operator, http.MethodPost, bindings, map[string]any{"component": "bind-site-a-c", "severity": "warning"},
		http.StatusCreated), &made); err != nil {
		t.Fatal(err)
	}
	if made.Point != "component" || made.Address != "component:bind-site-a-c" || made.Overrides.Severity == nil || *made.Overrides.Severity != "warning" {
		t.Fatalf("made %+v", made)
	}
	c.do(operator, http.MethodPost, bindings, map[string]any{"component": "bind-site-b-c"}, http.StatusUnprocessableEntity)
	c.do(operator, http.MethodPost, bindings, map[string]any{"component": "bind-site-a-c"}, http.StatusConflict)

	// An admin over one component holds product:update, yet a product
	// binding reaches past its scope: refused, as is a transport binding.
	scopedAdmin := setupScopedUser(t, ctx, dsn, "binding-admin", grantSpec{role: "admin", scopeKind: "component", scopeID: compA})
	c.do(scopedAdmin, http.MethodPost, bindings, map[string]any{"product": "generic-device"}, http.StatusForbidden)
	c.do(scopedAdmin, http.MethodPost, "/event-rules/builtin/reachability-lost/bindings", map[string]any{"transport": "telnet"}, http.StatusForbidden)

	// The owner binds the product; one point, once; a binding that does not
	// fit names the key, a transport's as a product's.
	c.do(ownerTok, http.MethodPost, bindings, map[string]any{"product": "generic-device"}, http.StatusCreated)
	c.do(ownerTok, http.MethodPost, bindings, map[string]any{"product": "generic-device"}, http.StatusConflict)
	c.do(ownerTok, http.MethodPost, bindings, map[string]any{"product": "generic-device", "component": "bind-site-a-c"}, http.StatusUnprocessableEntity)
	if body := c.do(ownerTok, http.MethodPost, "/event-rules/local/lamp-me/bindings", map[string]any{"product": "generic-device"},
		http.StatusUnprocessableEntity); !strings.Contains(string(body), "lamp-state") {
		t.Errorf("an unfit binding's refusal does not name the key: %s", body)
	}
	if body := c.do(ownerTok, http.MethodPost, "/event-rules/local/lamp-me/bindings", map[string]any{"transport": "tcp"},
		http.StatusUnprocessableEntity); !strings.Contains(string(body), "lamp-state") {
		t.Errorf("an unfit transport binding's refusal does not name the key: %s", body)
	}

	// Every rule:read holder lists the bindings; a component binding only on
	// a component the caller reads.
	var list struct {
		Bindings []bindingResp `json:"bindings"`
	}
	if err := json.Unmarshal(c.do(viewer, http.MethodGet, bindings, nil, http.StatusOK), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Bindings) != 2 {
		t.Fatalf("the viewer lists %d bindings, want the product's and the component's", len(list.Bindings))
	}

	// An override: null inherits again; the point's permission gates it.
	c.do(operator, http.MethodPatch, bindings+"/product:generic-device", map[string]any{"enabled": false}, http.StatusForbidden)
	c.do(scopedAdmin, http.MethodPatch, bindings+"/product:generic-device", map[string]any{"enabled": false}, http.StatusForbidden)
	c.do(scopedAdmin, http.MethodDelete, bindings+"/product:generic-device", nil, http.StatusForbidden)
	var patched bindingResp
	if err := json.Unmarshal(c.do(operator, http.MethodPatch, bindings+"/component:bind-site-a-c", map[string]any{"severity": nil, "enabled": false},
		http.StatusOK), &patched); err != nil {
		t.Fatal(err)
	}
	if patched.Overrides.Severity != nil || patched.Overrides.Enabled == nil || *patched.Overrides.Enabled {
		t.Fatalf("patched %+v, want the severity inherited and the rule disabled there", patched)
	}

	// The effective reads mark each field's source.
	var eff effectiveResp
	if err := json.Unmarshal(c.do(operator, http.MethodGet, "/components/bind-site-a-c/event-rules", nil, http.StatusOK), &eff); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range eff.EventRules {
		if e.Rule == "bind-me" {
			found = true
			if e.Enabled || e.Fields["enabled"].From != "component" || e.Fields["severity"].From != "rule" {
				t.Errorf("bind-me on bind-site-a-c: %+v", e)
			}
		}
	}
	if !found {
		t.Error("bind-me is not among bind-site-a-c's effective rules")
	}
	c.do(operator, http.MethodGet, "/components/bind-site-b-c/event-rules", nil, http.StatusNotFound)
	c.do(viewer, http.MethodGet, "/products/builtin/generic-device/event-rules", nil, http.StatusOK)

	// A shipped binding refuses a delete and takes an override; the operator
	// cannot touch a transport binding at all.
	c.do(ownerTok, http.MethodDelete, "/event-rules/builtin/reachability-lost/bindings/transport:tcp", nil, http.StatusConflict)
	c.do(operator, http.MethodPatch, "/event-rules/builtin/reachability-lost/bindings/transport:tcp", map[string]any{"enabled": false}, http.StatusForbidden)
	c.do(ownerTok, http.MethodPatch, "/event-rules/builtin/reachability-lost/bindings/transport:tcp", map[string]any{"enabled": false}, http.StatusOK)
	c.do(ownerTok, http.MethodPatch, "/event-rules/builtin/reachability-lost", map[string]any{"label": "x"}, http.StatusConflict)

	// A rule edit its bindings would no longer fit is refused, naming the
	// first: the component's point reports no room-temperature (#3329), and
	// the product's override criteria would no longer compile under it.
	c.do(ownerTok, http.MethodPatch, bindings+"/product:generic-device", map[string]any{"fire_criteria": map[string]any{"expr": `value == "gone"`}}, http.StatusOK)
	if body := c.do(ownerTok, http.MethodPatch, "/event-rules/local/bind-me", map[string]any{"sample_key": "room-temperature",
		"fire_criteria": map[string]any{"expr": "value > 30.0"}}, http.StatusUnprocessableEntity); !strings.Contains(string(body), "component bind-site-a-c") {
		t.Errorf("a rule edit its bindings no longer fit: %s, want the binding named", body)
	}
	c.do(ownerTok, http.MethodPatch, bindings+"/product:generic-device", map[string]any{"fire_criteria": map[string]any{}}, http.StatusOK)

	c.do(operator, http.MethodDelete, bindings+"/component:bind-site-a-c", nil, http.StatusNoContent)
	c.do(operator, http.MethodDelete, bindings+"/component:bind-site-a-c", nil, http.StatusNotFound)
	c.do(ownerTok, http.MethodDelete, bindings+"/product:generic-device", nil, http.StatusNoContent)

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var audited int
	if err := conn.QueryRow(ctx, `select count(*) from audit_log where resource = 'component_event_rule_binding'`).Scan(&audited); err != nil {
		t.Fatal(err)
	}
	if audited != 8 {
		t.Errorf("%d binding audit rows, want 8 (two creates, four overrides, two deletes)", audited)
	}
}
