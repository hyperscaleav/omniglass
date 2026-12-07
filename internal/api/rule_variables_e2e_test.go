package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Rule criteria read cascaded variables over HTTP (#3255): a rule and a
// system event rule list the variables they read; one the catalog does not
// hold is a 422 naming the criteria, line and column; and the last row of a
// variable a rule reads cannot be deleted (409 naming the rule).
func TestRuleVariablesAPI(t *testing.T) {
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

	c.do(ownerTok, http.MethodPost, "/variables", varReq("max-temperature", "float", "platform", "", 30), http.StatusCreated)
	var made struct {
		Variables []string `json:"variables"`
	}
	raw := c.do(ownerTok, http.MethodPost, "/event-rules", map[string]any{"name": "too-hot", "sample_key": "room-temperature",
		"fire_criteria": map[string]any{"expr": `value > var["max-temperature"]`}, "fire_event_type": "rule-fired"}, http.StatusCreated)
	if err := json.Unmarshal(raw, &made); err != nil {
		t.Fatal(err)
	}
	if strings.Join(made.Variables, ",") != "max-temperature" {
		t.Fatalf("the rule reads %v, want [max-temperature]", made.Variables)
	}
	raw = c.do(ownerTok, http.MethodPost, "/system-event-rules", map[string]any{"name": "room-too-hot",
		"fire_criteria": map[string]any{"expr": `slot.display["room-temperature"] > var["max-temperature"]`}, "fire_event_type": "rule-fired"}, http.StatusCreated)
	made.Variables = nil
	if err := json.Unmarshal(raw, &made); err != nil {
		t.Fatal(err)
	}
	if strings.Join(made.Variables, ",") != "max-temperature" {
		t.Fatalf("the system event rule reads %v, want [max-temperature]", made.Variables)
	}

	var problem struct {
		Errors []struct {
			Location string         `json:"location"`
			Value    map[string]any `json:"value"`
		} `json:"errors"`
	}
	raw = c.do(ownerTok, http.MethodPost, "/event-rules", map[string]any{"name": "typo", "sample_key": "room-temperature",
		"fire_criteria": map[string]any{"expr": "value > 1 &&\n  value > var[\"max-temp\"]"}, "fire_event_type": "rule-fired"},
		http.StatusUnprocessableEntity)
	if err := json.Unmarshal(raw, &problem); err != nil {
		t.Fatal(err)
	}
	if len(problem.Errors) != 1 || problem.Errors[0].Location != "body.fire_criteria.expr" ||
		problem.Errors[0].Value["line"] != float64(2) || problem.Errors[0].Value["column"] != float64(11) {
		t.Fatalf("an unknown variable's 422 = %s, want body.fire_criteria.expr at 2:11", raw)
	}

	raw = c.do(ownerTok, http.MethodDelete, "/variables/max-temperature", nil, http.StatusConflict)
	if !strings.Contains(string(raw), "too-hot") || !strings.Contains(string(raw), "room-too-hot") {
		t.Fatalf("the 409 = %s, want it naming both rules", raw)
	}
}

// A variable write refused because rules read the name names only the rules
// the caller may read: a rule reading it in its own criteria to anyone with
// rule:read, one reading it only through a binding's override on a
// component the caller cannot read never (#3255 review).
func TestAVariableInUseRefusalNamesOnlyReadableRules(t *testing.T) {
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

	var east struct {
		ID string `json:"id"`
	}
	json.Unmarshal(c.do(ownerTok, http.MethodPost, "/locations", map[string]any{"name": "east", "location_type": "campus"}, http.StatusCreated), &east)
	c.do(ownerTok, http.MethodPost, "/locations", map[string]any{"name": "west", "location_type": "campus"}, http.StatusCreated)
	var w1 struct {
		ID string `json:"id"`
	}
	json.Unmarshal(c.do(ownerTok, http.MethodPost, "/components", map[string]any{"name": "w-1", "location": "west", "product": "generic-device"}, http.StatusCreated), &w1)
	// w-1 is pinged: icmp-rtt-avg is a key only the icmp probe lands, so a
	// rule on it fits where an icmp endpoint is (#3257).
	if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: "icmp", Component: &w1.ID, Params: []byte(`{"target":"127.0.0.1"}`)}, scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	c.do(ownerTok, http.MethodPost, "/variables", varReq("max-rtt", "float", "platform", "", 100), http.StatusCreated)
	c.do(ownerTok, http.MethodPost, "/event-rules", map[string]any{"name": "catalog-reader", "sample_key": "room-temperature",
		"fire_criteria": map[string]any{"expr": `value > var["max-rtt"]`}, "fire_event_type": "rule-fired"}, http.StatusCreated)
	c.do(ownerTok, http.MethodPost, "/event-rules", map[string]any{"name": "hidden-reader", "sample_key": "icmp-rtt-avg",
		"fire_criteria": map[string]any{"expr": `value > 1.0`}, "fire_event_type": "rule-fired"}, http.StatusCreated)
	c.do(ownerTok, http.MethodPost, "/event-rules/local/hidden-reader/bindings", map[string]any{"component": "w-1",
		"fire_criteria": map[string]any{"expr": `value > var["max-rtt"]`}}, http.StatusCreated)

	op := setupScopedViewer(t, ctx, dsn, "east-operator", "operator", "location", east.ID)
	raw := c.do(op, http.MethodPost, "/variables", varReq("max-rtt", "string", "location", "east", "fast"), http.StatusConflict)
	if !strings.Contains(string(raw), "catalog-reader") || strings.Contains(string(raw), "hidden-reader") {
		t.Fatalf("the operator's 409 = %s, want catalog-reader named and hidden-reader not", raw)
	}
	raw = c.do(ownerTok, http.MethodPost, "/variables", varReq("max-rtt", "string", "location", "east", "fast"), http.StatusConflict)
	if !strings.Contains(string(raw), "catalog-reader") || !strings.Contains(string(raw), "hidden-reader") {
		t.Fatalf("the owner's 409 = %s, want both rules named", raw)
	}
}

