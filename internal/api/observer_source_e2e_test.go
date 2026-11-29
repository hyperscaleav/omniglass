package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestOwnerReadReducesAcrossLiveSourcesAPI drives ADR-2877 points 1 and 6 as
// a caller would, through a real push, a real bus and the properties read:
// two endpoints of one component report its own video-input, each naming
// itself as the batch's source, and land as two series. The owner-level
// read reduces across both, worst case, so the older disagreeing reading
// holds the component in drift whatever the newer one says. Deleting that
// endpoint ends its source's liveness: its frozen reading drops out of the
// read and the drift clears.
func TestOwnerReadReducesAcrossLiveSourcesAPI(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, seededDSN(t))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	tok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatalf("mint owner: %v", err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "disp-1"}, all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}
	comp := "disp-1"
	for _, ep := range []struct{ transport, target string }{{"tcp", "10.0.0.1:23"}, {"ssh", "10.0.0.1:22"}} {
		if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: ep.transport, Component: &comp,
			Params: []byte(`{"target":"` + ep.target + `"}`)}, all); err != nil {
			t.Fatalf("create the %s endpoint: %v", ep.transport, err)
		}
	}
	if _, err := gw.SetProperty(ctx, "", "component", "disp-1", "video-input", "", json.RawMessage(`"hdmi1"`), all, all); err != nil {
		t.Fatalf("declare video-input: %v", err)
	}
	busSrv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer busSrv.Shutdown()
	srv := httptest.NewServer(api.NewHandler(gw, api.WithTelemetryPublisher(busSrv)))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	push := func(source, value string, at time.Duration) {
		t.Helper()
		c.do(tok, http.MethodPost, "/telemetry:push", map[string]any{
			"owner":      map[string]any{"kind": "component", "ref": "disp-1"},
			"source":     source,
			"properties": []map[string]any{{"name": "video-input", "value": value, "ts": base.Add(at).Format(time.RFC3339)}},
		}, http.StatusAccepted)
	}
	// ssh disagrees with want; tcp, a minute newer, agrees.
	push("ssh", "hdmi2", 0)
	push("tcp", "hdmi1", time.Minute)
	waitFor(t, "both observers' rows", func() bool {
		rows, err := gw.ListPropertySeries(ctx, "component", "disp-1", "video-input", 0, 10)
		n := 0
		for _, r := range rows {
			if r.Provenance == "observed" {
				n++
			}
		}
		return err == nil && n == 2
	})
	vi := readProps(t, c, tok, "/components/disp-1/properties")["video-input"]
	if r := vi.Reconciliation; r == nil || string(r.Is) != `"hdmi2"` || !r.Drift {
		t.Fatalf("two live observers, the older disagreeing: want is=hdmi2 and drift, got %+v", r)
	}

	c.do(tok, http.MethodDelete, "/endpoints/disp-1%2Fssh", nil, http.StatusNoContent)
	vi = readProps(t, c, tok, "/components/disp-1/properties")["video-input"]
	if r := vi.Reconciliation; r == nil || string(r.Is) != `"hdmi1"` || r.Drift {
		t.Fatalf("the disagreeing observer's endpoint deleted: want is=hdmi1 and no drift, got %+v", r)
	}
}
