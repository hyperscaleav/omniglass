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
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/jackc/pgx/v5"
)

// #3091 over HTTP: each value read says when its value was last observed.
// A probe's readings on the reachability read take the endpoint's
// reachability probe's last complete run, not the time the reading last
// changed (a driver poll's read on the same endpoint times none of them); a
// metric takes its newest sample's time, and an unsampled one carries none.
// A polled property's is proven end to end in internal/outpost
// (TestAPropertySaysWhenItsPollLastReadIt).
func TestValueReadsSayWhenLastObserved(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := seededDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	ownerTok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "disp-1"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var ep string
	if err := conn.QueryRow(ctx, `insert into endpoint (name, transport, component, params)
		values ('disp-1-tcp', 'tcp', (select id from component where name = 'disp-1'), '{"target":"10.20.4.11","port":5000}'::jsonb)
		returning id`).Scan(&ep); err != nil {
		t.Fatal(err)
	}

	changed := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Millisecond)
	if err := insertProperties(ctx, gw, []storage.PropertySampleWrite{
		{OwnerKind: "component", OwnerID: "disp-1", Key: "endpoint-reachable", Instance: "disp-1-tcp", Value: "up", Source: "disp-1-tcp", TS: changed},
		{OwnerKind: "component", OwnerID: "disp-1", Key: "tcp-open", Instance: "disp-1-tcp", Value: "open", Source: "disp-1-tcp", TS: changed},
		{OwnerKind: "component", OwnerID: "disp-1", Key: "endpoint-responsive", Instance: "disp-1-tcp", Value: "up", Source: "disp-1-tcp", TS: changed},
	}); err != nil {
		t.Fatal(err)
	}
	sampled := changed.Add(5 * time.Minute)
	if err := insertMetrics(ctx, gw, []storage.MetricSampleWrite{
		{OwnerKind: "component", OwnerID: "disp-1", Key: "tcp-connect-time", Instance: "disp-1-tcp", Value: 3.1, Source: "disp-1-tcp", TS: sampled},
	}); err != nil {
		t.Fatal(err)
	}
	// The probe's last complete run, and a driver poll's on the same endpoint,
	// which no probe reading takes.
	probed := time.Now().UTC().Add(-20 * time.Second).Truncate(time.Microsecond)
	for _, sql := range []string{
		`insert into task (id, mode, endpoint_id, spec) values ('probe-1', 'poll', '` + ep + `'::uuid, '{}'::jsonb)`,
		`insert into task (id, mode, endpoint_id, spec) values ('poll-1', 'poll', '` + ep + `'::uuid, '{"function":"status"}'::jsonb)`,
	} {
		if _, err := conn.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := conn.Exec(ctx, `insert into poll_read (task_id, read_at) values ('probe-1', $1), ('poll-1', $2)`, probed, probed.Add(10*time.Second)); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	type reachBody struct {
		Endpoints []struct {
			Reachability *struct {
				TS         time.Time  `json:"ts"`
				ObservedAt *time.Time `json:"observed_at"`
			} `json:"reachability"`
			Responsive *struct {
				ObservedAt *time.Time `json:"observed_at"`
			} `json:"responsive"`
			Layers []struct {
				Check      string     `json:"check"`
				TS         time.Time  `json:"ts"`
				ObservedAt *time.Time `json:"observed_at"`
			} `json:"layers"`
		} `json:"endpoints"`
	}
	var reach reachBody
	if err := json.Unmarshal(c.do(ownerTok, http.MethodGet, "/components/disp-1/reachability", nil, http.StatusOK), &reach); err != nil {
		t.Fatal(err)
	}
	if len(reach.Endpoints) != 1 || reach.Endpoints[0].Reachability == nil || len(reach.Endpoints[0].Layers) == 0 {
		t.Fatalf("reachability = %+v, want one endpoint with a verdict and a layer", reach)
	}
	e := reach.Endpoints[0]
	if got := e.Reachability.ObservedAt; got == nil || !got.Equal(probed) {
		t.Errorf("verdict observed_at = %v, want the probe's last run %v (it last changed %v)", got, probed, e.Reachability.TS)
	}
	if got := e.Layers[0].ObservedAt; got == nil || !got.Equal(probed) {
		t.Errorf("%s layer observed_at = %v, want the probe's last run %v", e.Layers[0].Check, got, probed)
	}
	if e.Responsive == nil || e.Responsive.ObservedAt == nil || !e.Responsive.ObservedAt.Equal(probed) {
		t.Errorf("responsive = %+v, want observed at the probe's last run %v", e.Responsive, probed)
	}

	// A refusal gating the responsive rung stops the probe climbing it, so its
	// last reading freezes: it keeps its value and loses observed_at, while the
	// rung below, still probed every run, keeps it.
	if err := insertProperties(ctx, gw, []storage.PropertySampleWrite{
		{OwnerKind: "component", OwnerID: "disp-1", Key: "endpoint-rejection", Instance: "disp-1-tcp", Value: "responsive protocol 9f86d081", Source: "disp-1-tcp", TS: changed.Add(time.Minute)},
	}); err != nil {
		t.Fatal(err)
	}
	var gated reachBody
	if err := json.Unmarshal(c.do(ownerTok, http.MethodGet, "/components/disp-1/reachability", nil, http.StatusOK), &gated); err != nil {
		t.Fatal(err)
	}
	g := gated.Endpoints[0]
	if g.Responsive == nil || g.Responsive.ObservedAt != nil {
		t.Errorf("gated responsive = %+v, want its reading with no observed_at", g.Responsive)
	}
	if len(g.Layers) == 0 || g.Layers[0].ObservedAt == nil {
		t.Errorf("gated layers = %+v, want the port layer still observed", g.Layers)
	}

	var metrics struct {
		Metrics []struct {
			Name       string     `json:"metric_type_name"`
			IsSampled  bool       `json:"is_sampled"`
			ObservedAt *time.Time `json:"observed_at"`
		} `json:"metrics"`
	}
	if err := json.Unmarshal(c.do(ownerTok, http.MethodGet, "/components/disp-1/metrics", nil, http.StatusOK), &metrics); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range metrics.Metrics {
		if m.Name == "tcp-connect-time" {
			found = true
			if m.ObservedAt == nil || !m.ObservedAt.Equal(sampled) {
				t.Errorf("tcp-connect-time observed_at = %v, want its sample's time %v", m.ObservedAt, sampled)
			}
		}
		if !m.IsSampled && m.ObservedAt != nil {
			t.Errorf("%s is unsampled yet observed at %v", m.Name, *m.ObservedAt)
		}
	}
	if !found {
		t.Fatalf("metrics = %+v, want tcp-connect-time", metrics)
	}
}
