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

// TestReachabilityServesTheReasonTheTransportRungReadsAsItDoes (#2567): a
// datagram endpoint's responsive rung lands down with a reason the verdict does
// not carry, so the read serves it beside the reading: refused for a port that
// answered ICMP port-unreachable, timeout for silence. A reading whose reason
// was never stored (an outpost from before the key) serves none, and the
// console then reads it as silence. Skipped under -short.
func TestReachabilityServesTheReasonTheTransportRungReadsAsItDoes(t *testing.T) {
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
		t.Fatalf("mint owner: %v", err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "panel-1"}, all, all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `insert into endpoint (name, transport, component, params) values
		('closed', 'udp', (select id from component where name = 'panel-1'), '{"target":"127.60.0.9:51327"}'::jsonb),
		('silent', 'snmp', (select id from component where name = 'panel-1'), '{"target":"127.60.0.9:161"}'::jsonb),
		('legacy', 'udp', (select id from component where name = 'panel-1'), '{"target":"127.60.0.9:51328"}'::jsonb)`); err != nil {
		t.Fatalf("insert endpoints: %v", err)
	}
	at := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	prop := func(key, instance, value string) storage.PropertySampleWrite {
		return storage.PropertySampleWrite{OwnerKind: "component", OwnerID: "panel-1", Key: key, Instance: instance, Value: value, Source: instance, TS: at}
	}
	if err := insertProperties(ctx, gw, []storage.PropertySampleWrite{
		prop("endpoint-responsive", "closed", "down"),
		prop("endpoint-responsive-reason", "closed", "refused"),
		prop("endpoint-responsive", "silent", "down"),
		prop("endpoint-responsive-reason", "silent", "timeout"),
		prop("endpoint-responsive", "legacy", "down"),
	}); err != nil {
		t.Fatalf("insert samples: %v", err)
	}

	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	out := c.do(ownerTok, http.MethodGet, "/components/panel-1/reachability", nil, http.StatusOK)
	var r struct {
		Endpoints []struct {
			Endpoint   string `json:"endpoint"`
			Responsive *struct {
				Value  string `json:"value"`
				Reason string `json:"reason"`
			} `json:"responsive"`
		} `json:"endpoints"`
	}
	if err := json.Unmarshal(out, &r); err != nil {
		t.Fatalf("decode: %v", err)
	}
	want := map[string]string{"closed": "refused", "silent": "timeout", "legacy": ""}
	seen := 0
	for _, e := range r.Endpoints {
		w, ok := want[e.Endpoint]
		if !ok {
			continue
		}
		seen++
		if e.Responsive == nil || e.Responsive.Value != "down" || e.Responsive.Reason != w {
			t.Errorf("%s responsive = %+v, want down with reason %q", e.Endpoint, e.Responsive, w)
		}
	}
	if seen != len(want) {
		t.Fatalf("read %d of the %d endpoints: %s", seen, len(want), out)
	}
}
