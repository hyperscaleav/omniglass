//go:build linux

// The simulator serves on 127.x addresses beyond 127.0.0.1, which Linux
// treats as local without configuration.

package outpost_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/hyperscaleav/omniglass/internal/outpost/identity/identitytest"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/outpost"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/simtest"
	"github.com/hyperscaleav/omniglass/sim/simtest/shipped"
)

// failingWorklist is the gateway with a worklist read that fails while down
// is set, or for its first failFirst reads: a database that drops out from
// under the server.
type failingWorklist struct {
	*storage.PG
	down      *atomic.Bool
	failFirst *atomic.Int64
}

func (s failingWorklist) OutpostWorklist(ctx context.Context, name string) (storage.Worklist, error) {
	if s.down.Load() || s.failFirst.Add(-1) >= 0 {
		return storage.Worklist{}, errors.New("storage: outpost worklist: connection reset by peer")
	}
	return s.PG.OutpostWorklist(ctx, name)
}

// enrolledOutpost creates outpost name on gw with an enrollment token, and returns
// the token.
func enrolledOutpost(t *testing.T, ctx context.Context, gw *storage.PG, name string) string {
	t.Helper()
	all := scope.Set{All: true}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: name}, all, all); err != nil {
		t.Fatalf("create outpost: %v", err)
	}
	token := "enroll-token-" + name
	sum := sha256.Sum256([]byte(token))
	if _, err := gw.SetEnrollmentToken(ctx, "", name, hex.EncodeToString(sum[:]), all); err != nil {
		t.Fatalf("mint token: %v", err)
	}
	return token
}

// pollUntil polls cond for up to d, failing t with what if it never holds.
func pollUntil(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("after %v: %s", d, what)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// outpostLogged reports whether one of outpost's own log lines on gw has message
// and, when not empty, an attribute containing detail.
func outpostLogged(t *testing.T, ctx context.Context, gw *storage.PG, outpostName, message, detail string) bool {
	t.Helper()
	logs, err := gw.ListOutpostLogs(ctx, outpostName, storage.Trailing(time.Hour), 500)
	if err != nil {
		t.Fatalf("outpost logs: %v", err)
	}
	for _, l := range logs {
		if l.Message == message && strings.Contains(string(l.Attributes), detail) {
			return true
		}
	}
	return false
}

// An outpost whose first worklist pulls fail does not exit (#1577): it retries on
// backoff, takes the worklist once the server can read it, and says what it
// went through in its own logs.
func TestAOutpostWhoseFirstPullsFailRetriesAndRuns(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	storagetest.SeedLabCatalog(t, gw)
	token := enrolledOutpost(t, ctx, gw, "edge-r")

	var down atomic.Bool
	var failFirst atomic.Int64
	failFirst.Store(2)
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, failingWorklist{gw, &down, &failFirst})
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	apiSrv := httptest.NewServer(api.NewHandler(gw, api.WithNatsURL(srv.ClientURL()), api.WithBusCA(srv.CACert())))
	defer apiSrv.Close()

	runCtx, stop := context.WithCancel(ctx)
	ran := make(chan error, 1)
	go func() {
		_, err := outpost.Run(runCtx, outpost.Config{ServerURL: apiSrv.URL, Name: "edge-r", Token: enrollment(t, token, srv), IdentityDir: identitytest.Dir(t, token),
			HeartbeatEvery: 200 * time.Millisecond, ProbeEvery: 200 * time.Millisecond, WorklistEvery: time.Hour})
		ran <- err
	}()
	defer func() {
		stop()
		if err := <-ran; err != nil {
			t.Errorf("outpost run: %v", err)
		}
	}()

	// Two refused pulls, then one served: the backoff waits are under 1 s
	// and under 2 s.
	pollUntil(t, patience(10*time.Second), fmt.Sprintf("the outpost never got a worklist: %+v", srv.WorklistCounts()), func() bool {
		return srv.WorklistCounts().Served >= 1
	})
	if got := srv.WorklistCounts().ReadFailed; got != 2 {
		t.Errorf("%d failed reads, want 2", got)
	}
	select {
	case err := <-ran:
		ran <- err // the deferred wait reads it
		t.Fatalf("the outpost exited: %v", err)
	default:
	}
	// The outpost's own logs carry each retry and the server's reason.
	pollUntil(t, patience(5*time.Second), "no first-pull retry in the outpost's logs", func() bool {
		return outpostLogged(t, ctx, gw, "edge-r", "first worklist pull failed, retrying", "worklist read failed")
	})
}

