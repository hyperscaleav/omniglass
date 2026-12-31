package outpost_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"github.com/hyperscaleav/omniglass/internal/outpost/identity/identitytest"
	"net"
	"net/http"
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

// #2886 end to end: a driver whose poll reads its fans as a table (records
// with no identity, each named by its id) lands one instance of fan-speed per
// row on its own component, over the real wire (Postgres, the bus and its
// consumer, a real outpost, an http device). The endpoint that read the table
// is each row's source, and every row the complete read saw is live.
func TestATablePollLandsOneInstancePerRow(t *testing.T) {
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

	dev := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/fans" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"fans":[{"id":"intake","rpm":1200},{"id":"exhaust","rpm":1400},{"id":"psu","rpm":900}]}`))
	}))
	defer dev.Close()
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(dev.URL, "http://"))

	if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "rack-fans", Label: "Rack fans", Version: "1.0.0", Spec: []byte(`{"version": 1, "transport": "http",
		"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "port", "kind": "number"}],
		"polls": [{"name": "fans", "schedule": {"every": "30s"}, "request": {"path": "/fans"},
			"records": "fans", "row": "fan", "instance": {"jsonpath": "id"},
			"emits": [{"name": "fan-speed", "extract": {"jsonpath": "rpm"}}]}]}`)}); err != nil {
		t.Fatalf("create a driver reading its fans as a table: %v", err)
	}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge-t"}, all, all); err != nil {
		t.Fatal(err)
	}
	token := "enroll-token-table"
	sum := sha256.Sum256([]byte(token))
	if _, err := gw.SetEnrollmentToken(ctx, "", "edge-t", hex.EncodeToString(sum[:]), all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "rack-t"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	comp, drv, outpostName := "rack-t", "rack-fans", "edge-t"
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
	if _, err := outpost.Run(ctx, outpost.Config{ServerURL: apiSrv.URL, Name: "edge-t", Token: enrollment(t, token, srv), IdentityDir: identitytest.Dir(t, token), Once: true}); err != nil {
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
			where s.owner_id = (select id from component where name = 'rack-t') and s.provenance = 'observed'
			  and t.name = 'fan-speed'`)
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
	want := []string{"fan-speed[exhaust]@http", "fan-speed[intake]@http", "fan-speed[psu]@http"}
	deadline := time.Now().Add(5 * time.Second)
	for got := series(); strings.Join(got, " ") != strings.Join(want, " "); got = series() {
		if time.Now().After(deadline) {
			t.Fatalf("the poll landed series %v, want %v", got, want)
		}
		time.Sleep(25 * time.Millisecond)
	}
	m, ok := metricsOf(t, gw, "rack-t")["fan-speed"]
	if !ok || m.InstanceCount != 3 {
		t.Fatalf("fan-speed on rack-t: want 3 live rows, got %+v (present %v)", m, ok)
	}
}
