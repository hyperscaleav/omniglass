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
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestCommandTypeAPI drives the /command-types catalog over HTTP: an owner registers,
// reads, updates, and deletes a custom command type (with a settle window and a target
// property); an official (seeded) type is read-only; a malformed name, a duplicate, and
// an unknown target property are rejected; an ungranted user is forbidden to
// create. Mirrors the property_type and event_type catalog e2e.
func TestCommandTypeAPI(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()

	ownerTok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatalf("mint owner: %v", err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}

	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	// Register a custom, settleable command type targeting a seeded property.
	created := c.do(ownerTok, http.MethodPost, "/command-types", map[string]any{
		"name": "set-dimmer", "label": "Set dimmer",
		"settle_window_seconds": 5, "target_property_type": "video-input",
	}, http.StatusCreated)
	var ct struct {
		Name                string `json:"name"`
		SettleWindowSeconds int    `json:"settle_window_seconds"`
		TargetPropertyType  string `json:"target_property_type"`
		Official            bool   `json:"official"`
	}
	json.Unmarshal(created, &ct)
	if ct.Name != "set-dimmer" || ct.SettleWindowSeconds != 5 || ct.TargetPropertyType != "video-input" || ct.Official {
		t.Fatalf("created = %+v", ct)
	}

	// Get it back; list includes the custom + the seeded official ones.
	c.do(ownerTok, http.MethodGet, "/command-types/local/set-dimmer", nil, http.StatusOK)
	var listed struct {
		CommandTypes []struct {
			Name string `json:"name"`
		} `json:"command_types"`
	}
	json.Unmarshal(c.do(ownerTok, http.MethodGet, "/command-types", nil, http.StatusOK), &listed)
	names := map[string]bool{}
	for _, e := range listed.CommandTypes {
		names[e.Name] = true
	}
	if !names["set-dimmer"] || !names["set-input"] || !names["reboot"] {
		t.Fatalf("list missing command types: %v", names)
	}

	// Update the settle window.
	c.do(ownerTok, http.MethodPatch, "/command-types/local/set-dimmer", map[string]any{"settle_window_seconds": 10}, http.StatusOK)

	// A malformed name is a 422; an unknown target property is a 422.
	c.do(ownerTok, http.MethodPost, "/command-types", map[string]any{"name": "Bad-Name"}, http.StatusUnprocessableEntity)
	c.do(ownerTok, http.MethodPost, "/command-types", map[string]any{"name": "set_thing", "target_property_type": "no.such.property"}, http.StatusUnprocessableEntity)

	// A negative settle window is a 422 on both writes (#718). The window is a
	// duration, and a negative one is not a shorter wait: Settle tests
	// `windowSeconds > 0`, so it behaves exactly as 0 does, which made it a value
	// an operator could set, read back, and never see honoured. The floor is in
	// the SCHEMA, so the generated client and CLI carry it too, and in the
	// gateway, so a direct-gateway caller cannot write one either.
	c.do(ownerTok, http.MethodPost, "/command-types", map[string]any{"name": "neg-window", "settle_window_seconds": -5}, http.StatusUnprocessableEntity)
	c.do(ownerTok, http.MethodPatch, "/command-types/local/set-dimmer", map[string]any{"settle_window_seconds": -1}, http.StatusUnprocessableEntity)
	// The refused patch changed nothing: the window is still the 10 set above.
	var kept struct {
		SettleWindowSeconds int `json:"settle_window_seconds"`
	}
	json.Unmarshal(c.do(ownerTok, http.MethodGet, "/command-types/local/set-dimmer", nil, http.StatusOK), &kept)
	if kept.SettleWindowSeconds != 10 {
		t.Fatalf("window after the refused patch = %d, want the 10 the accepted patch set", kept.SettleWindowSeconds)
	}
	// Zero stays legal on both, which is the shipped meaning of the field:
	// "settle immediately" (ADR-0108), and what `reboot` carries.
	c.do(ownerTok, http.MethodPost, "/command-types", map[string]any{"name": "fire-and-forget-x", "settle_window_seconds": 0}, http.StatusCreated)

	// The disruption fields (#1651) round-trip on create and read, the shipped
	// reboot carries them, and the shapes that mean nothing are a 422 naming
	// the field.
	var disrupt struct {
		Disruptive   bool `json:"disruptive"`
		QuietSeconds int  `json:"quiet_seconds"`
		HoldSeconds  int  `json:"hold_seconds"`
	}
	json.Unmarshal(c.do(ownerTok, http.MethodPost, "/command-types", map[string]any{
		"name": "hard-restart", "disruptive": true, "quiet_seconds": 20, "hold_seconds": 120,
	}, http.StatusCreated), &disrupt)
	if !disrupt.Disruptive || disrupt.QuietSeconds != 20 || disrupt.HoldSeconds != 120 {
		t.Fatalf("disruptive create = %+v, want true 20 120", disrupt)
	}
	disrupt = struct {
		Disruptive   bool `json:"disruptive"`
		QuietSeconds int  `json:"quiet_seconds"`
		HoldSeconds  int  `json:"hold_seconds"`
	}{}
	json.Unmarshal(c.do(ownerTok, http.MethodGet, "/command-types/builtin/reboot", nil, http.StatusOK), &disrupt)
	if !disrupt.Disruptive || disrupt.QuietSeconds != 15 || disrupt.HoldSeconds != 300 {
		t.Fatalf("shipped reboot = %+v, want disruptive with quiet 15 and hold 300", disrupt)
	}
	if body := c.do(ownerTok, http.MethodPost, "/command-types", map[string]any{
		"name": "short-hold", "disruptive": true, "quiet_seconds": 30, "hold_seconds": 30,
	}, http.StatusUnprocessableEntity); !strings.Contains(string(body), "hold_seconds") {
		t.Fatalf("hold not over quiet = %s, want a 422 naming hold_seconds", body)
	}
	c.do(ownerTok, http.MethodPost, "/command-types", map[string]any{"name": "quiet-only", "quiet_seconds": 5}, http.StatusUnprocessableEntity)
	c.do(ownerTok, http.MethodPatch, "/command-types/local/hard-restart", map[string]any{"hold_seconds": 10}, http.StatusUnprocessableEntity)
	c.do(ownerTok, http.MethodPatch, "/command-types/local/hard-restart", map[string]any{"quiet_seconds": -1}, http.StatusUnprocessableEntity)

	// A duplicate name is a 409.
	c.do(ownerTok, http.MethodPost, "/command-types", map[string]any{"name": "set-dimmer"}, http.StatusConflict)

	// The other arm of the exclusive arc (#596): a metric-targeted type created by
	// name round-trips through the read, on the create response and on GET.
	var armed struct {
		TargetPropertyType string `json:"target_property_type"`
		TargetMetricType   string `json:"target_metric_type"`
	}
	json.Unmarshal(c.do(ownerTok, http.MethodPost, "/command-types", map[string]any{
		"name": "set-gain", "settle_window_seconds": 5, "target_metric_type": "uptime",
	}, http.StatusCreated), &armed)
	if armed.TargetMetricType != "uptime" || armed.TargetPropertyType != "" {
		t.Fatalf("metric-targeted create = %+v, want the metric arm carried", armed)
	}
	json.Unmarshal(c.do(ownerTok, http.MethodGet, "/command-types/local/set-gain", nil, http.StatusOK), &armed)
	if armed.TargetMetricType != "uptime" {
		t.Fatalf("read dropped the metric arm: %+v", armed)
	}

	// A patch naming the other arm switches the target wholesale (one target,
	// two forms), and an empty arm clears it outright. The struct is zeroed
	// between decodes because a cleared arm is omitted from the body entirely.
	armed.TargetPropertyType, armed.TargetMetricType = "", ""
	json.Unmarshal(c.do(ownerTok, http.MethodPatch, "/command-types/local/set-gain",
		map[string]any{"target_property_type": "video-input"}, http.StatusOK), &armed)
	if armed.TargetPropertyType != "video-input" || armed.TargetMetricType != "" {
		t.Fatalf("arm switch = %+v, want the property arm set and the metric arm cleared", armed)
	}
	armed.TargetPropertyType, armed.TargetMetricType = "", ""
	json.Unmarshal(c.do(ownerTok, http.MethodPatch, "/command-types/local/set-gain",
		map[string]any{"target_property_type": ""}, http.StatusOK), &armed)
	if armed.TargetPropertyType != "" || armed.TargetMetricType != "" {
		t.Fatalf("cleared target = %+v, want fire-and-forget", armed)
	}

	// Both targets in one request is the arc refusal, named: a 422 whose message
	// says never both (the DB CHECK is the backstop, not the message).
	arc := c.do(ownerTok, http.MethodPost, "/command-types", map[string]any{
		"name": "both-arms", "target_property_type": "video-input", "target_metric_type": "uptime",
	}, http.StatusUnprocessableEntity)
	if !strings.Contains(string(arc), "never both") {
		t.Fatalf("both-targets 422 body %s does not name the arc", arc)
	}

	// An unregistered metric target is a 422 naming the name.
	miss := c.do(ownerTok, http.MethodPost, "/command-types",
		map[string]any{"name": "set-gain-m", "target_metric_type": "no-such-metric"}, http.StatusUnprocessableEntity)
	if !strings.Contains(string(miss), "no-such-metric") {
		t.Fatalf("unregistered metric target 422 body %s does not name the target", miss)
	}

	// An official (seeded) command type is read-only.
	c.do(ownerTok, http.MethodPatch, "/command-types/builtin/set-input", map[string]any{"label": "x"}, http.StatusConflict)
	c.do(ownerTok, http.MethodDelete, "/command-types/builtin/reboot", nil, http.StatusConflict)

	// An unknown command type is a 404.
	c.do(ownerTok, http.MethodGet, "/command-types/local/nope", nil, http.StatusNotFound)

	// Delete the custom command type.
	c.do(ownerTok, http.MethodDelete, "/command-types/local/set-dimmer", nil, http.StatusNoContent)

	// An ungranted user is forbidden to create.
	noneTok := userWithGrants(t, ctx, dsn, "nocmds", nil)
	c.do(noneTok, http.MethodPost, "/command-types", map[string]any{"name": "nope_cmd"}, http.StatusForbidden)
}

