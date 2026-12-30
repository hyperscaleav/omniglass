package e2e

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/jackc/pgx/v5"
)

// TestCollectionEndToEnd drives the reachability sample path with the REAL
// binaries an operator runs: `omniglass server` (embedded NATS + the telemetry
// ingest consumer) and `omniglass outpost` (a real tcp probe, a real protobuf Event
// over JetStream). An outpost runs one probe against a live listener; the sample
// must land in metric owned by the target component. This is the
// user-facing entry-point tier: the run-mode wiring, not an in-process call.
func TestCollectionEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("collection e2e: skipped under -short (Postgres testcontainer + go build)")
	}
	ctx := context.Background()
	root := repoRoot(t)

	binPath := filepath.Join(t.TempDir(), "omniglass")
	build := exec.CommandContext(ctx, "go", "build", "-o", binPath, "./cmd/omniglass")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	dsn := storagetest.NewDSN(t)

	// Run the real server: it seeds (the tcp interface_type + sample
	// types), and hosts the embedded bus, whose claim reply advertises the URL
	// of the port the bus bound, so the outpost dials the right one.
	server := startServer(t, binPath, "OMNIGLASS_DSN="+dsn).URL

	// A live listener is the probe's open target.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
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
	target := ln.Addr().String()

	// Provision the outpost, its enrollment token, the target component, and a tcp
	// interface + task (interface/task have no API yet, so via SQL) against the
	// same DB the server serves.
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	all := scope.Set{All: true}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "site-a"}, all, all); err != nil {
		t.Fatalf("create outpost: %v", err)
	}
	token := "e2e-enroll-token"
	sum := sha256.Sum256([]byte(token))
	if _, err := gw.SetEnrollmentToken(ctx, "", "site-a", hex.EncodeToString(sum[:]), all); err != nil {
		t.Fatalf("mint token: %v", err)
	}
	token = pinnedToken(t, dsn, token)
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "disp-1"}, all, all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if _, err := conn.Exec(ctx, `insert into endpoint (name, transport, component, outpost_id, params) values ('disp-1-tcp', 'tcp', (select id from component where name = 'disp-1'), (select user_id from outpost where name = 'site-a'), $1::jsonb)`, `{"target":"`+target+`"}`); err != nil {
		t.Fatalf("insert interface: %v", err)
	}
	if _, err := conn.Exec(ctx, `insert into task (id, mode, endpoint_id, enabled) values ('t-a', 'poll', (select id from endpoint where name = 'disp-1-tcp'), true)`); err != nil {
		t.Fatalf("insert task: %v", err)
	}
	conn.Close(ctx)

	// Run the real outpost binary once: claim, pull, probe the live listener, publish.
	out, code := runCLI(t, root, binPath, os.Environ())(
		"outpost", "run", "--server", server, "--name", "site-a", "--token", token, "--once")
	if code != 0 {
		t.Fatalf("omniglass outpost exit %d:\n%s", code, out)
	}

	// The result is observable via the read path: tcp-open=open, component-owned,
	// observed. The consumer is async, so poll.
	deadline := time.Now().Add(5 * time.Second)
	for {
		dp, err := gw.LatestProperty(ctx, "disp-1", "tcp-open", "disp-1-tcp")
		if err != nil {
			t.Fatalf("latest property: %v", err)
		}
		if dp != nil {
			if dp.Value != "open" || dp.OwnerKind != "component" || dp.Provenance != "observed" {
				t.Fatalf("tcp-open row = %+v, want value open component observed", dp)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("tcp-open sample never landed for disp-1 after the outpost run")
		}
		time.Sleep(50 * time.Millisecond)
	}
}
