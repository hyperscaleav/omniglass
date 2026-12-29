package storage_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/sim/impair"
)

// TestSimImpairment proves an impairment is a persisted, audited fact about
// a simulated component that reaches its outpost's simulator: set, read,
// carried on the device list, refused when the network could not apply it,
// and cleared back to a healthy device.
func TestSimImpairment(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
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
	all := scope.Set{All: true}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge"}, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "dsp"}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	comp, outpost := "dsp", "edge"
	if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: "tcp", Component: &comp, Outpost: &outpost, Choice: storage.AnyOutpost,
		Params: []byte(`{"target":"127.60.0.5:1710"}`)}, all); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var id string
	if err := conn.QueryRow(ctx, `select id from component where name = 'dsp'`).Scan(&id); err != nil {
		t.Fatal(err)
	}

	if got, err := gw.GetSimImpairment(ctx, id); err != nil || !got.IsZero() {
		t.Fatalf("a fresh device: %+v (%v), want healthy", got, err)
	}
	want := impair.Impairment{LatencyMs: 250, JitterMs: 50, LossPct: 2.5,
		Faults: []impair.ComponentFault{{Name: "lamp-near-end"}, {Name: "no-sync", Input: "hdmi2"}}}
	// Faults are stored by name, so what is set in another order reads back
	// sorted (#3175).
	set := want
	set.Faults = []impair.ComponentFault{want.Faults[1], want.Faults[0]}
	if got, err := gw.SetSimImpairment(ctx, "", id, set); err != nil || !got.Equal(want) {
		t.Fatalf("set returned %+v (%v), want %+v", got, err, want)
	}
	if got, err := gw.GetSimImpairment(ctx, id); err != nil || !got.Equal(want) {
		t.Fatalf("read back %+v (%v), want %+v", got, err, want)
	}
	devs, err := gw.OutpostSimDevices(ctx, "edge", all, all)
	if err != nil || len(devs) != 1 || devs[0].Impairment == nil || !devs[0].Impairment.Equal(want) {
		t.Fatalf("device list = %+v (%v), want the impairment carried", devs, err)
	}
	// The list says when the impairment was set, for the console's chip age (#2462).
	if since := devs[0].ImpairedSince; since == nil || time.Since(*since) > time.Minute || time.Until(*since) > time.Minute {
		t.Fatalf("impaired since = %v, want about now", since)
	}

	if _, err := gw.SetSimImpairment(ctx, "", id, impair.Impairment{LatencyMs: 10, JitterMs: 20}); !errors.Is(err, storage.ErrSimImpairmentInvalid) {
		t.Fatalf("jitter above latency: err %v, want ErrSimImpairmentInvalid", err)
	}

	// Loss is stored to hundredths, and what is returned is what is stored.
	if got, err := gw.SetSimImpairment(ctx, "", id, impair.Impairment{LossPct: 2.555}); err != nil || got.LossPct != 2.56 {
		t.Fatalf("2.555%% loss returned %+v (%v), want 2.56", got, err)
	}
	if got, _ := gw.GetSimImpairment(ctx, id); got.LossPct != 2.56 {
		t.Fatalf("2.555%% loss read back %v, want 2.56", got.LossPct)
	}

	// A loss that rounds to nothing is a healthy device: no row.
	if _, err := gw.SetSimImpairment(ctx, "", id, impair.Impairment{LossPct: 0.004}); err != nil {
		t.Fatal(err)
	}
	if devs, _ := gw.OutpostSimDevices(ctx, "edge", all, all); devs[0].Impairment != nil {
		t.Fatalf("a cleared device still carries %+v", devs[0].Impairment)
	}
	var audits int
	if err := conn.QueryRow(ctx, `select count(*) from audit_log where resource = 'sim_impairment' and resource_id = $1`, id).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if audits != 3 {
		t.Fatalf("%d audit rows for three writes", audits)
	}
}

// Two holders of the sim address lock run one after the other, never at
// once: the second waits for the first to finish.
func TestSimAddressLockSerializes(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	inside, overlap := make(chan struct{}, 2), false
	var active int32
	done := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			done <- gw.WithSimAddressLock(ctx, func() error {
				if atomic.AddInt32(&active, 1) > 1 {
					overlap = true
				}
				inside <- struct{}{}
				time.Sleep(150 * time.Millisecond)
				atomic.AddInt32(&active, -1)
				return nil
			})
		}()
	}
	for i := 0; i < 2; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if overlap || len(inside) != 2 {
		t.Fatalf("overlap %v, entered %d times", overlap, len(inside))
	}
}

// TestAPushingServiceIsBrokenOnlyThroughItsOwnComponent holds #4076 for the
// services no outpost lists: the simulator asks for them by name, names repeat
// between locations, and what is broken on a component of the same name
// elsewhere must not reach the service. The service's own user, granted on its
// component by the lab's seed, says which component is the service's.
func TestAPushingServiceIsBrokenOnlyThroughItsOwnComponent(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	const name = "booking"
	ids := map[string]string{}
	for _, loc := range []string{"other", "hq"} { // the other's is the older of the two
		if _, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: loc, LocationType: "building"}, all, all); err != nil {
			t.Fatal(err)
		}
		c, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: name, LocationName: &loc}, all, all, all, all, all)
		if err != nil {
			t.Fatal(err)
		}
		ids[loc] = c.ID
	}
	if err := gw.EnsureRole(ctx, "", storage.Role{Name: "pusher", Permissions: []string{"telemetry:push"}}); err != nil {
		t.Fatal(err)
	}
	service, err := gw.EnsureMachine(ctx, "", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateGrant(ctx, "", service, storage.GrantSpec{Role: "pusher", ScopeKind: "component", ScopeID: ids["hq"], ScopeOp: scope.OpSelf}, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.SetSimImpairment(ctx, "", ids["other"], impair.Impairment{Unplugged: true}); err != nil {
		t.Fatal(err)
	}
	// A grant on another component does not make that one the service.
	display, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "display"}, all, all, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateGrant(ctx, "", service, storage.GrantSpec{Role: "viewer", ScopeKind: "component", ScopeID: display.ID, ScopeOp: scope.OpSelf}, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.SetSimImpairment(ctx, "", display.ID, impair.Impairment{Unplugged: true}); err != nil {
		t.Fatal(err)
	}
	if got, err := gw.PusherSimImpairments(ctx, []string{name}); err != nil || len(got) != 0 {
		t.Errorf("breaking another location's component broke the service: %v (%v)", got, err)
	}
	if _, err := gw.SetSimImpairment(ctx, "", ids["hq"], impair.Impairment{LatencyMs: 40}); err != nil {
		t.Fatal(err)
	}
	if got, err := gw.PusherSimImpairments(ctx, []string{name}); err != nil || got[name].LatencyMs != 40 || got[name].Unplugged {
		t.Errorf("the service reads as %+v (%v), want its own component's 40 ms", got, err)
	}
}
