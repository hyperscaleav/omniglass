package outpost_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"github.com/hyperscaleav/omniglass/internal/outpost/identity/identitytest"
	"net"
	"net/http/httptest"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/outpost"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/surface"
	"github.com/hyperscaleav/omniglass/sim/surface/snmp"
	"github.com/jackc/pgx/v5"
)

// #2853 end to end: an snmp driver walks a simulated agent's fan table over
// the real wire (Postgres, the bus and its consumer, a real outpost, the
// simulator's v2c agent), each row one instance of fan-speed named by the
// table's name column, its endpoint the source, and the walk a complete
// table read. A row the agent gains is collected on the next poll with no
// driver edit, and a row it loses is no longer live after the next complete
// walk. A walk past its row cap lands the rows read before it, faults naming
// the cap, and records no table read.
func TestAnSNMPWalkLandsOneInstancePerRowAndFollowsTheTable(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server + the simulator")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	storagetest.SeedLabCatalog(t, gw)
	all := scope.Set{All: true}

	const nameCol, speedCol = "1.3.6.1.4.1.55555.1.2.1.2", "1.3.6.1.4.1.55555.1.2.1.3"
	names := map[string]string{"1": "intake", "2": "exhaust", "3": "psu", "4": "spare"}
	var mu sync.Mutex
	rows := []string{"1", "2", "3"}
	agent := sim.NewComponent("rack", "rack-host", net.ParseIP("127.0.0.1"), "p", 1, map[string]any{})
	agent.AttachSubtrees(snmp.Table{
		Path: "status.fans",
		Rows: func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(rows) },
		Columns: []snmp.Column{
			{OID: nameCol, Kind: surface.KindOctetString, Get: func(i string) any { return names[i] }},
			{OID: speedCol, Kind: surface.KindGauge32, Get: func(i string) any { n, _ := strconv.Atoi(i); return uint(1000 + 100*n) }},
		},
	}.Subtree())
	if err := agent.StartSNMP(0, "rack-ro"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(agent.StopSNMP)
	host, port, _ := net.SplitHostPort(agent.SNMPAddr().String())

	d, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "rack-fans-snmp", Label: "Rack fans (SNMP)", Version: "1.0.0", Spec: []byte(`{"version": 1, "transport": "snmp",
		"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "port", "kind": "number", "default": "161"},
			{"name": "community", "kind": "secret", "secret_type": "snmp-community", "required": true}],
		"polls": [{"name": "fans", "schedule": {"every": "30s"},
			"request": {"walk": {"columns": ["` + nameCol + `", "` + speedCol + `"], "max_repetitions": 2}},
			"row": "fan", "instance": {"oid": "` + nameCol + `"},
			"emits": [{"name": "fan-speed", "extract": {"oid": "` + speedCol + `"}}]}]}`)})
	if err != nil {
		t.Fatalf("create a driver walking its fan table: %v", err)
	}
	if _, err := gw.CreateSecret(ctx, "", storage.SecretSpec{Name: "rack-community", SecretType: "snmp-community", OwnerKind: "platform",
		Fields: map[string]string{"community": "rack-ro"}}, all, scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge-w"}, all, all); err != nil {
		t.Fatal(err)
	}
	token := "enroll-token-walk"
	sum := sha256.Sum256([]byte(token))
	if _, err := gw.SetEnrollmentToken(ctx, "", "edge-w", hex.EncodeToString(sum[:]), all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "rack-w"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	comp, drv, outpostName := "rack-w", "rack-fans-snmp", "edge-w"
	if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{
		Driver: &drv, Component: &comp, Outpost: &outpostName, Choice: storage.AnyOutpost,
		Inputs: map[string]string{"host": host, "port": port, "community": "rack-community"}, SecretRead: all, SecretBind: all, SecretAdmin: scope.Set{All: true},
	}, all); err != nil {
		t.Fatal(err)
	}
	// A second driver caps its walk at two rows, on its own component: a
	// three-row table passes it.
	capped := strings.Replace(string(d.Spec), `"max_repetitions": 2`, `"max_repetitions": 2, "max_rows": 2`, 1)
	if !strings.Contains(capped, `"max_rows": 2`) {
		t.Fatalf("the capped spec did not take its cap: %s", capped)
	}
	if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "rack-fans-capped", Label: "Rack fans (capped)", Version: "1.0.0", Spec: []byte(capped)}); err != nil {
		t.Fatalf("create the capped driver: %v", err)
	}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "rack-c"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	cappedComp, cappedDrv := "rack-c", "rack-fans-capped"
	cappedEP, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{
		Driver: &cappedDrv, Component: &cappedComp, Outpost: &outpostName, Choice: storage.AnyOutpost,
		Inputs: map[string]string{"host": host, "port": port, "community": "rack-community"}, SecretRead: all, SecretBind: all, SecretAdmin: scope.Set{All: true},
	}, all)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, gw)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown()
	apiSrv := httptest.NewServer(api.NewHandler(gw, api.WithNatsURL(srv.ClientURL()), api.WithBusCA(srv.CACert())))
	defer apiSrv.Close()
	poll := func() {
		t.Helper()
		if _, err := outpost.Run(ctx, outpost.Config{ServerURL: apiSrv.URL, Name: "edge-w", Token: enrollment(t, token, srv), IdentityDir: identitytest.Dir(t, token), Once: true}); err != nil {
			t.Fatalf("outpost run: %v", err)
		}
	}

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	seriesOf := func(comp string) []string {
		t.Helper()
		rs, err := conn.Query(ctx, `select t.name || '[' || s.instance || ']@' || s.source from metric_series s
			join metric_type t on t.id = s.metric_type_id
			where s.owner_id = (select id from component where name = $1) and s.provenance = 'observed'
			  and t.name = 'fan-speed'`, comp)
		if err != nil {
			t.Fatal(err)
		}
		got, err := pgx.CollectRows(rs, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		sort.Strings(got)
		return got
	}
	series := func() []string { return seriesOf("rack-w") }
	live := func() []string {
		t.Helper()
		m := metricsOf(t, gw, "rack-w")["fan-speed"]
		var out []string
		for _, i := range m.Instances {
			if i.Presence == storage.PresenceLive {
				out = append(out, i.Instance)
			}
		}
		sort.Strings(out)
		return out
	}
	waitFor := func(what string, read func() []string, want ...string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for got := read(); strings.Join(got, " ") != strings.Join(want, " "); got = read() {
			if time.Now().After(deadline) {
				t.Fatalf("%s = %v, want %v", what, got, want)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}

	poll()
	waitFor("the first walk's series", series, "fan-speed[exhaust]@snmp", "fan-speed[intake]@snmp", "fan-speed[psu]@snmp")
	waitFor("the first walk's live rows", live, "exhaust", "intake", "psu")
	if v := metricsOf(t, gw, "rack-w")["fan-speed"]; v.InstanceCount != 3 {
		t.Fatalf("fan-speed on rack-w: want 3 live rows, got %+v", v)
	}

	// The capped walk: the two rows read before the cap land, a fault names
	// the cap, and no table read is recorded, so no row is judged by it.
	waitFor("the capped walk's series", func() []string { return seriesOf("rack-c") }, "fan-speed[exhaust]@snmp", "fan-speed[intake]@snmp")
	var reads int
	if err := conn.QueryRow(ctx, `select count(*) from table_read where endpoint_id = $1::uuid`, cappedEP.ID).Scan(&reads); err != nil || reads != 0 {
		t.Fatalf("the capped walk recorded %d table reads (%v), want none", reads, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		evs, err := gw.ListComponentEvents(ctx, "rack-c", storage.HistoryRange{}, 20, storage.EventFilter{})
		if err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(evs, func(e storage.Event) bool {
			return e.Key == "collection-failed" && strings.Contains(e.Message, "cap of 2 rows (max_rows)")
		}) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no collection-failed naming the cap on rack-c: %+v", evs)
		}
		time.Sleep(25 * time.Millisecond)
	}

	mu.Lock()
	rows = []string{"1", "3", "4"}
	mu.Unlock()
	poll()
	waitFor("the second walk's live rows", live, "intake", "psu", "spare")
	waitFor("every series the walks landed", series, "fan-speed[exhaust]@snmp", "fan-speed[intake]@snmp", "fan-speed[psu]@snmp", "fan-speed[spare]@snmp")

	// A spec whose poll stops walking the table keeps none of its rows
	// live (#1217's rule carried over), though it still emits the key.
	if _, err := gw.UpdateDriver(ctx, "", d.ID, storage.DriverPatch{Spec: []byte(`{"version": 1, "transport": "snmp",
		"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "port", "kind": "number", "default": "161"},
			{"name": "community", "kind": "secret", "secret_type": "snmp-community", "required": true}],
		"polls": [{"name": "fans", "schedule": {"every": "30s"}, "request": {"get": ["` + speedCol + `.1"]},
			"emits": [{"name": "fan-speed", "extract": {"oid": "` + speedCol + `.1"}}]}]}`)}); err != nil {
		t.Fatalf("stop walking the table: %v", err)
	}
	if got := live(); len(got) != 0 {
		t.Fatalf("a poll walking no table keeps rows %v live, want none", got)
	}
}
