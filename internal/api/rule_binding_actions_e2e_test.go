package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The rule binding reads tell a client which binding is the entity's own, and
// the console's views of them what the caller may do (#3257), so the console never matches a binding by
// a name two placements share and never offers a write the server refuses.
// Two components named twin stand in two rooms: each reads only its own
// binding as here_binding_id, and every binding carries its point's uuid.
// Each view's actions are the write path's own checks: an operator over one
// room's component may bind there and nowhere else, and a custom all-scope
// role holding rule:read and product:update but no component:update may not
// bind at a product, whose binding reaches every component of it.
func TestRuleBindingReadsNameTheirPointAndTheCallersActions(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	// The custom role is in place before the handler reads the role set.
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `insert into role (name, official, permissions, inherits) values ('product-binder', false, $1, '{}')`,
		[]string{"*:read", "product:update"}); err != nil {
		t.Fatal(err)
	}
	conn.Close(ctx)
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
	product := "generic-device"
	twins := map[string]string{}
	for _, room := range []string{"twin-room-a", "twin-room-b"} {
		if _, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: room, LocationType: "campus"}, all, all); err != nil {
			t.Fatal(err)
		}
		r := room
		comp, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "twin", LocationName: &r, ProductName: &product}, all, all, all, all, all)
		if err != nil {
			t.Fatal(err)
		}
		twins[room] = comp.ID
	}
	a, b := twins["twin-room-a"], twins["twin-room-b"]
	c.do(ownerTok, http.MethodPost, "/event-rules", map[string]any{"name": "twin-rule", "sample_key": "endpoint-reachable",
		"fire_criteria": map[string]any{"op": "eq", "value": "down"}, "severity": "high", "fire_event_type": "rule-fired"}, http.StatusCreated)
	const bindings = "/event-rules/local/twin-rule/bindings"
	const bindingsView = "/views" + bindings
	c.do(ownerTok, http.MethodPost, bindings, map[string]any{"product": product}, http.StatusCreated)
	var mine struct {
		ID      string   `json:"id"`
		PointID string   `json:"point_id"`
		Actions []string `json:"actions"`
	}
	if err := json.Unmarshal(c.do(ownerTok, http.MethodPost, bindings, map[string]any{"component": a, "severity": "warning"}, http.StatusCreated), &mine); err != nil {
		t.Fatal(err)
	}
	// The public route is a plain resource: the point's uuid, no UI hints.
	if mine.PointID != a || mine.Actions != nil {
		t.Fatalf("the twin in room a's binding names point %q with actions %v, want %s and no actions", mine.PointID, mine.Actions, a)
	}

	type effective struct {
		EventRules []struct {
			Rule          string `json:"rule"`
			Severity      string `json:"severity"`
			HereBindingID string `json:"here_binding_id"`
		} `json:"event_rules"`
		Actions []string `json:"actions"`
	}
	read := func(tok, path string) effective {
		t.Helper()
		var e effective
		if err := json.Unmarshal(c.do(tok, http.MethodGet, path, nil, http.StatusOK), &e); err != nil {
			t.Fatal(err)
		}
		return e
	}
	here := func(e effective) (string, string) {
		for _, r := range e.EventRules {
			if r.Rule == "twin-rule" {
				return r.HereBindingID, r.Severity
			}
		}
		t.Fatal("twin-rule is not in the read")
		return "", ""
	}
	if id, sev := here(read(ownerTok, "/views/components/"+a+"/event-rules")); id != mine.ID || sev != "warning" {
		t.Errorf("the twin in room a reads here binding %q at %s, want %s at warning", id, sev, mine.ID)
	}
	if id, sev := here(read(ownerTok, "/views/components/"+b+"/event-rules")); id != "" || sev != "high" {
		t.Errorf("the twin in room b reads here binding %q at %s, want none (its rule through the product) at high", id, sev)
	}
	var list struct {
		Bindings []struct {
			Binding struct {
				Point   string `json:"point"`
				PointID string `json:"point_id"`
			} `json:"binding"`
			Actions []string `json:"actions"`
		} `json:"bindings"`
		BindPoints []string `json:"bind_points"`
	}
	if err := json.Unmarshal(c.do(ownerTok, http.MethodGet, bindingsView, nil, http.StatusOK), &list); err != nil {
		t.Fatal(err)
	}
	for _, bd := range list.Bindings {
		if bd.Binding.PointID == "" {
			t.Errorf("a %s binding carries no point uuid", bd.Binding.Point)
		}
	}
	if !slices.Equal(list.BindPoints, []string{"product", "component", "transport"}) {
		t.Errorf("the owner may bind at %v, want product, component and transport", list.BindPoints)
	}

	// An operator over the twin in room a, reading the fleet: it may bind
	// at that twin, not at the other, and at no product.
	operator := setupScopedUser(t, ctx, dsn, "twin-operator", grantSpec{role: "viewer", scopeKind: "all"},
		grantSpec{role: "operator", scopeKind: "component", scopeID: a})
	if got := read(operator, "/views/components/"+a+"/event-rules").Actions; !slices.Equal(got, []string{"bind"}) {
		t.Errorf("the operator over room a's twin may %v there, want bind", got)
	}
	if got := read(operator, "/views/components/"+b+"/event-rules").Actions; len(got) != 0 {
		t.Errorf("the operator over room a's twin may %v at room b's, want nothing", got)
	}
	if got := read(operator, "/views/products/builtin/"+product+"/event-rules").Actions; len(got) != 0 {
		t.Errorf("the operator may %v at a product, want nothing", got)
	}
	// Every rule kind answers by the same helpers: the calc reads too.
	if got := read(operator, "/views/components/"+a+"/calc-rules").Actions; !slices.Equal(got, []string{"bind"}) {
		t.Errorf("the operator over room a's twin may %v with its calc rules, want bind", got)
	}
	if got := read(operator, "/views/components/"+b+"/calc-rules").Actions; len(got) != 0 {
		t.Errorf("the operator over room a's twin may %v with room b's calc rules, want nothing", got)
	}
	list.Bindings = nil
	if err := json.Unmarshal(c.do(operator, http.MethodGet, bindingsView, nil, http.StatusOK), &list); err != nil {
		t.Fatal(err)
	}
	for _, bd := range list.Bindings {
		want := []string{}
		if bd.Binding.PointID == a {
			want = []string{"update", "delete"}
		}
		if !slices.Equal(bd.Actions, want) {
			t.Errorf("the operator's actions on the %s binding are %v, want %v", bd.Binding.Point, bd.Actions, want)
		}
	}
	if !slices.Equal(list.BindPoints, []string{"component"}) {
		t.Errorf("the operator may bind at %v, want component", list.BindPoints)
	}

	// A custom all-scope role with rule:read and product:update, and no
	// component:update: a product binding reaches every component of it,
	// so the server refuses it, and the read says so.
	binder := setupScopedUser(t, ctx, dsn, "product-binder", grantSpec{role: "product-binder", scopeKind: "all"})
	if got := read(binder, "/views/products/builtin/"+product+"/event-rules").Actions; len(got) != 0 {
		t.Errorf("rule:read and product:update without component:update may %v at a product, want nothing", got)
	}
	c.do(binder, http.MethodPost, "/event-rules/local/twin-rule/bindings", map[string]any{"product": "generic-app"}, http.StatusForbidden)
}

