//go:build linux

package simoutpost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/sim/simtest"
	"github.com/hyperscaleav/omniglass/sim/simtest/shipped"
)

const runPortShift = 23000

// simulatedProduct picks a product the seed ships that the simulator catalog
// has a profile for, with an HTTP interface, and returns its name and HTTP
// port. Derived rather than named, so the test follows the catalogs.
func simulatedProduct(t *testing.T, ctx context.Context, conn *pgx.Conn) (string, int) {
	t.Helper()
	cat := shipped.Catalog(t)
	rows, err := conn.Query(ctx, `select name from product`)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		names = append(names, n)
	}
	rows.Close()
	sort.Strings(names)
	for _, n := range names {
		if r, ok := cat.ForProduct(n); ok {
			for _, iface := range r.Definition.Surfaces() {
				// The shift lifts a privileged port only
				// (sim.PrivilegedPortShift), so the face must be one.
				if iface.Protocol == "http" && !iface.TLS && iface.Port < 1024 {
					return n, iface.Port
				}
			}
		}
	}
	t.Fatal("no seeded product has a simulator definition with plain HTTP")
	return "", 0
}

func answers(addr string) bool {
	c := &http.Client{Timeout: 500 * time.Millisecond, Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := c.Get("http://" + addr + "/")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return true
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// TestRunServesTheOutpostsComponentsAndFollowsChanges is the run mode's loop: a
// simulator holding an outpost's credential serves the components placed on that
// outpost, its hits reach the server, a component added on the server starts
// serving without a restart, and a component removed goes dark.
func TestRunServesTheOutpostsComponentsAndFollowsChanges(t *testing.T) {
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
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge-s"}, all, all); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("sim-secret"))
	if _, err := gw.SetEnrollmentToken(ctx, "", "edge-s", hex.EncodeToString(sum[:]), all); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	product, port := simulatedProduct(t, ctx, conn)
	addComponent := func(name, ip string) string {
		t.Helper()
		if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: name}, all, all, all, all, all); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(ctx, `update component set product_id = (select id from product where name = $1) where name = $2`, product, name); err != nil {
			t.Fatal(err)
		}
		target := net.JoinHostPort(ip, fmt.Sprint(port+runPortShift))
		if _, err := conn.Exec(ctx, `insert into endpoint (name, transport, component, outpost_id, params) values ($1, 'tcp', (select id from component where name = $2), (select user_id from outpost where name = 'edge-s'), jsonb_build_object('target', $3::text))`, name+"-tcp", name, target); err != nil {
			t.Fatal(err)
		}
		return target
	}
	// The run mode binds each face at its profile's port, lifted, on the
	// address the endpoint targets: fixed ports, so each component takes an
	// address no other test process holds.
	first := addComponent("sim-one", simtest.ClaimLoopback(t))

	busSrv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, gw)
	if err != nil {
		t.Fatal(err)
	}
	defer busSrv.Shutdown()
	apiSrv := httptest.NewServer(api.NewHandler(gw, api.WithNatsURL(busSrv.ClientURL()), api.WithBusCA(busSrv.CACert())))
	defer apiSrv.Close()

	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- Run(runCtx, Config{ServerURL: apiSrv.URL, Name: "edge-s", Token: enrollment(t, "sim-secret", busSrv),
			PortOffset: runPortShift, Poll: 200 * time.Millisecond, FlushEvery: 100 * time.Millisecond})
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Run returned %v", err)
		}
	}()

	eventually(t, "the first device to answer", func() bool { return answers(first) })
	var oneID string
	if err := conn.QueryRow(ctx, `select id from component where name = 'sim-one'`).Scan(&oneID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the hit to reach the server", func() bool {
		st, ok := busSrv.SimStatus("edge-s")
		return ok && st.Components[oneID].Count > 0 && st.Serving[oneID] && st.Capabilities.PortOffset == runPortShift
	})

	second := addComponent("sim-two", simtest.ClaimLoopback(t))
	eventually(t, "the added device to answer without a restart", func() bool { return answers(second) })

	if _, err := conn.Exec(ctx, `delete from endpoint where name = 'sim-one-tcp'`); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the removed device to go dark", func() bool { return !answers(first) })
	if !answers(second) {
		t.Fatal("removing one device darkened the other")
	}
}
