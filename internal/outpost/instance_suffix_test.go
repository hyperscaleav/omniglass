package outpost_test

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"github.com/hyperscaleav/omniglass/internal/outpost/identity/identitytest"
	"net"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/outpost"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/jackc/pgx/v5"
)

// #1252 end to end: a driver whose poll emits fan-speed[intake] and
// fan-speed[exhaust] lands two instances of one type on its component, over
// the real wire (Postgres, the bus and its consumer, a real outpost, a line
// server). The endpoint that collected them is each one's source, and the
// unsuffixed temperature beside them lands at the empty instance.
func TestASuffixedEmitLandsAtItsInstance(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	storagetest.SeedLabCatalog(t, gw)
	all := scope.Set{All: true}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					if strings.TrimSpace(line) == "GET FANS" {
						_, _ = c.Write([]byte("INTAKE 1200 EXHAUST 1400 TEMP 41\r\n"))
					}
				}
			}(c)
		}
	}()
	host, port, _ := net.SplitHostPort(ln.Addr().String())

	if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "rack-fans", Label: "Rack fans", Version: "1.0.0", Spec: []byte(`{"version": 1, "transport": "tcp",
		"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "port", "kind": "number"}],
		"polls": [{"name": "fans", "schedule": {"every": "30s"}, "request": {"line": "GET FANS"},
			"emits": [
				{"name": "fan-speed[intake]", "extract": {"regex": "INTAKE (\\d+)"}},
				{"name": "fan-speed[exhaust]", "extract": {"regex": "EXHAUST (\\d+)"}},
				{"name": "temperature", "extract": {"regex": "TEMP (\\d+)"}}]}]}`)}); err != nil {
		t.Fatalf("create a driver emitting fan-speed at two instances: %v", err)
	}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge-i"}, all, all); err != nil {
		t.Fatal(err)
	}
	token := "enroll-token-instance"
	sum := sha256.Sum256([]byte(token))
	if _, err := gw.SetEnrollmentToken(ctx, "", "edge-i", hex.EncodeToString(sum[:]), all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "rack-i"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	comp, drv, outpostName := "rack-i", "rack-fans", "edge-i"
	if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{
		Driver: &drv, Component: &comp, Outpost: &outpostName, Choice: storage.AnyOutpost,
		Inputs: map[string]string{"host": host, "port": port}, SecretRead: all, SecretBind: all, SecretAdmin: scope.Set{All: true},
	}, all); err != nil {
		t.Fatal(err)
	}
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, gw)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown()
	apiSrv := httptest.NewServer(api.NewHandler(gw, api.WithNatsURL(srv.ClientURL()), api.WithBusCA(srv.CACert())))
	defer apiSrv.Close()
	if _, err := outpost.Run(ctx, outpost.Config{ServerURL: apiSrv.URL, Name: "edge-i", Token: enrollment(t, token, srv), IdentityDir: identitytest.Dir(t, token), Once: true}); err != nil {
		t.Fatalf("outpost run: %v", err)
	}

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	series := func() []string {
		t.Helper()
		rows, err := conn.Query(ctx, `select t.name || '[' || s.instance || ']@' || s.source from metric_series s
			join metric_type t on t.id = s.metric_type_id
			where s.owner_id = (select id from component where name = 'rack-i') and s.provenance = 'observed'
			  and t.name in ('fan-speed', 'temperature')`)
		if err != nil {
			t.Fatal(err)
		}
		got, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		sort.Strings(got)
		return got
	}
	want := []string{"fan-speed[exhaust]@tcp", "fan-speed[intake]@tcp", "temperature[]@tcp"}
	deadline := time.Now().Add(5 * time.Second)
	for got := series(); strings.Join(got, " ") != strings.Join(want, " "); got = series() {
		if time.Now().After(deadline) {
			t.Fatalf("the poll landed series %v, want %v", got, want)
		}
		time.Sleep(25 * time.Millisecond)
	}
	m, ok := metricsOf(t, gw, "rack-i")["fan-speed"]
	if !ok || m.InstanceCount != 2 {
		t.Fatalf("fan-speed on rack-i: want 2 live instances, got %+v (present %v)", m, ok)
	}
}

// metricsOf is a component's effective metrics by name.
func metricsOf(t *testing.T, gw *storage.PG, comp string) map[string]storage.EffectiveMetric {
	t.Helper()
	ms, err := gw.EffectiveMetrics(context.Background(), "component", comp, scope.Set{All: true})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]storage.EffectiveMetric{}
	for _, m := range ms {
		out[m.MetricTypeName] = m
	}
	return out
}