// A transient storage error during a pull reaches the outpost as an error, not
// as an empty worklist (#1577): the outpost keeps its last one, its held session
// stays up on the device and in the session-state series, and the pull
// recovers once storage does.
func TestATransientStorageErrorLeavesTheOutpostsSessionsUntouched(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server + the simulator")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	storagetest.SeedLabCatalog(t, gw)
	all := scope.Set{All: true}

	panelIP := simtest.ClaimLoopback(t)
	store := newFleetShape()
	engine := shipped.Engine(t)
	engine.SetPortMap(sim.EphemeralPorts)
	t.Cleanup(engine.StopAll)
	if err := engine.Sync([]sim.ComponentSnapshot{{ComponentID: "panel", Hostname: "panel", LoopbackIP: panelIP,
		ProfileName: nvpProfile(t, store), Version: 1}}); err != nil {
		t.Fatalf("serve the panel: %v", err)
	}
	panel := engine.Components()[0]

	token := enrolledOutpost(t, ctx, gw, "edge-t")
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "panel-t"}, all, all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}
	comp, drv, outpostName := "panel-t", "newtron-panel-nvp", "edge-t"
	ep, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{
		Driver: &drv, Component: &comp, Outpost: &outpostName, Choice: storage.AnyOutpost,
		Inputs:     map[string]string{"host": panelIP, "port": fmt.Sprint(panelPort(t, panel, "tcp"))},
		SecretRead: all, SecretBind: all, SecretAdmin: scope.Set{All: true},
	}, all)
	if err != nil {
		t.Fatalf("attach newtron-panel-nvp: %v", err)
	}

	var down atomic.Bool
	var failFirst atomic.Int64
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, failingWorklist{gw, &down, &failFirst})
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	apiSrv := httptest.NewServer(api.NewHandler(gw, api.WithNatsURL(srv.ClientURL()), api.WithBusCA(srv.CACert())))
	defer apiSrv.Close()

	runCtx, stop := context.WithCancel(ctx)
	ran := make(chan error, 1)
	go func() {
		_, err := outpost.Run(runCtx, outpost.Config{ServerURL: apiSrv.URL, Name: outpostName, Token: enrollment(t, token, srv), IdentityDir: identitytest.Dir(t, token),
			HeartbeatEvery: 200 * time.Millisecond, ProbeEvery: 200 * time.Millisecond, WorklistEvery: 200 * time.Millisecond})
		ran <- err
	}()
	defer func() {
		stop()
		if err := <-ran; err != nil {
			t.Errorf("outpost run: %v", err)
		}
	}()

	latest := func() string {
		v, err := gw.LatestProperty(ctx, comp, "session-state", ep.Name)
		if err != nil || v == nil {
			return ""
		}
		return v.Value
	}
	pollUntil(t, patience(15*time.Second), "the session never came up", func() bool { return latest() == "up" })
	// The held session is the panel's one long-lived connection. The
	// endpoint's reachability probe dials the panel every 200 ms too, and each
	// dial is a session for a moment, so the test follows the held one by its
	// ID rather than reading a count a probe can catch at two (#1784).
	var held string
	pollUntil(t, patience(5*time.Second), "the panel never held exactly one session", func() bool {
		ids := panel.TCPSession().SessionIDs()
		if len(ids) != 1 {
			return false
		}
		held = ids[0]
		return true
	})
	stillHeld := func() bool { return slices.Contains(panel.TCPSession().SessionIDs(), held) }

	// Storage drops out for three failed pulls (the backoff waits are under
	// 1 s, 2 s and 4 s).
	down.Store(true)
	failedBefore := srv.WorklistCounts().ReadFailed
	pollUntil(t, patience(15*time.Second), "the server never failed three pulls", func() bool {
		return srv.WorklistCounts().ReadFailed >= failedBefore+3
	})
	if !stillHeld() {
		t.Errorf("the panel dropped its held session while storage was down; it holds %v", panel.TCPSession().SessionIDs())
	}
	if got := latest(); got != "up" {
		t.Errorf("session-state %q while storage is down, want up", got)
	}

	// Storage returns: the pull is served again and the session never moved.
	servedBefore := srv.WorklistCounts().Served
	down.Store(false)
	pollUntil(t, patience(15*time.Second), "the pull never recovered", func() bool {
		return srv.WorklistCounts().Served > servedBefore
	})
	if !stillHeld() {
		t.Errorf("the panel dropped its held session by the time storage returned; it holds %v", panel.TCPSession().SessionIDs())
	}
	series, err := gw.ListPropertySeries(ctx, "component", comp, "session-state", time.Hour, 50)
	if err != nil {
		t.Fatalf("session-state series: %v", err)
	}
	var story []string
	for i := len(series) - 1; i >= 0; i-- {
		if series[i].Instance == ep.Name {
			story = append(story, series[i].Value)
		}
	}
	if got := strings.Join(story, ","); got != "establishing,up" {
		t.Errorf("session-state series %s, want establishing,up", got)
	}
	// The outpost read the refusal as an error naming the server's reason, not
	// a timeout.
	pollUntil(t, patience(5*time.Second), "no failed pull naming the read failure in the outpost's logs", func() bool {
		return outpostLogged(t, ctx, gw, outpostName, "worklist pull failed, the outpost keeps its last worklist", "worklist read failed")
	})
}

