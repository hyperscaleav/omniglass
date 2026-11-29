package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// TestPushRefusesASourceNamingNoEndpoint holds the push lane to ADR-2877's
// split: an observed value's observer is its source, and its instance names
// which value of the key it is. A batch whose source names a transport is
// claiming one of the owner's endpoints as its observer, so a source naming
// no endpoint the owner carries is refused whole with a 422 that names it and
// lists the owner's endpoints, rather than landing a series every
// owner-level read would then treat as a retired observer's. A source naming
// the owner's endpoint lands, as does one naming no transport (a sender's own
// name, such as a cloud service) or none at all. An instance names a row (a
// port, an outlet), so one no endpoint carries lands, unless it names a
// transport, which is still read as that endpoint's (#2885).
func TestPushRefusesASourceNamingNoEndpoint(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t), storage.WithSecretProvider(secret.NewStaticProvider(make([]byte, 32))))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	tok := bootstrapOwnerTok(t, ctx, gw)
	all := scope.Set{All: true}
	for _, name := range []string{"bar-1", "bare-1"} {
		if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: name}, all, all, all, all); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
	}
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "huddle-1"}, all, all); err != nil {
		t.Fatalf("create system: %v", err)
	}
	comp := "bar-1"
	if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: "webhook", Component: &comp}, all); err != nil {
		t.Fatalf("create the webhook endpoint: %v", err)
	}
	srv := httptest.NewServer(api.NewHandler(gw, api.WithTelemetryPublisher(discardPublisher{})))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	push := func(kind, owner, source, lane string, item map[string]any, want int) string {
		t.Helper()
		body := map[string]any{
			"owner": map[string]any{"kind": kind, "ref": owner},
			lane:    []map[string]any{item},
		}
		if source != "" {
			body["source"] = source
		}
		return string(c.do(tok, http.MethodPost, "/telemetry:push", body, want))
	}

	for lane, item := range map[string]map[string]any{
		"metrics":    {"name": "room-temperature", "value": 21.5},
		"properties": {"name": "video-input", "value": "hdmi3"},
		"events":     {"name": "input-changed", "message": "hdmi3"},
	} {
		body := push("component", "bar-1", "tcp", lane, item, http.StatusUnprocessableEntity)
		if !strings.Contains(body, `"tcp\"`) || !strings.Contains(body, "webhook") {
			t.Fatalf("%s from an unknown endpoint: %s, want a 422 naming tcp and listing the endpoint webhook", lane, body)
		}
	}
	if body := push("component", "bare-1", "webhook", "properties", map[string]any{"name": "video-input", "value": "hdmi3"}, http.StatusUnprocessableEntity); !strings.Contains(body, "no endpoints") {
		t.Fatalf("a source on a component with no endpoints: %s, want a 422 saying it has none", body)
	}
	if body := push("system", "huddle-1", "tcp", "properties", map[string]any{"name": "video-input", "value": "hdmi3"}, http.StatusUnprocessableEntity); !strings.Contains(body, "no endpoints") {
		t.Fatalf("a source naming a transport on a system: %s, want a 422 saying it has none", body)
	}
	push("component", "bar-1", "webhook", "properties", map[string]any{"name": "video-input", "value": "hdmi3"}, http.StatusAccepted)
	push("component", "bar-1", "webex-cloud", "properties", map[string]any{"name": "video-input", "value": "hdmi2"}, http.StatusAccepted)
	push("system", "huddle-1", "room-booking-cloud", "properties", map[string]any{"name": "video-input", "value": "hdmi2"}, http.StatusAccepted)
	push("component", "bar-1", "", "properties", map[string]any{"name": "video-input", "value": "hdmi1"}, http.StatusAccepted)
	// An instance names a row, so one no endpoint carries lands, unless it
	// names a transport: that is read as the endpoint's until plain values
	// leave the endpoint-named instance (#2885), so it must be one.
	push("component", "bar-1", "webhook", "properties", map[string]any{"name": "video-input", "instance": "rx-2", "value": "hdmi3"}, http.StatusAccepted)
	push("component", "bar-1", "", "properties", map[string]any{"name": "video-input", "instance": "webhook", "value": "hdmi3"}, http.StatusAccepted)
	if body := push("component", "bar-1", "", "properties", map[string]any{"name": "video-input", "instance": "tcp", "value": "hdmi3"}, http.StatusUnprocessableEntity); !strings.Contains(body, `instance \"tcp\"`) || !strings.Contains(body, "webhook") {
		t.Fatalf("an instance naming a transport the owner has no endpoint of: %s, want a 422 naming it and listing webhook", body)
	}
}
