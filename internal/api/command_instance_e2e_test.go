package api_test

import (
	"context"
	"encoding/json"
	"fmt"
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

// TestCommandIssueAPINamesItsInstanceThroughItsParam (ADR-2877 point 9): a
// command type declares the param that carries its instance, the create
// refusing one its params_schema lacks; an issue names the instance in that
// param alone, answering with the instance and the settlement of that
// instance's series, and an issue naming an instance beside the param is a
// 422 saying where the instance goes.
func TestCommandIssueAPINamesItsInstanceThroughItsParam(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := seededDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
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

	schema := map[string]any{"type": "object", "required": []string{"relay"},
		"properties": map[string]any{"relay": map[string]any{"type": "integer", "minimum": 1}}}
	if raw := c.do(tok, http.MethodPost, "/command-types", map[string]any{
		"name": "relay-latch", "params_schema": schema, "instance_param": "channel",
	}, http.StatusUnprocessableEntity); !strings.Contains(string(raw), `instance_param \"channel\" is not a param`) {
		t.Fatalf("a param the type lacks = %s, want a 422 naming it", raw)
	}
	var ct struct {
		InstanceParam string `json:"instance_param"`
	}
	json.Unmarshal(c.do(tok, http.MethodPost, "/command-types", map[string]any{
		"name": "relay-set", "params_schema": schema, "instance_param": "relay",
		"target_property_type": "relay-state", "settle_window_seconds": 30,
	}, http.StatusCreated), &ct)
	if ct.InstanceParam != "relay" {
		t.Fatalf("command type create = %+v, want instance_param relay", ct)
	}

	var issued struct {
		ID         int64  `json:"id"`
		Instance   string `json:"instance"`
		Settlement string `json:"settlement"`
		Status     string `json:"status"`
	}
	json.Unmarshal(c.do(tok, http.MethodPost, "/components/relay-box/commands:issue", map[string]any{
		"command_type": "relay-set", "value": "off", "params": map[string]any{"relay": 3},
	}, http.StatusOK), &issued)
	if issued.Instance != "3" || issued.Settlement != "pending" || issued.Status != "issued" {
		t.Fatalf("issue for relay 3 = %+v, want instance 3, pending within its window", issued)
	}

	// Its run reported, the instance's series answers it, observed by any source.
	stampCommandRun(t, dsn, issued.ID)
	if err := gw.InsertPropertySamples(ctx, storage.PushWriter(), []storage.PropertySampleWrite{{
		OwnerKind: "component", OwnerID: "relay-box", Key: "relay-state", Instance: "3",
		Value: "off", Source: "relay-feed", TS: time.Now().UTC(),
	}}); err != nil {
		t.Fatal(err)
	}
	var read struct {
		Status string `json:"status"`
	}
	json.Unmarshal(c.do(tok, http.MethodGet, fmt.Sprintf("/components/relay-box/commands/%d", issued.ID), nil, http.StatusOK), &read)
	if read.Status != "settled" {
		t.Fatalf("after relay 3 reported off: status = %q, want settled", read.Status)
	}

	if raw := c.do(tok, http.MethodPost, "/components/relay-box/commands:issue", map[string]any{
		"command_type": "relay-set", "instance": "3", "value": "on", "params": map[string]any{"relay": 3},
	}, http.StatusUnprocessableEntity); !strings.Contains(string(raw), `\"relay\" param`) {
		t.Fatalf("an instance beside the param = %s, want a 422 naming the param", raw)
	}
}