// An outpost whose worklist pulls are refused runs its last worklist, and says so
// (#1868): each report window lands worklist-pull-loss-ratio on its platform
// component, 1 while every pull is refused and 0 again once one is served.
// edge-hq's worklist outgrew the bus's payload ceiling and every pull after
// its first was refused while each other loss ratio read 0.
func TestAOutpostRunningAStaleWorklistReportsItsPullLoss(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	storagetest.SeedLabCatalog(t, gw)
	token := enrolledOutpost(t, ctx, gw, "edge-w")

	var down atomic.Bool
	var failFirst atomic.Int64
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, failingWorklist{gw, &down, &failFirst})
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	apiSrv := httptest.NewServer(api.NewHandler(gw, api.WithNatsURL(srv.ClientURL()), api.WithBusCA(srv.CACert())))
	defer apiSrv.Close()

	runCtx, stop := context.WithCancel(ctx)
	ran := make(chan error, 1)
	go func() {
		_, err := outpost.Run(runCtx, outpost.Config{ServerURL: apiSrv.URL, Name: "edge-w", Token: enrollment(t, token, srv), IdentityDir: identitytest.Dir(t, token),
			HeartbeatEvery: 100 * time.Millisecond, ProbeEvery: 200 * time.Millisecond,
			WorklistEvery: 200 * time.Millisecond, ReportEvery: 500 * time.Millisecond})
		ran <- err
	}()
	defer func() {
		stop()
		if err := <-ran; err != nil {
			t.Errorf("outpost run: %v", err)
		}
	}()

	var component string
	pollUntil(t, patience(10*time.Second), "edge-w never got a platform component", func() bool {
		n, err := gw.GetOutpost(ctx, "edge-w", scope.Set{All: true})
		if err != nil || n.PlatformComponentID == nil {
			return false
		}
		component = *n.PlatformComponentID
		return true
	})
	loss := func() float64 {
		m, err := gw.LatestMetric(ctx, component, writerclass.WorklistPullLossRatio)
		if err != nil {
			t.Fatalf("latest %s: %v", writerclass.WorklistPullLossRatio, err)
		}
		if m == nil {
			return -1
		}
		return m.Value
	}
	pollUntil(t, patience(10*time.Second), "an outpost served its worklist never read 0", func() bool { return loss() == 0 })

	down.Store(true)
	pollUntil(t, patience(15*time.Second), "an outpost refused every pull never read 1", func() bool { return loss() == 1 })

	down.Store(false)
	pollUntil(t, patience(15*time.Second), "an outpost served again never read 0", func() bool { return loss() == 0 })
}

