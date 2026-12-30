package outpost_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/hyperscaleav/omniglass/internal/outpost/identity/identitytest"
	"log/slog"
	"net"
	"net/http/httptest"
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

// TestOutpostRunOnce drives the whole outpost path as the user would: a real embedded
// bus, a real HTTP claim, and outpost.Run pulling the worklist and heartbeating.
// Skipped under -short.
func TestOutpostRunOnce(t *testing.T) {
	t.Parallel()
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
	storagetest.SeedLabCatalog(t, gw)
	all := scope.Set{All: true}

	// Enroll the outpost (create + mint token). The stored form is hex sha256.
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "site-a"}, all, all); err != nil {
		t.Fatalf("create outpost: %v", err)
	}
	token := "enroll-token-a"
	sum := sha256.Sum256([]byte(token))
	if _, err := gw.SetEnrollmentToken(ctx, "", "site-a", hex.EncodeToString(sum[:]), all); err != nil {
		t.Fatalf("mint token: %v", err)
	}

	// Seed a component + interface + enabled task on the outpost.
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "disp-1"}, all, all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if _, err := conn.Exec(ctx, `insert into endpoint (name, transport, component, outpost_id, params) values ('disp-1-icmp', 'icmp', (select id from component where name = 'disp-1'), (select user_id from outpost where name = 'site-a'), '{"target":"10.0.0.1"}'::jsonb)`); err != nil {
		t.Fatalf("insert interface: %v", err)
	}
	if _, err := conn.Exec(ctx, `insert into task (id, mode, endpoint_id, spec, enabled) values ('t-icmp', 'poll', (select id from endpoint where name = 'disp-1-icmp'), '{}'::jsonb, true)`); err != nil {
		t.Fatalf("insert task: %v", err)
	}
	conn.Close(ctx)

	// Start the bus and an API server that advertises it.
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	apiSrv := httptest.NewServer(api.NewHandler(gw, api.WithNatsURL(srv.ClientURL()), api.WithBusCA(srv.CACert())))
	defer apiSrv.Close()

	// Run the outpost once: claim, pull, heartbeat.
	stop := chatter()
	wl, err := outpost.Run(ctx, outpost.Config{ServerURL: apiSrv.URL, Name: "site-a", Token: enrollment(t, token, srv), IdentityDir: identitytest.Dir(t, token), Once: true})
	stop()
	if err != nil {
		t.Fatalf("outpost run: %v", err)
	}
	if len(wl.Tasks) != 1 || wl.Tasks[0].ID != "t-icmp" {
		t.Fatalf("worklist = %+v, want one t-icmp task", wl.Tasks)
	}

	// The heartbeat landed: last_heartbeat_at is set.
	awaitLanded(t, "last_heartbeat_at after the outpost run", func() bool {
		n, err := gw.GetOutpost(ctx, "site-a", all)
		if err != nil {
			t.Fatalf("get outpost: %v", err)
		}
		return n.LastHeartbeatAt != nil
	})

	// The outpost's self-logs landed (ADR-0066): its own operational records
	// ("connected to bus", "worklist pulled") rode the telemetry lane as LogLines
	// and the ingest consumer wrote them to outpost_log (#589: the origin-true
	// self-log home, not any component's log_line). This closes the raw-log-lane
	// producer loop end to end.
	//
	// The wait counts the line in outpost_log itself instead of reading the
	// newest rows through ListOutpostLogs: the outpost installs its sink as the
	// process default logger, so every other test's slog line (a parallel test's
	// server logs) rides this outpost's lane too, and a newest-first list capped
	// at 50 pushes the line out of its window once enough of them land after it
	// (#2940). The line landing is the condition; how many other lines landed is
	// not.
	check, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer check.Close(ctx)
	awaitLanded(t, "the outpost self-log 'worklist pulled' in outpost_log", func() bool {
		var n int
		if err := check.QueryRow(ctx, `select count(*) from outpost_log
			where outpost_id = (select user_id from outpost where name = 'site-a')
			  and message = 'worklist pulled' and facility = 'collection'`).Scan(&n); err != nil {
			t.Fatalf("count outpost logs: %v", err)
		}
		return n > 0
	})
}

// chatter stands in for the rest of the process: the outpost's sink is the
// process default logger while Run is live, so the lines other tests in the
// package log meanwhile are captured and shipped as this outpost's self-logs.
// A busy full run lands dozens of them after "worklist pulled"; this makes that
// the usual case instead of a matter of what else is running. It stops at
// chatterLines, well under the sink's cap (maxBufferedLogs), because a line the
// cap drops is a different, documented loss that no wait could see land. stop
// ends it.
const chatterLines = 400

func chatter() (stop func()) {
	done, fin := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(fin)
		for range chatterLines {
			select {
			case <-done:
				return
			default:
				slog.Info("chatter", "facility", "other")
				time.Sleep(500 * time.Microsecond)
			}
		}
	}()
	return func() { close(done); <-fin }
}