// A nullable JSON Schema object has no empty value to overload, so params_schema
// clears by being named in update_mask with no value (#1189, ADR-0106's rule
// for a nullable object). Omitting it leaves it, a value replaces it, and a
// mask naming other fields leaves it alone.
func TestCommandTypeParamsSchemaClearsUnderUpdateMask(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	ownerTok := bootstrapOwnerTok(t, ctx, gw)
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	c.do(ownerTok, http.MethodPost, "/command-types", map[string]any{
		"name":          "reboot-now",
		"params_schema": map[string]any{"type": "object"},
	}, http.StatusCreated)

	patch := func(body map[string]any) map[string]json.RawMessage {
		t.Helper()
		var got map[string]json.RawMessage
		if err := json.Unmarshal(c.do(ownerTok, http.MethodPatch, "/command-types/local/reboot-now", body, http.StatusOK), &got); err != nil {
			t.Fatalf("decode patch: %v", err)
		}
		return got
	}
	hasSchema := func(step string, got map[string]json.RawMessage, wantSchema string) {
		t.Helper()
		raw, ok := got["params_schema"]
		if wantSchema == "" {
			if ok && string(raw) != "null" {
				t.Fatalf("%s: params_schema = %s, want none", step, raw)
			}
			return
		}
		if !ok || !strings.Contains(string(raw), wantSchema) {
			t.Fatalf("%s: params_schema = %s, want it to carry %s", step, raw, wantSchema)
		}
	}

	hasSchema("omitted", patch(map[string]any{"label": "A label"}), `"object"`)
	hasSchema("replaced", patch(map[string]any{"params_schema": map[string]any{"type": "string"}}), `"string"`)
	// A mask naming another field leaves the schema, even though it is not in the body.
	hasSchema("mask names another field", patch(map[string]any{"label": "Again", "update_mask": []string{"label"}}), `"string"`)
	// Naming the field with no value clears it, on the response and on a re-read.
	hasSchema("cleared", patch(map[string]any{"update_mask": []string{"params_schema"}}), "")
	var reread map[string]json.RawMessage
	json.Unmarshal(c.do(ownerTok, http.MethodGet, "/command-types/local/reboot-now", nil, http.StatusOK), &reread)
	hasSchema("reread", reread, "")
	// A mask naming a field the route does not patch is a 422, never a no-op.
	c.do(ownerTok, http.MethodPatch, "/command-types/local/reboot-now",
		map[string]any{"update_mask": []string{"name"}}, http.StatusUnprocessableEntity)
}
