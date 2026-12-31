package bus_test

import (
	"context"
	"github.com/hyperscaleav/omniglass/internal/outpost/identity/identitytest"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// TestADriverValueLandsAtTheEmptyInstance (#2885, ADR-2877 point 2): an
// un-instanced driver emit is the component's own value, so it lands at the
// empty instance with the endpoint that collected it in source, on every
// lane. A probe key keeps its endpoint as its instance (ADR-2877 point 1):
// its value is about the endpoint, not observed by it. A driver emit that
// names its own instance keeps it.
func TestADriverValueLandsAtTheEmptyInstance(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "outpost-a"}, all, all); err != nil {
		t.Fatalf("create outpost: %v", err)
	}
	token := "secret-a"
	if _, err := gw.SetEnrollmentToken(ctx, "", "outpost-a", hashHex(token), all); err != nil {
		t.Fatalf("mint: %v", err)
	}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "proj-1"}, all, all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `insert into endpoint (name, transport, component, outpost_id, params) values
		('tcp', 'tcp', (select id from component where name = 'proj-1'), (select user_id from outpost where name = 'outpost-a'), '{"target":"127.0.0.1:1"}'::jsonb)`); err != nil {
		t.Fatalf("insert endpoint: %v", err)
	}
	if _, err := conn.Exec(ctx, `insert into task (id, mode, endpoint_id, enabled) values
		('t-a', 'poll', (select id from endpoint where name = 'tcp'), true)`); err != nil {
		t.Fatalf("insert task: %v", err)
	}

	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	nc, err := nats.Connect(srv.ClientURL(), busca.Trust(srv.CACert()), identitytest.Login(t, srv.ClientURL(), srv.CACert(), "outpost-a", token),
		nats.CustomInboxPrefix(collection.InboxPrefix("outpost-a")))
	if err != nil {
		t.Fatalf("connect outpost: %v", err)
	}
	defer nc.Close()

	tickTS := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	publishEvent(t, nc, "outpost-a", &ogv1.TelemetryBatch{
		OutpostId: "outpost-a",
		Groups: []*ogv1.TaskGroup{{
			TaskId: "t-a", Ts: timestamppb.New(tickTS),
			Metrics: []*ogv1.MetricSample{
				{Name: "temperature", Value: 41},
				{Name: "fan-speed", Value: 1200, Instance: "intake"},
				{Name: "tcp-connect-time", Value: 3},
			},
			Properties: []*ogv1.PropertySample{{Name: "video-input", ValueJson: `"hdmi1"`}},
		}},
	})
	waitMetric(t, ctx, gw, "proj-1", "tcp-connect-time", func(d *storage.MetricSample) bool { return d != nil && d.Value == 3 })

	type series struct{ instance, source string }
	read := func(q string) map[string]series {
		t.Helper()
		rows, err := conn.Query(ctx, q)
		if err != nil {
			t.Fatalf("read series: %v", err)
		}
		got, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (struct {
			key string
			s   series
		}, error) {
			var v struct {
				key string
				s   series
			}
			return v, r.Scan(&v.key, &v.s.instance, &v.s.source)
		})
		if err != nil {
			t.Fatalf("read series: %v", err)
		}
		out := map[string]series{}
		for _, v := range got {
			out[v.key] = v.s
		}
		return out
	}
	metrics := read(`select t.name, s.instance, s.source from metric_series s join metric_type t on t.id = s.metric_type_id
		where s.owner_id = (select id from component where name = 'proj-1') and s.provenance = 'observed'`)
	want := map[string]series{
		"temperature":      {"", "tcp"},
		"fan-speed":        {"intake", "tcp"},
		"tcp-connect-time": {"tcp", "tcp"},
	}
	for k, w := range want {
		if metrics[k] != w {
			t.Errorf("metric %s landed at instance %q source %q, want instance %q source %q", k, metrics[k].instance, metrics[k].source, w.instance, w.source)
		}
	}
	waitProperty(t, ctx, gw, "proj-1", "video-input", "", func(p *storage.PropertySample) bool { return p != nil })
	props := read(`select t.name, p.instance, p.source from property p join property_type t on t.id = p.property_type_id
		where p.component_id = (select id from component where name = 'proj-1') and p.provenance = 'observed' and t.name = 'video-input'`)
	if props["video-input"] != (series{"", "tcp"}) {
		t.Errorf("property video-input landed at instance %q source %q, want the empty instance from tcp", props["video-input"].instance, props["video-input"].source)
	}
}
