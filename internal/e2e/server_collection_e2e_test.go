//go:build linux

package e2e

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/egress"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// serverCollectionRig is a real server with no outpost anywhere, a database
// it can be reached through, and an owner token for the API.
type serverCollectionRig struct {
	gw       *storage.PG
	conn     *pgx.Conn
	url      string
	ownerTok string
}

func newServerCollectionRig(t *testing.T) *serverCollectionRig {
	t.Helper()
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
	srv := startServer(t, binPath, "OMNIGLASS_DSN="+dsn)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	tok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	return &serverCollectionRig{gw: gw, conn: conn, url: srv.URL, ownerTok: tok}
}

// device adds a component with one unplaced tcp endpoint aimed at target.
func (r *serverCollectionRig) device(t *testing.T, name, target string) {
	t.Helper()
	ctx := context.Background()
	all := scope.Set{All: true}
	if _, err := r.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: name}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	ep, err := r.gw.CreateEndpoint(ctx, "", storage.EndpointSpec{
		Transport: "tcp", Component: &name, Params: []byte(`{"target":"` + target + `"}`),
	}, all)
	if err != nil {
		t.Fatal(err)
	}
	if ep.Outpost != nil || ep.PinnedToServer {
		t.Fatalf("the endpoint is placed (%+v); the test needs it unplaced", ep)
	}
}

func (r *serverCollectionRig) count(t *testing.T, sql string) int {
	t.Helper()
	var n int
	if err := r.conn.QueryRow(context.Background(), sql).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// reachability is the raw body of the component's reachability read, the
// surface an operator reads the reason on.
func (r *serverCollectionRig) reachability(t *testing.T, component string) string {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, r.url+"/api/v1/components/"+component+"/reachability", nil)
	req.Header.Set("Authorization", "Bearer "+r.ownerTok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	return string(b)
}

// counting listens on addr and counts the connections it is dialed with.
func counting(t *testing.T, addr string) (net.Listener, *atomic.Int64) {
	t.Helper()
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var n atomic.Int64
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			n.Add(1)
			_ = c.Close()
		}
	}()
	return ln, &n
}

// privateHostIP is the first non-loopback IPv4 address of this host's
// interfaces. The test skips when there is none.
func privateHostIP(t *testing.T) string {
	t.Helper()
	addrs, err := net.InterfaceAddrs()
	if err == nil {
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			if v4 := ipn.IP.To4(); v4 != nil && !v4.IsLoopback() && !v4.IsLinkLocalUnicast() {
				return v4.String()
			}
		}
	}
	t.Skip("this host has no non-loopback IPv4 address, so the server (which never dials loopback) has nothing to reach")
	return ""
}

// containerTarget starts a container that listens on a port and returns its
// address on the docker network, reachable from this host and not one of the
// host's own addresses, so the server's guard lets it through. It stops only
// the container it started.
func containerTarget(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        "postgres:18", // the image the harness already pulls; it listens on 5432
			Env:          map[string]string{"POSTGRES_PASSWORD": "device"},
			ExposedPorts: []string{"5432/tcp"},
			WaitingFor:   wait.ForListeningPort("5432/tcp").WithStartupTimeout(2 * time.Minute),
		},
		Started: true,
	})
	if err != nil {
		_ = testcontainers.TerminateContainer(c)
		t.Skipf("no container to stand in for a device: %v", err)
	}
	t.Cleanup(func() { _ = testcontainers.TerminateContainer(c) })
	ip, err := c.ContainerIP(ctx)
	if err != nil || ip == "" {
		t.Skipf("the container has no address on the docker network: %v", err)
	}
	return net.JoinHostPort(ip, "5432")
}

// waitProbed waits for the server to have probed the component's endpoint.
func (r *serverCollectionRig) waitProbed(t *testing.T, component string) {
	t.Helper()
	waitForWithin(t, 90*time.Second, "the server to probe "+component, func() bool {
		return r.count(t, `select count(*) from `+storagetest.MetricRows+` m join metric_type t on t.id = m.metric_type_id
			where t.name = 'tcp-connect-time' and m.value > 0 and m.outpost_id is null
			and m.component_id = (select id from component where name = '`+component+`')`) > 0
	})
}

