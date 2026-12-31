package outpost_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/hyperscaleav/omniglass/internal/outpost/identity/identitytest"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/outpost"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/jackc/pgx/v5"
)

// #3091 end to end: a property a poll reads says when it was last observed,
// the last batch that delivered it (its series' stamp), over the real wire
// (Postgres, the bus and its consumer, a real outpost, an http device). The
// value is stored only when it changes, so a second run reading the same
// value writes no row, yet observed_at advances; a run the device fails
// delivers nothing and leaves it where it was. A metric's observed_at is its
// newest sample's time.
func TestAPropertySaysWhenItWasLastObserved(t *testing.T) {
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
	ownerTok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatal(err)
	}

	var failing atomic.Bool
	dev := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/status" || failing.Load() {
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"power":"on","temp":41}`))
	}))
	defer dev.Close()
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(dev.URL, "http://"))

	if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "disp-status", Label: "Display status", Version: "1.0.0", Spec: []byte(`{"version": 1, "transport": "http",
		"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "port", "kind": "number"}],
		"polls": [{"name": "status", "schedule": {"every": "30s"}, "request": {"path": "/status"},
			"emits": [{"name": "power-state", "extract": {"jsonpath": "power"}},
			          {"name": "temperature", "extract": {"jsonpath": "temp"}}]}]}`)}); err != nil {
		t.Fatalf("create a driver: %v", err)
	}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge-o"}, all, all); err != nil {
		t.Fatal(err)
	}
	token := "enroll-token-observed"
	sum := sha256.Sum256([]byte(token))
	if _, err := gw.SetEnrollmentToken(ctx, "", "edge-o", hex.EncodeToString(sum[:]), all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "disp-o"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	comp, drv, outpostName := "disp-o", "disp-status", "edge-o"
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
	run := func() {
		t.Helper()
		if _, err := outpost.Run(ctx, outpost.Config{ServerURL: apiSrv.URL, Name: "edge-o", Token: enrollment(t, token, srv), IdentityDir: identitytest.Dir(t, token), Once: true}); err != nil {
			t.Fatalf("outpost run: %v", err)
		}
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)

	property := func() storage.EffectiveProperty {
		t.Helper()
		eff, err := gw.EffectiveProperties(ctx, "component", "disp-o", all)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range eff {
			if e.PropertyTypeName == "power-state" {
				return e
			}
		}
		return storage.EffectiveProperty{}
	}
	// waitObserved waits for power-state's observed_at to pass after.
	waitObserved := func(after time.Time) time.Time {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			if e := property(); e.ObservedAt != nil && e.ObservedAt.After(after) {
				return *e.ObservedAt
			}
			if time.Now().After(deadline) {
				e := property()
				t.Fatalf("power-state observed_at = %v, want one after %v (reconciliation %+v)", e.ObservedAt, after, e.Reconciliation)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	propertyRows := func() int {
		t.Helper()
		var n int
		if err := conn.QueryRow(ctx, `select count(*) from property p join property_type k on k.id = p.property_type_id
			where p.component_id = (select id from component where name = 'disp-o') and k.name = 'power-state'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// age moves every stamp and row a minute back, past the stamp's
	// coalescing window, as a poll's next run would find them.
	age := func() {
		t.Helper()
		if _, err := conn.Exec(ctx, `update property_observed set observed_at = observed_at - interval '1 minute';
			update property set ts = ts - interval '1 minute'`); err != nil {
			t.Fatal(err)
		}
	}

	run()
	first := waitObserved(time.Time{})
	if n := propertyRows(); n != 1 {
		t.Fatalf("the first run stored %d power-state rows, want 1", n)
	}
	var temp *storage.EffectiveMetric
	ms, err := gw.EffectiveMetrics(ctx, "component", "disp-o", all)
	if err != nil {
		t.Fatal(err)
	}
	for i := range ms {
		if ms[i].MetricTypeName == "temperature" {
			temp = &ms[i]
		}
	}
	if temp == nil || temp.ObservedAt == nil {
		t.Fatalf("temperature = %+v, want a sample with its observed_at", temp)
	}
	var sampled time.Time
	if err := conn.QueryRow(ctx, `select max(m.ts) from metric m join metric_series s on s.id = m.series_id
		join metric_type k on k.id = s.metric_type_id
		where s.owner_id = (select id from component where name = 'disp-o') and k.name = 'temperature'`).Scan(&sampled); err != nil {
		t.Fatal(err)
	}
	if !temp.ObservedAt.Equal(sampled) {
		t.Errorf("temperature observed_at = %v, want its newest sample's time %v", *temp.ObservedAt, sampled)
	}

	age()
	aged := *property().ObservedAt
	run()
	second := waitObserved(aged)
	if !second.After(first) && !second.Equal(first) {
		t.Errorf("observed_at went back from %v to %v", first, second)
	}
	if n := propertyRows(); n != 1 {
		t.Errorf("an unchanged second run stored %d power-state rows, want still 1", n)
	}
	if !second.After(aged) {
		t.Errorf("observed_at %v did not advance past %v on an unchanged read", second, aged)
	}

	age()
	held := *property().ObservedAt
	failing.Store(true)
	run()
	// The failed run's collection-failed lands; give it the time the
	// successful runs took to land, then read the stamp unmoved.
	deadline := time.Now().Add(5 * time.Second)
	for {
		var n int
		if err := conn.QueryRow(ctx, `select count(*) from event e join event_type k on k.id = e.event_type_id
			where e.component_id = (select id from component where name = 'disp-o') and k.name = 'collection-failed'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the failed run's collection-failed never landed")
		}
		time.Sleep(25 * time.Millisecond)
	}
	if got := property().ObservedAt; got == nil || !got.Equal(held) {
		t.Errorf("a failed run moved observed_at to %v, want it held at %v", got, held)
	}

	// The properties read serves it as the row's observed_at.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiSrv.URL+"/api/v1/components/disp-o/properties", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+ownerTok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		Properties []struct {
			Name       string     `json:"property_type_name"`
			ObservedAt *time.Time `json:"observed_at"`
		} `json:"properties"`
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET properties: %s", resp.Status)
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	served := false
	for _, p := range body.Properties {
		if p.Name == "power-state" {
			served = p.ObservedAt != nil && p.ObservedAt.Equal(held)
		}
	}
	if !served {
		t.Errorf("GET properties = %+v, want power-state observed at %v", body.Properties, held)
	}
}
