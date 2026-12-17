package simoutpost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/sim/impair"
)

// The booking service end to end (#1370, #1743, #3633): the simulator runs it
// beside its outpost with the token the lab minted, its records land on the
// system its observation relationship names, the fault an operator plants on it
// silences it (TestAnOperatorSilencesAPusher), and two minutes of quiet raise
// one not-heard alarm on it.
func TestTheBookingServiceLandsItsRecordsAndSaysWhenItGoesQuiet(t *testing.T) {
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
	sys, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "boardroom"}, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	const name = "hq-booking-1"
	product := "booking-service"
	comp, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: name, ProductName: &product}, all, all, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	if err := devseed.GrantPusher(ctx, gw, "", name, comp.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateRelationship(ctx, "", storage.RelationshipSpec{
		Type: relationship.TypeObservation, UpstreamKind: relationship.KindComponent, Upstream: comp.ID,
		DownstreamKind: relationship.KindSystem, Downstream: sys.ID, Key: "booking-room-id", Value: "boardroom", By: relationship.BySeed,
	}, storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all}); err != nil {
		t.Fatal(err)
	}
	tok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.SetMachineToken(ctx, "", name, hash, prefix); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge-s"}, all, all); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("sim-secret"))
	if _, err := gw.SetEnrollmentToken(ctx, "", "edge-s", hex.EncodeToString(sum[:]), all); err != nil {
		t.Fatal(err)
	}
	busSrv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, gw)
	if err != nil {
		t.Fatal(err)
	}
	defer busSrv.Shutdown()
	apiSrv := httptest.NewServer(api.NewHandler(gw, api.WithTelemetryPublisher(busSrv), api.WithNatsURL(busSrv.ClientURL())))
	defer apiSrv.Close()

	w := bookingWorld(map[string]string{name: "boardroom"})
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- Run(runCtx, Config{ServerURL: apiSrv.URL, Name: "edge-s", Token: "sim-secret", World: w,
			Pushers: []Pusher{{Name: name, Profile: product, Token: tok}}, Poll: 100 * time.Millisecond, FlushEvery: 100 * time.Millisecond})
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Run returned %v", err)
		}
	}()
	eventually(t, "the system's bookings", func() bool {
		ms, err := gw.EffectiveMetrics(ctx, "system", sys.ID, all)
		if err != nil {
			return false
		}
		counted := slices.ContainsFunc(ms, func(m storage.EffectiveMetric) bool { return m.MetricTypeName == "booking-count" && m.IsSampled })
		st, err := gw.LatestValue(ctx, "system", sys.ID, "booking-state", "", "observed", all)
		return counted && err == nil && st != nil && (string(st.Value) == `"booked"` || string(st.Value) == `"free"`)
	})

	// The operator plants the fault, and the simulator learns of it by the
	// service's name, since it holds no endpoint to be listed by.
	if _, err := gw.SetSimImpairment(ctx, "", comp.ID, impair.Impairment{Faults: []impair.ComponentFault{{Name: "stops-pushing"}}}); err != nil {
		t.Fatal(err)
	}
	broken, err := gw.PusherSimImpairments(ctx, []string{name, "no-such-service"})
	if err != nil || len(broken) != 1 || len(broken[name].Faults) != 1 {
		t.Fatalf("broken pushers = %v, %v; want the booking service's one fault", broken, err)
	}

	// Two minutes is as long as its driver lets it be quiet. Nothing here waits
	// that out: the time it was last heard is moved back instead, again if a push
	// slipped in before the simulator heard of the fault.
	open := func() int {
		alarms, err := gw.ListAlarms(ctx, name, storage.AlarmFilter{})
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, a := range alarms {
			if a.RaisedByRule != nil && *a.RaisedByRule == "not-heard" && a.ClearedAt == nil {
				n++
			}
		}
		return n
	}
	if n := open(); n != 0 {
		t.Errorf("a service heard just now has %d open not-heard alarms, want none", n)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	eventually(t, "one not-heard alarm on the quiet service", func() bool {
		for _, q := range []string{
			`update component_push_live set last_pushed_at = now() - interval '3 minutes'`,
			`update pushed_component_watch set waiting_since = now() - interval '10 minutes'`,
		} {
			if _, err := conn.Exec(ctx, q); err != nil {
				t.Fatal(err)
			}
		}
		now := time.Now()
		if _, err := gw.RecordHeardAges(ctx, now, now.Add(-storage.HeardAgeEvery)); err != nil {
			t.Fatal(err)
		}
		return open() == 1
	})
}
