package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// The lab's simulated pusher (#1370) holds telemetry:push and nothing else,
// scoped to ONE component, the service it runs as (#3633): it pushes as that
// service, another component is the non-disclosing 404, and a system is
// refused whoever asks.
func TestTheSimulatedPusherPushesOnlyAsItsOneService(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "north-1"}, all, all, all); err != nil {
		t.Fatal(err)
	}
	var target string
	for _, n := range []string{"booking-1", "panel-1"} {
		c, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: n}, all, all, all, all, all)
		if err != nil {
			t.Fatal(err)
		}
		if n == "booking-1" {
			target = c.ID
		}
	}
	if err := devseed.GrantPusher(ctx, gw, "", "sim-bookings", target); err != nil {
		t.Fatal(err)
	}
	if err := devseed.GrantPusher(ctx, gw, "", "sim-bookings", target); err != nil {
		t.Fatalf("granting it again: %v", err)
	}
	tok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := gw.SetMachineToken(ctx, "", "sim-bookings", hash, prefix); err != nil || !ok {
		t.Fatalf("set the pusher's token: %v, %v", ok, err)
	}
	busSrv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, gw)
	if err != nil {
		t.Fatal(err)
	}
	defer busSrv.Shutdown()
	srv := httptest.NewServer(api.NewHandler(gw, api.WithTelemetryPublisher(busSrv)))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	var me struct {
		Permissions []string `json:"permissions"`
		Grants      []struct {
			ScopeKind string `json:"scope_kind"`
			ScopeID   string `json:"scope_id"`
		} `json:"grants"`
	}
	if err := json.Unmarshal(c.do(tok, http.MethodGet, "/auth/me", nil, http.StatusOK), &me); err != nil {
		t.Fatal(err)
	}
	if len(me.Grants) != 1 || me.Grants[0].ScopeKind != "component" || me.Grants[0].ScopeID != target {
		t.Fatalf("the pusher's grants = %+v, want one, on the booking service", me.Grants)
	}
	for _, p := range me.Permissions {
		if p != "telemetry:push" && p != "telemetry:read" {
			t.Errorf("the pusher holds %s; it holds telemetry:push and nothing else", p)
		}
	}

	push := func(kind, ref string, want int) {
		t.Helper()
		c.do(tok, http.MethodPost, "/telemetry:push", map[string]any{
			"owner":   map[string]any{"kind": kind, "ref": ref},
			"metrics": []map[string]any{{"name": "booking-count", "value": 3}},
		}, want)
	}
	push("component", target, http.StatusAccepted)
	push("component", "booking-1", http.StatusAccepted)
	push("component", "panel-1", http.StatusNotFound)
	push("system", "north-1", http.StatusUnprocessableEntity)
	// It reads nothing: no component:read, so even its own page is refused by
	// the permission gate.
	c.do(tok, http.MethodGet, "/components/booking-1", nil, http.StatusForbidden)
}
