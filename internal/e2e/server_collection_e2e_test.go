//go:build linux

package e2e

import (
	"context"
	"net"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// TestTheServerCollectsAnEndpointNoOutpostHolds runs the real server with no
// outpost anywhere: a device endpoint with no outpost is probed by the server
// itself (#3513), and its samples land on the component, collected by the
// built-in outpost.
func TestTheServerCollectsAnEndpointNoOutpostHolds(t *testing.T) {
	if testing.Short() {
		t.Skip("server collection e2e: skipped under -short (Postgres testcontainer + go build)")
	}
	ctx := context.Background()
	binPath := filepath.Join(t.TempDir(), "omniglass")
	build := exec.CommandContext(ctx, "go", "build", "-o", binPath, "./cmd/omniglass")
	build.Dir = repoRoot(t)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	dsn := storagetest.NewDSN(t)
	startServer(t, binPath, "OMNIGLASS_DSN="+dsn)

	// The device: a listener the probe can reach. It takes whatever port the
	// kernel hands out.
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
			_ = c.Close()
		}
	}()

	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	all := scope.Set{All: true}
	comp := "srv-dev"
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: comp}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	ep, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{
		Transport: "tcp", Component: &comp, Params: []byte(`{"target":"` + ln.Addr().String() + `"}`),
	}, all)
	if err != nil {
		t.Fatal(err)
	}
	if ep.Outpost != nil || ep.PinnedToServer {
		t.Fatalf("the endpoint is placed (%+v); the test needs it unplaced", ep)
	}

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	count := func(sql string) int {
		var n int
		if err := conn.QueryRow(ctx, sql).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	waitForWithin(t, 90*time.Second, "the server to probe the unplaced endpoint", func() bool {
		return count(`select count(*) from `+storagetest.MetricRows+` m join metric_type t on t.id = m.metric_type_id
			where t.name = 'tcp-connect-time' and m.value > 0 and m.component_id = (select id from component where name = 'srv-dev')`) > 0
	})
	waitFor(t, "the built-in outpost to check in", func() bool {
		return count(`select count(*) from outpost where built_in and last_heartbeat_at is not null`) == 1
	})
	if n := count(`select count(*) from outpost where not built_in`); n != 0 {
		t.Fatalf("%d operator outposts exist; the test runs with none", n)
	}
}