// The bind picker is offered only the points a rule fits (#3257), by the fit
// its bind takes: a calc rule reading tcp-connect-time, which only some
// probes land, is offered the product whose component answers tcp and never
// the one whose component answers only snmp, which its bind refuses.
func TestABindIsOfferedOnlyWhereTheRuleFits(t *testing.T) {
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
	ids := map[string]string{}
	for _, tr := range []string{"tcp", "snmp"} {
		p, err := gw.CreateProduct(ctx, "", storage.Product{Name: "fit-" + tr})
		if err != nil {
			t.Fatal(err)
		}
		name := p.Name
		comp, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "fit-" + tr + "-1", ProductName: &name}, all, all, all, all, all)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: tr, Component: &comp.ID, Params: []byte(`{"target":"127.0.0.1:1"}`)}, all); err != nil {
			t.Fatal(err)
		}
		ids["product "+tr], ids["component "+tr] = p.ID, comp.ID
	}
	c.do(ownerTok, http.MethodPost, "/metric-types", map[string]any{"name": "slowest-connect-ms", "data_type": "float"}, http.StatusCreated)
	c.do(ownerTok, http.MethodPost, "/calc-rules", map[string]any{"name": "slowest-connect", "inputs": []map[string]any{{"alias": "t", "key": "tcp-connect-time"}},
		"reduce": map[string]any{"expr": "max(t)"}, "output_key": "slowest-connect-ms"}, http.StatusCreated)
	options := func(point string) []string {
		t.Helper()
		var out struct {
			IDs []string `json:"ids"`
		}
		if err := json.Unmarshal(c.do(ownerTok, http.MethodGet, "/views/calc-rules/local/slowest-connect/bind-options?point="+point, nil, http.StatusOK), &out); err != nil {
			t.Fatal(err)
		}
		return out.IDs
	}
	for _, point := range []string{"product", "component"} {
		got := options(point)
		if !slices.Contains(got, ids[point+" tcp"]) {
			t.Errorf("the %s answering tcp is not offered: %v", point, got)
		}
		if slices.Contains(got, ids[point+" snmp"]) {
			t.Errorf("the %s answering only snmp is offered: %v", point, got)
		}
	}
	// What the picker leaves out is what the bind refuses.
	c.do(ownerTok, http.MethodPost, "/calc-rules/local/slowest-connect/bindings", map[string]any{"product": ids["product snmp"]}, http.StatusUnprocessableEntity)
	c.do(ownerTok, http.MethodGet, "/views/calc-rules/local/slowest-connect/bind-options?point=standard", nil, http.StatusUnprocessableEntity)
}