// A calc rule's preview reads variables only for a caller whose variable read
// covers the owner, at both tiers, as an event rule's preview does: a custom
// role with rule, component and system read and no variable read sees each
// owner's row withheld, never the value its variable put in the reduce
// (#3333).
func TestCalcPreviewsHoldVariableRead(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	insertRole(t, ctx, dsn, "rule-reader-no-vars", []string{"rule:read", "component:read", "system:read"})
	ownerTok := bootstrapOwnerTok(t, ctx, gw)
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	all := scope.Set{All: true}

	c.do(ownerTok, http.MethodPost, "/metric-types", map[string]any{"name": "temp-margin", "data_type": "float"}, http.StatusCreated)
	c.do(ownerTok, http.MethodPost, "/variables", varReq("secret-offset", "float", "platform", "", 1000), http.StatusCreated)
	av := "av"
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "sys-v", SystemTypeID: &av}, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.SetSystemSlot(ctx, "", "system", "sys-v", storage.SystemSlotSpec{Name: "left", Label: "left", Quorum: 1, Impact: "none"}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "v1"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if err := gw.AssignSlot(ctx, "", "sys-v", "left", "v1", all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if err := gw.InsertMetricSamples(ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: "v1",
		Key: "room-temperature", Value: 20, TS: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	reader := userWithGrants(t, ctx, dsn, "rule-reader-no-vars-svc", []grant{{role: "rule-reader-no-vars", scopeKind: "all"}})

	rule := map[string]any{"inputs": []map[string]any{{"alias": "t", "key": "room-temperature"}},
		"reduce": map[string]any{"expr": `avg(t) + var["secret-offset"]`}, "output_key": "temp-margin"}
	type previewBody struct {
		Owners []struct {
			Owner string          `json:"owner"`
			Value json.RawMessage `json:"value"`
			Error string          `json:"error"`
		} `json:"owners"`
	}
	for _, path := range []string{"/calc-rules:preview", "/system-calc-rules:preview"} {
		var owner, scoped previewBody
		if err := json.Unmarshal(c.do(ownerTok, http.MethodPost, path, rule, http.StatusOK), &owner); err != nil {
			t.Fatal(err)
		}
		if len(owner.Owners) == 0 || string(owner.Owners[0].Value) != "1020" {
			t.Fatalf("%s as the owner = %+v, want 1020 on the first owner", path, owner.Owners)
		}
		raw := c.do(reader, http.MethodPost, path, rule, http.StatusOK)
		if err := json.Unmarshal(raw, &scoped); err != nil {
			t.Fatal(err)
		}
		if len(scoped.Owners) == 0 {
			t.Fatalf("%s without variable read listed no owner: %s", path, raw)
		}
		for _, o := range scoped.Owners {
			if o.Value != nil || !strings.Contains(o.Error, "variable") {
				t.Fatalf("%s without variable read on %s = value %s, error %q; want withheld naming the variable read", path, o.Owner, o.Value, o.Error)
			}
		}
		if strings.Contains(string(raw), "1020") {
			t.Fatalf("%s without variable read leaked the value: %s", path, raw)
		}
	}
}
