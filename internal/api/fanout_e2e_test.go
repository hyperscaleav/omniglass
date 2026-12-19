package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/simtest"
	"github.com/hyperscaleav/omniglass/sim/simtest/shipped"
)

// TestFanOutEndToEnd drives the fan-out over the real wire (#1282): the
// simulated UCC platform, served in process, posts its signed room events
// over HTTP to the real webhook route, the real bus carries each batch, and
// the shipped ucc-webhook driver's listeners land each room's call state on
// the system its relationship names (made through the route): a meeting
// post in the reference's envelope by its host, the room's own account
// (#2865), and a meeting no relationship names on no system. A batched report
// lands every observed room in one post; a room with no relationship lands on
// no system and reads as the service's unmatched record, the post's raw line
// still on the service; making its relationship over the API makes its next
// value land on its system.
func TestFanOutEndToEnd(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server")
	}
	ctx := context.Background()
	dsn := labSeededDSN(t)
	gw, err := storage.NewPG(ctx, dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	owner, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "meetings-cloud"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"boardroom-a", "huddle-north", "annex"} {
		if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: s}, all, all, all); err != nil {
			t.Fatal(err)
		}
	}
	busSrv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer busSrv.Shutdown()
	srv := httptest.NewServer(api.NewHandler(gw, api.WithTelemetryPublisher(busSrv)))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	const key = "ucc-fanout-signing-key"
	c.do(owner, http.MethodPost, "/secrets", map[string]any{
		"name": "ucc-signing", "secret_type": "hmac-key", "owner_kind": "component", "owner": "meetings-cloud",
		"fields": map[string]string{"key": key},
	}, http.StatusCreated)
	var ep webhookEndpoint
	mustJSON(t, c.do(owner, http.MethodPost, "/endpoints", map[string]any{
		"component": "meetings-cloud", "driver": "ucc-webhook", "inputs": map[string]string{"signing-key": "ucc-signing"},
	}, http.StatusCreated), &ep)
	var r struct {
		Fields map[string]string `json:"fields"`
	}
	mustJSON(t, c.do(owner, http.MethodPost, "/secrets/"+strings.ReplaceAll(ep.Webhook.Secret, "/", "%2F")+":reveal", nil, http.StatusOK), &r)
	hookURL := srv.URL + "/api/v1/webhooks/" + r.Fields["token"]

	c.do(owner, http.MethodPost, "/relationships", manageSystemBody("meetings-cloud", "zr-boardroom-a", "boardroom-a"), http.StatusCreated)
	c.do(owner, http.MethodPost, "/relationships", manageSystemBody("meetings-cloud", "zr-huddle-north", "huddle-north"), http.StatusCreated)

	// The account-wide platform's profile, found by its model so the test
	// borrows no catalog name.
	platProfile := ""
	for _, def := range shipped.Catalog(t).Definitions() {
		if def.Identity().Model == "UCC Platform (account)" {
			platProfile = def.ID()
		}
	}
	engine := shipped.Engine(t)
	engine.SetPortMap(sim.EphemeralPorts)
	t.Cleanup(engine.StopAll)
	if err := engine.Sync([]sim.ComponentSnapshot{{ComponentID: "ucc-plat", Hostname: "ucc-plat", LoopbackIP: simtest.ClaimLoopback(t), ProfileName: platProfile, Version: 1}}); err != nil {
		t.Fatalf("serve the ucc platform: %v", err)
	}
	plat := engine.Components()[0]
	operate := func(path string, body any) {
		t.Helper()
		b, _ := json.Marshal(body)
		if res := plat.Operate(sim.Operation{Kind: "http", Method: "POST", Path: path, Body: string(b)}); res.Status != 200 {
			t.Fatalf("POST %s on the ucc platform = %+v", path, res)
		}
	}
	operate("/api/webhooks", map[string]string{"url": hookURL, "scheme": "hmac", "secret": key})

	callState := func(system string) string {
		var out struct {
			Properties []struct {
				Name           string `json:"property_type_name"`
				Reconciliation *struct {
					Is json.RawMessage `json:"is"`
				} `json:"reconciliation"`
			} `json:"properties"`
		}
		_ = json.Unmarshal(c.do(owner, http.MethodGet, "/systems/"+system+"/properties", nil, http.StatusOK), &out)
		for _, p := range out.Properties {
			if p.Name == "call-state" && p.Reconciliation != nil {
				var s string
				_ = json.Unmarshal(p.Reconciliation.Is, &s)
				return s
			}
		}
		return ""
	}

	// One room's meeting starts: the post is the reference's envelope, which
	// names no room (#2865); the room is the meeting's host, its own account,
	// and the driver lands the call on the system that host's binding names.
	operate("/api/rooms/meetings/start", map[string]any{"room": "zr-boardroom-a", "id": "m-7"})
	waitFor(t, "boardroom-a in a call", func() bool { return callState("boardroom-a") == "active" })

	// A meeting whose host is in no room the service manages lands on no
	// system: it is counted in the service's unmatched records and raises no
	// collection fault.
	operate("/api/rooms/meetings/start", map[string]any{"room": "host-unmapped", "id": "m-8"})
	var heard struct {
		Records []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
			Count int64  `json:"count"`
		} `json:"records"`
	}
	waitFor(t, "the unmapped host counted as unmatched", func() bool {
		mustJSON(t, c.do(owner, http.MethodGet, "/components/meetings-cloud/unmatched", nil, http.StatusOK), &heard)
		for _, u := range heard.Records {
			if u.Key == "ucc-room-id" && u.Value == "host-unmapped" && u.Count >= 1 {
				return true
			}
		}
		return false
	})
	for _, s := range []string{"huddle-north", "annex"} {
		if got := callState(s); got != "" {
			t.Errorf("the unmapped meeting landed on %s: call-state %q", s, got)
		}
	}
	var faults struct {
		Events []struct {
			Key string `json:"key"`
		} `json:"events"`
	}
	mustJSON(t, c.do(owner, http.MethodGet, "/components/meetings-cloud/events?limit=200", nil, http.StatusOK), &faults)
	for _, e := range faults.Events {
		if e.Key == "collection-failed" {
			t.Errorf("a meeting post raised a collection fault on the managing component: %+v", faults.Events)
			break
		}
	}

	// The batched report: every observed room lands from one post; the annex
	// room, which nothing manages, lands on no system and stays unmatched.
	operate("/api/rooms/report", map[string]any{})
	waitFor(t, "huddle-north from the report", func() bool { return callState("huddle-north") == "active" })
	var unmatched struct {
		Records []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
			Count int64  `json:"count"`
		} `json:"records"`
	}
	waitFor(t, "the annex room unmatched", func() bool {
		mustJSON(t, c.do(owner, http.MethodGet, "/components/meetings-cloud/unmatched", nil, http.StatusOK), &unmatched)
		for _, u := range unmatched.Records {
			if u.Key == "ucc-room-id" && u.Value == "zr-boardroom-b" {
				return true
			}
		}
		return false
	})
	if callState("annex") != "" {
		t.Error("the unmatched room landed on a system")
	}
	var logs struct {
		Logs []struct {
			Message string `json:"message"`
		} `json:"logs"`
	}
	mustJSON(t, c.do(owner, http.MethodGet, "/components/meetings-cloud/logs", nil, http.StatusOK), &logs)
	raw := false
	for _, l := range logs.Logs {
		raw = raw || strings.Contains(l.Message, "rooms.state")
	}
	if !raw {
		t.Error("the report's raw line is not on the managing component")
	}

	// Observed over the API, the annex room's next report lands on its system.
	c.do(owner, http.MethodPost, "/relationships", manageSystemBody("meetings-cloud", "zr-boardroom-b", "annex"), http.StatusCreated)
	operate("/api/rooms/report", map[string]any{})
	waitFor(t, "annex from the next report", func() bool { return callState("annex") == "active" })
}