// A transport is a point like the others (#3224): the bind picker is offered
// the transports whose probe lands an event rule's key, and the bindings view
// names transport among the points the owner may bind at, so a transport
// binding is made from the console as a product or component one is. A rule
// reading icmp-reachable is offered icmp and never tcp, whose bind refuses it.
func TestAnEventRuleIsOfferedTheTransportsWhoseProbeLandsItsKey(t *testing.T) {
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
	c.do(ownerTok, http.MethodPost, "/event-rules", map[string]any{"name": "ping-lost", "sample_key": "icmp-reachable",
		"fire_criteria": map[string]any{"op": "eq", "value": "down"}, "severity": "high", "fire_event_type": "rule-fired"}, http.StatusCreated)
	var opts struct {
		Point string   `json:"point"`
		IDs   []string `json:"ids"`
	}
	if err := json.Unmarshal(c.do(ownerTok, http.MethodGet, "/views/event-rules/local/ping-lost/bind-options?point=transport", nil, http.StatusOK), &opts); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(opts.IDs, []string{"icmp"}) {
		t.Errorf("a rule on icmp-reachable is offered transports %v, want icmp alone", opts.IDs)
	}
	var list struct {
		BindPoints []string `json:"bind_points"`
	}
	if err := json.Unmarshal(c.do(ownerTok, http.MethodGet, "/views/event-rules/local/ping-lost/bindings", nil, http.StatusOK), &list); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(list.BindPoints, []string{"product", "component", "transport"}) {
		t.Errorf("the owner may bind at %v, want product, component and transport", list.BindPoints)
	}
	// What the picker leaves out is what the bind refuses; what it offers binds.
	c.do(ownerTok, http.MethodPost, "/event-rules/local/ping-lost/bindings", map[string]any{"transport": "tcp"}, http.StatusUnprocessableEntity)
	c.do(ownerTok, http.MethodPost, "/event-rules/local/ping-lost/bindings", map[string]any{"transport": "icmp"}, http.StatusCreated)
	// A transport is an event rule's point alone: a calc rule is never offered one.
	c.do(ownerTok, http.MethodPost, "/metric-types", map[string]any{"name": "slowest-ping-ms", "data_type": "float"}, http.StatusCreated)
	c.do(ownerTok, http.MethodPost, "/calc-rules", map[string]any{"name": "slowest-ping", "inputs": []map[string]any{{"alias": "t", "key": "icmp-rtt-avg"}},
		"reduce": map[string]any{"expr": "max(t)"}, "output_key": "slowest-ping-ms"}, http.StatusCreated)
	c.do(ownerTok, http.MethodGet, "/views/calc-rules/local/slowest-ping/bind-options?point=transport", nil, http.StatusUnprocessableEntity)

	// A viewer may read the rule but bind it nowhere: it is offered no
	// transport, and the view names no point it may bind at.
	viewer := setupScopedUser(t, ctx, dsn, "ping-viewer", grantSpec{role: "viewer", scopeKind: "all"})
	opts.IDs = nil
	if err := json.Unmarshal(c.do(viewer, http.MethodGet, "/views/event-rules/local/ping-lost/bind-options?point=transport", nil, http.StatusOK), &opts); err != nil {
		t.Fatal(err)
	}
	if len(opts.IDs) != 0 {
		t.Errorf("a viewer is offered transports %v, want none", opts.IDs)
	}
}