// patience and pushWindow are the waits' ceilings (patience_test.go): patience
// for an event the test is not timing, pushWindow for a change that must have
// been pushed, not polled.
var patience = outpost.Patience

const pushWindow = outpost.PushWindow

// awaitLanded polls cond until a write that rides the telemetry lane and the
// ingest consumer has landed. How long that takes is the machine's speed, so the
// bound is the test's own deadline (two minutes when it has none), not a few
// seconds a loaded run can exceed: a self-log missed after 5.46 s under a full
// make preflight (#2378).
func awaitLanded(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	if d, ok := t.Deadline(); ok && d.Before(deadline) {
		deadline = d.Add(-5 * time.Second)
	}
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("%s never landed", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestOutpostVerdictPerInterface pins the per-component-name regression: two
// components each carry an interface named "api" on the SAME outpost, over different
// transports (http and tcp). Before interface names went per-component this
// collision could not occur; now it is the common case. The outpost's verdict-dedup
// map must be keyed by the outpost-unique task id, not the interface name, or the
// second component's reachability verdict is silently suppressed as a repeat of the
// first. Both verdicts must land, which also proves http and tcp both route to the
// tcp-connect reach probe. Skipped under -short.
func TestOutpostVerdictPerInterface(t *testing.T) {
	t.Parallel()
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
	storagetest.SeedLabCatalog(t, gw)
	all := scope.Set{All: true}

	// A live loopback port both probes find open, so each tcp check yields a
	// concrete "up" verdict (not an inconclusive skip).
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	target := ln.Addr().String()

	// Enroll the outpost.
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "site-a"}, all, all); err != nil {
		t.Fatalf("create outpost: %v", err)
	}
	token := "enroll-token-verdict"
	sum := sha256.Sum256([]byte(token))
	if _, err := gw.SetEnrollmentToken(ctx, "", "site-a", hex.EncodeToString(sum[:]), all); err != nil {
		t.Fatalf("mint token: %v", err)
	}

	// Two components, each with an interface named "tcp" on the same outpost, each
	// with its own poll task. Same friendly name, different components: the
	// per-component-uniqueness case a global name key could not represent.
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	for _, c := range []struct{ comp, itype string }{
		{"disp-1", "http"},
		{"disp-2", "tcp"},
	} {
		if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: c.comp}, all, all, all, all, all); err != nil {
			t.Fatalf("create component %s: %v", c.comp, err)
		}
		if _, err := conn.Exec(ctx,
			`insert into endpoint (name, transport, component, outpost_id, params) values ('api', $1, (select id from component where name = $2), (select user_id from outpost where name = 'site-a'), $3::jsonb)`,
			c.itype, c.comp, fmt.Sprintf(`{"target":%q}`, target)); err != nil {
			t.Fatalf("insert interface for %s: %v", c.comp, err)
		}
		if _, err := conn.Exec(ctx,
			`insert into task (id, mode, endpoint_id, spec, enabled) values ($1, 'poll', (select id from endpoint where component = (select id from component where name = $2) and name = 'api'), '{}'::jsonb, true)`,
			"t-"+c.comp, c.comp); err != nil {
			t.Fatalf("insert task for %s: %v", c.comp, err)
		}
	}
	conn.Close(ctx)

	// Bus + API that advertises it (the bus starts the telemetry consumer).
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	apiSrv := httptest.NewServer(api.NewHandler(gw, api.WithNatsURL(srv.ClientURL()), api.WithBusCA(srv.CACert())))
	defer apiSrv.Close()

	// Run the outpost once: it probes both interfaces and publishes a verdict per task.
	wl, err := outpost.Run(ctx, outpost.Config{ServerURL: apiSrv.URL, Name: "site-a", Token: enrollment(t, token, srv), IdentityDir: identitytest.Dir(t, token), Once: true})
	if err != nil {
		t.Fatalf("outpost run: %v", err)
	}
	if len(wl.Tasks) != 2 {
		t.Fatalf("worklist = %d tasks, want 2", len(wl.Tasks))
	}

	// Both components' reachability verdicts land. The regression: keyed by interface
	// name, disp-2's "api" verdict was dropped as a repeat of disp-1's, so disp-2 would
	// have no verdict here. disp-1 (over http) also proves the transport routes to the
	// tcp-connect reach probe.
	deadline := time.Now().Add(5 * time.Second)
	for _, comp := range []string{"disp-1", "disp-2"} {
		for {
			v, err := gw.LatestProperty(ctx, comp, "endpoint-reachable", "api")
			if err != nil {
				t.Fatalf("latest property %s: %v", comp, err)
			}
			if v != nil && v.Value == "up" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("component %s has no up verdict (%+v): name-key collision suppressed it?", comp, v)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
}
