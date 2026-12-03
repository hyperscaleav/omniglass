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
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "disp-1"}, all, all, all, all, all); err != nil {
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

// observerRow is one entry of a read's per-observer list (ADR-2877): one
// live observer's latest reading of one instance of the key.
type observerRow struct {
	Instance string          `json:"instance"`
	Source   string          `json:"source"`
	Value    json.RawMessage `json:"value"`
	TS       time.Time       `json:"ts"`
	Endpoint bool            `json:"endpoint"`
}

// TestEachLiveObserverOfOneKeyIsReadAPI drives the observer list through a
// real push, a real bus and the metrics and properties reads: two endpoints of
// one component each report its own room-temperature and video-input, so both
// land at the empty instance as two observers of one instance. The owner-level
// value stays the reduction (newest for a metric, worst case for a property's
// is), and each read also lists every live observer's latest, newest first, so
// a page can show what its own endpoint observed when it is not the one shown.
// A key with one observer carries no list.
func TestEachLiveObserverOfOneKeyIsReadAPI(t *testing.T) {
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
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "bar-1"}, all, all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}
	comp := "bar-1"
	for _, ep := range []struct{ transport, target string }{{"tcp", "10.0.0.2:23"}, {"ssh", "10.0.0.2:22"}} {
		if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: ep.transport, Component: &comp,
			Params: []byte(`{"target":"` + ep.target + `"}`)}, all); err != nil {
			t.Fatalf("create the %s endpoint: %v", ep.transport, err)
		}
	}
	if _, err := gw.SetProperty(ctx, "", "component", "bar-1", "video-input", "", json.RawMessage(`"hdmi1"`), all, all); err != nil {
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
	push := func(source string, metrics, props []map[string]any, at time.Duration) {
		t.Helper()
		for _, m := range append(metrics, props...) {
			m["ts"] = base.Add(at).Format(time.RFC3339)
		}
		body := map[string]any{"owner": map[string]any{"kind": "component", "ref": "bar-1"}, "source": source}
		if len(metrics) > 0 {
			body["metrics"] = metrics
		}
		if len(props) > 0 {
			body["properties"] = props
		}
		c.do(tok, http.MethodPost, "/telemetry:push", body, http.StatusAccepted)
	}
	// ssh first, disagreeing with want; tcp a minute newer, agreeing. Only tcp
	// reports uptime.
	push("ssh", []map[string]any{{"name": "room-temperature", "value": 21}}, []map[string]any{{"name": "video-input", "value": "hdmi2"}}, 0)
	push("tcp", []map[string]any{{"name": "room-temperature", "value": 23}, {"name": "uptime", "value": 60}}, []map[string]any{{"name": "video-input", "value": "hdmi1"}}, time.Minute)

	type metricRow struct {
		Name          string          `json:"metric_type_name"`
		Value         json.RawMessage `json:"value"`
		Instance      string          `json:"instance"`
		Source        string          `json:"source"`
		InstanceCount int             `json:"instance_count"`
		Observers     []observerRow   `json:"observers"`
	}
	readMetrics := func() map[string]metricRow {
		var body struct {
			Metrics []metricRow `json:"metrics"`
		}
		if err := json.Unmarshal(c.do(tok, http.MethodGet, "/components/bar-1/metrics", nil, http.StatusOK), &body); err != nil {
			t.Fatalf("decode metrics: %v", err)
		}
		out := map[string]metricRow{}
		for _, m := range body.Metrics {
			out[m.Name] = m
		}
		return out
	}
	waitFor(t, "both observers' room-temperature", func() bool {
		m, ok := readMetrics()["room-temperature"]
		return ok && len(m.Observers) == 2
	})
	ms := readMetrics()
	rt := ms["room-temperature"]
	if string(rt.Value) != "23" || rt.Instance != "" || rt.Source != "tcp" || rt.InstanceCount != 1 {
		t.Fatalf("room-temperature owner-level: want the newest (23 by tcp) at the one empty instance, got %+v", rt)
	}
	if o := rt.Observers; o[0].Source != "tcp" || string(o[0].Value) != "23" || o[1].Source != "ssh" || string(o[1].Value) != "21" ||
		o[0].Instance != "" || o[1].Instance != "" || !o[0].Endpoint || !o[1].Endpoint || !o[0].TS.After(o[1].TS) {
		t.Fatalf("room-temperature observers: want tcp 23 then ssh 21, both endpoints at the empty instance, got %+v", o)
	}
	if up := ms["uptime"]; up.Observers != nil {
		t.Fatalf("uptime has one observer: want no observer list, got %+v", up.Observers)
	}

	var props struct {
		Properties []struct {
			Name           string `json:"property_type_name"`
			Reconciliation *struct {
				Is        json.RawMessage `json:"is"`
				IsSource  string          `json:"is_source"`
				Drift     bool            `json:"drift"`
				Observers []observerRow   `json:"observers"`
			} `json:"reconciliation"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(c.do(tok, http.MethodGet, "/components/bar-1/properties", nil, http.StatusOK), &props); err != nil {
		t.Fatalf("decode properties: %v", err)
	}
	for _, p := range props.Properties {
		if p.Name != "video-input" {
			continue
		}
		r := p.Reconciliation
		if r == nil || string(r.Is) != `"hdmi2"` || r.IsSource != "ssh" || !r.Drift {
			t.Fatalf("video-input is: want the worst case (hdmi2 by ssh) in drift, got %+v", r)
		}
		if o := r.Observers; len(o) != 2 || o[0].Source != "tcp" || string(o[0].Value) != `"hdmi1"` || o[1].Source != "ssh" || string(o[1].Value) != `"hdmi2"` || !o[0].Endpoint {
			t.Fatalf("video-input observers: want tcp hdmi1 then ssh hdmi2, got %+v", o)
		}
		return
	}
	t.Fatal("no video-input row")
}
