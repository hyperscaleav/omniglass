package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestCommandIssueAPITakesItsValueFromTheType (#2891): a command type's
// value_param and intended_value round-trip through the API, an issue of
// either opens the type's value with no body value, and a body value beside
// either is a 422 naming where the value comes from; the two together, or a
// value the target refuses, are refused at the create.
func TestCommandIssueAPITakesItsValueFromTheType(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, seededDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	tok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "relay-box"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreatePropertyType(ctx, "", storage.PropertyTypeSpec{Name: "relay-state", DataType: "string",
		Validation: []byte(`{"enum": ["on", "off"]}`)}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	schema := map[string]any{"type": "object", "required": []string{"relay", "state"}, "properties": map[string]any{
		"relay": map[string]any{"type": "integer"}, "state": map[string]any{"enum": []string{"on", "off"}}}}
	var ct struct {
		ValueParam    string          `json:"value_param"`
		IntendedValue json.RawMessage `json:"intended_value"`
	}
	json.Unmarshal(c.do(tok, http.MethodPost, "/command-types", map[string]any{
		"name": "relay-set", "params_schema": schema, "instance_param": "relay", "value_param": "state",
		"target_property_type": "relay-state", "settle_window_seconds": 30,
	}, http.StatusCreated), &ct)
	if ct.ValueParam != "state" {
		t.Fatalf("create = %+v, want value_param state", ct)
	}
	json.Unmarshal(c.do(tok, http.MethodPost, "/command-types", map[string]any{
		"name": "relay-off", "intended_value": "off", "target_property_type": "relay-state", "settle_window_seconds": 30,
	}, http.StatusCreated), &ct)
	if string(ct.IntendedValue) != `"off"` {
		t.Fatalf("create = %+v, want intended_value off", ct)
	}
	if raw := c.do(tok, http.MethodPost, "/command-types", map[string]any{
		"name": "relay-dim", "intended_value": "dim", "target_property_type": "relay-state",
	}, http.StatusUnprocessableEntity); !strings.Contains(string(raw), "not a value the target accepts") {
		t.Fatalf("a value the target refuses = %s, want a 422", raw)
	}
	if raw := c.do(tok, http.MethodPost, "/command-types", map[string]any{
		"name": "relay-both", "params_schema": schema, "value_param": "state", "intended_value": "off", "target_property_type": "relay-state",
	}, http.StatusUnprocessableEntity); !strings.Contains(string(raw), "exclusive") {
		t.Fatalf("both sources = %s, want a 422", raw)
	}

	var issued struct {
		Instance      string          `json:"instance"`
		IntendedValue json.RawMessage `json:"intended_value"`
		Settlement    string          `json:"settlement"`
	}
	json.Unmarshal(c.do(tok, http.MethodPost, "/components/relay-box/commands:issue", map[string]any{
		"command_type": "relay-set", "params": map[string]any{"relay": 3, "state": "off"},
	}, http.StatusOK), &issued)
	if issued.Instance != "3" || issued.Settlement != "pending" {
		t.Fatalf("relay-set relay 3 off = %+v, want pending at instance 3", issued)
	}
	if raw := c.do(tok, http.MethodPost, "/components/relay-box/commands:issue", map[string]any{
		"command_type": "relay-set", "value": "on", "params": map[string]any{"relay": 3, "state": "off"},
	}, http.StatusUnprocessableEntity); !strings.Contains(string(raw), `\"state\" param`) {
		t.Fatalf("a value beside the value param = %s, want a 422 naming the param", raw)
	}
	json.Unmarshal(c.do(tok, http.MethodPost, "/components/relay-box/commands:issue", map[string]any{
		"command_type": "relay-off",
	}, http.StatusOK), &issued)
	if issued.Settlement != "pending" {
		t.Fatalf("relay-off with no value = %+v, want pending on its own value", issued)
	}
	if raw := c.do(tok, http.MethodPost, "/components/relay-box/commands:issue", map[string]any{
		"command_type": "relay-off", "value": "off",
	}, http.StatusUnprocessableEntity); !strings.Contains(string(raw), "always intends") {
		t.Fatalf("a value beside the fixed one = %s, want a 422", raw)
	}
}

// TestCommandTypeAPICarriesItsHoldCondition (#2891): disruptive_when round
// trips through the API, and one on a type that is not disruptive is a 422.
func TestCommandTypeAPICarriesItsHoldCondition(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, seededDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	tok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	schema := map[string]any{"type": "object", "required": []string{"outlet", "state"}, "properties": map[string]any{
		"outlet": map[string]any{"type": "integer"}, "state": map[string]any{"enum": []string{"on", "off", "reboot"}}}}
	var ct struct {
		DisruptiveWhen struct {
			Param string   `json:"param"`
			In    []string `json:"in"`
		} `json:"disruptive_when"`
	}
	json.Unmarshal(c.do(tok, http.MethodPost, "/command-types", map[string]any{
		"name": "relay-cycle", "params_schema": schema, "disruptive": true, "quiet_seconds": 15, "hold_seconds": 300,
		"power_outlet_param": "outlet", "disruptive_when": map[string]any{"param": "state", "in": []string{"off", "reboot"}},
	}, http.StatusCreated), &ct)
	if ct.DisruptiveWhen.Param != "state" || strings.Join(ct.DisruptiveWhen.In, ",") != "off,reboot" {
		t.Fatalf("create = %+v, want disruptive_when state in off, reboot", ct)
	}
	if raw := c.do(tok, http.MethodPost, "/command-types", map[string]any{
		"name": "relay-quiet", "params_schema": schema, "disruptive_when": map[string]any{"param": "state", "in": []string{"off"}},
	}, http.StatusUnprocessableEntity); !strings.Contains(string(raw), "only for a disruptive type") {
		t.Fatalf("a condition on a type that is not disruptive = %s, want a 422", raw)
	}
}