// waitForReason waits for the component's reachability read to carry want.
func (r *serverCollectionRig) waitForReason(t *testing.T, component, want string) {
	t.Helper()
	var last string
	defer func() {
		if t.Failed() {
			t.Logf("last reachability read:\n%s", last)
		}
	}()
	waitForWithin(t, 90*time.Second, "the reachability read to say "+want, func() bool {
		last = r.reachability(t, component)
		return strings.Contains(last, want)
	})
	t.Logf("reachability read:\n%s", last)
}

// TestTheServerCollectsAnEndpointNoOutpostHolds runs the real server with no
// outpost anywhere: a device endpoint with no outpost is probed by the server
// itself (#3513), and its samples land on the component with no collector, as
// what the server receives does. No outpost row exists, and the engine's own
// figures land on the server's platform component. The device is a container on
// the docker network, an address the host does not hold, which the server's
// guard allows by default (the host's own addresses are refused).
func TestTheServerCollectsAnEndpointNoOutpostHolds(t *testing.T) {
	target := containerTarget(t)
	r := newServerCollectionRig(t)
	r.device(t, "srv-dev", target)
	r.waitProbed(t, "srv-dev")
	waitFor(t, "the server's collection to report its own figures on the server's platform component", func() bool {
		return r.count(t, `select count(*) from `+storagetest.MetricRows+` m
			where m.source = 'server/collection' and m.component_id in (select platform_component_id from platform_server)`) > 0
	})
	if n := r.count(t, `select count(*) from outpost`); n != 0 {
		t.Fatalf("%d outposts exist; the server is no outpost and the test runs with none", n)
	}
	// The server's batches keep their own publisher in the receipt (#3513), apart
	// from the push lane's blank one.
	if n := r.count(t, `select count(*) from telemetry_receipt where outpost = '`+storage.ServerToken+`'`); n == 0 {
		t.Error("no receipt names the server's collection as its publisher")
	}
	// The engine's process figures are the server's, written once: none carries the
	// engine's source.
	if n := r.count(t, `select count(*) from `+storagetest.MetricRows+` m join metric_type t on t.id = m.metric_type_id
		where m.source = 'server/collection' and t.name like 'process-%'`); n != 0 {
		t.Errorf("the embedded engine wrote %d process figures the server already writes", n)
	}
}

// The server never connects to its own addresses (#3513): an endpoint aimed at
// a listener on the host's own LAN address, which the private-ranges setting
// would allow, is refused, the listener sees no connection, and the read says
// why.
func TestServerCollectionDoesNotDialItsOwnAddress(t *testing.T) {
	ip := privateHostIP(t)
	r := newServerCollectionRig(t)
	ln, hits := counting(t, net.JoinHostPort(ip, "0"))
	r.device(t, "self-dev", ln.Addr().String())
	r.waitForReason(t, "self-dev", "the server does not connect to its own addresses ("+ip+")")
	time.Sleep(3 * time.Second)
	if n := hits.Load(); n != 0 {
		t.Fatalf("the host's own listener saw %d connections, want 0", n)
	}
}

// The server never dials loopback, whatever the setting: an unplaced endpoint
// aimed at a loopback listener is refused, the listener sees no connection,
// and the endpoint's reachability read says why.
func TestServerCollectionDoesNotDialLoopback(t *testing.T) {
	r := newServerCollectionRig(t)
	ln, hits := counting(t, "127.0.0.1:0")
	r.device(t, "loop-dev", ln.Addr().String())
	r.waitForReason(t, "loop-dev", "the server does not connect to loopback addresses")
	time.Sleep(3 * time.Second)
	if n := hits.Load(); n != 0 {
		t.Fatalf("the loopback listener saw %d connections, want 0", n)
	}
}

// With the private-ranges setting off, the server refuses a private address
// too, and the read names the setting. The change applies to a running
// server, with no restart.
func TestServerCollectionRefusesPrivateAddressesWhenTheSettingIsOff(t *testing.T) {
	target := containerTarget(t)
	host, _, _ := net.SplitHostPort(target)
	if a, err := netip.ParseAddr(host); err != nil || !egress.IsInternal(a) {
		t.Skipf("container address %s is not in a private range, so the setting does not govern it", host)
	}
	r := newServerCollectionRig(t)
	r.device(t, "priv-dev", target)
	r.waitProbed(t, "priv-dev")
	if _, err := r.gw.UpsertSettingBinding(context.Background(), "", "platform", "collection", map[string]any{"server_private_ranges_allowed": false}, nil); err != nil {
		t.Fatal(err)
	}
	r.waitForReason(t, "priv-dev", "while the collection setting for private ranges is off")
}