// An outpost the server refuses its first worklist is not silent while it
// retries (#1882): it heartbeats, so it reads as alive, and its account of
// itself reports every refused pull as worklist pull loss, 1 while nothing is
// served. Once a pull is served it takes the worklist and the loss reads 0.
func TestAOutpostRefusedItsFirstWorklistReportsItsPullLoss(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	storagetest.SeedLabCatalog(t, gw)
	token := enrolledOutpost(t, ctx, gw, "edge-f")

	var down atomic.Bool
	var failFirst atomic.Int64
	down.Store(true)
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, failingWorklist{gw, &down, &failFirst})
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	apiSrv := httptest.NewServer(api.NewHandler(gw, api.WithNatsURL(srv.ClientURL()), api.WithBusCA(srv.CACert())))
	defer apiSrv.Close()

	runCtx, stop := context.WithCancel(ctx)
	ran := make(chan error, 1)
	go func() {
		_, err := outpost.Run(runCtx, outpost.Config{ServerURL: apiSrv.URL, Name: "edge-f", Token: enrollment(t, token, srv), IdentityDir: identitytest.Dir(t, token),
			HeartbeatEvery: 100 * time.Millisecond, ProbeEvery: 200 * time.Millisecond,
			WorklistEvery: 200 * time.Millisecond, ReportEvery: 500 * time.Millisecond})
		ran <- err
	}()
	defer func() {
		stop()
		if err := <-ran; err != nil {
			t.Errorf("outpost run: %v", err)
		}
	}()

	var component string
	pollUntil(t, patience(10*time.Second), "edge-f never got a platform component", func() bool {
		n, err := gw.GetOutpost(ctx, "edge-f", scope.Set{All: true})
		if err != nil || n.PlatformComponentID == nil {
			return false
		}
		component = *n.PlatformComponentID
		return true
	})
	pollUntil(t, patience(10*time.Second), "an outpost refused its first worklist never heartbeat", func() bool {
		n, err := gw.GetOutpost(ctx, "edge-f", scope.Set{All: true})
		return err == nil && n.LastHeartbeatAt != nil
	})
	loss := func() float64 {
		m, err := gw.LatestMetric(ctx, component, writerclass.WorklistPullLossRatio)
		if err != nil {
			t.Fatalf("latest %s: %v", writerclass.WorklistPullLossRatio, err)
		}
		if m == nil {
			return -1
		}
		return m.Value
	}
	pollUntil(t, patience(10*time.Second), "an outpost refused every first pull never read 1", func() bool { return loss() == 1 })
	if got := srv.WorklistCounts().Served; got != 0 {
		t.Fatalf("%d worklists served while the read was down", got)
	}
	// It runs no task while it waits, and says so rather than leaving a
	// count from some earlier run standing.
	if m, err := gw.LatestMetric(ctx, component, writerclass.WorklistTaskCount); err != nil || m == nil || m.Value != 0 {
		t.Errorf("worklist task count while refused: %+v, %v; want 0", m, err)
	}

	// The first pull's backoff may have reached its 30 s cap by now, so the
	// served pull can land up to a full step after the flip.
	down.Store(false)
	pollUntil(t, patience(45*time.Second), "an outpost served at last never read 0", func() bool { return loss() == 0 })
}
