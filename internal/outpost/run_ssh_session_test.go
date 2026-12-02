//go:build linux

package outpost_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/collection/rejection"
	"github.com/hyperscaleav/omniglass/internal/outpost"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/simtest"
	"github.com/hyperscaleav/omniglass/sim/simtest/shipped"
)

// TestOutpostSSHSessionPinsTheHostKeyAndRefusesAChange drives #1032 end to end:
// the shipped newtron-nvp-ssh driver attached to the simulator's panel. The
// outpost's ssh session authenticates, trusts the panel's host key on first use
// (ssh-host-key lands on the server, which delivers it back as the pin), and
// polls over the shell. The panel is replaced (a new key, restarted on a port
// the kernel picks while a neighbour holds the old one, #2898): the session reads rejected, class host-key, naming both keys,
// and dials no more. The operator retries with the new key: the session
// redials onto it and reads up.
func TestOutpostSSHSessionPinsTheHostKeyAndRefusesAChange(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server + the simulator")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t), storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	all := scope.Set{All: true}

	panelIP := simtest.ClaimLoopback(t)
	store := newFleetShape()
	engine := shipped.Engine(t)
	engine.SetPortMap(sim.EphemeralPorts)
	t.Cleanup(engine.StopAll)
	if err := engine.Sync([]sim.ComponentSnapshot{{ComponentID: "panel", Hostname: "panel", LoopbackIP: panelIP,
		ProfileName: nvpProfile(t, store), Version: 1}}); err != nil {
		t.Fatal(err)
	}
	panel := engine.Components()[0]
	sshPort := panelPort(t, panel, "ssh")

	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge-h"}, all, all); err != nil {
		t.Fatal(err)
	}
	token := "enroll-token-ssh"
	sum := sha256.Sum256([]byte(token))
	if _, err := gw.SetEnrollmentToken(ctx, "", "edge-h", hex.EncodeToString(sum[:]), all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "panel-1"}, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateSecret(ctx, "", storage.SecretSpec{
		Name: "panel-login", SecretType: "basic-auth", OwnerKind: "platform",
		Fields: map[string]string{"username": "admin", "password": "newtron"},
	}, all, true); err != nil {
		t.Fatal(err)
	}
	comp, drv, outpostName := "panel-1", "newtron-nvp-ssh", "edge-h"
	ep, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{
		Driver: &drv, Component: &comp, Outpost: &outpostName,
		Inputs:     map[string]string{"host": panelIP, "port": fmt.Sprint(sshPort), "login": "panel-login"},
		SecretRead: all, SecretBind: all, CanAdmin: true,
	}, all)
	if err != nil {
		t.Fatalf("attach newtron-nvp-ssh: %v", err)
	}

	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, gw)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown()
	apiSrv := httptest.NewServer(api.NewHandler(gw, api.WithNatsURL(srv.ClientURL())))
	defer apiSrv.Close()
	runCtx, stop := context.WithCancel(ctx)
	ran := make(chan error, 1)
	go func() {
		_, err := outpost.Run(runCtx, outpost.Config{ServerURL: apiSrv.URL, Name: "edge-h", Token: token, HeartbeatEvery: 100 * time.Millisecond, ProbeEvery: 100 * time.Millisecond})
		ran <- err
	}()
	defer func() {
		stop()
		<-ran
	}()

	latest := func(key string) string {
		v, err := gw.LatestProperty(ctx, comp, key, observedAt(key, ep.Name))
		if err != nil || v == nil {
			return ""
		}
		return v.Value
	}
	waitFor := func(key string, ok func(string) bool, what string) {
		t.Helper()
		deadline := time.Now().Add(patience(15 * time.Second))
		for time.Now().Before(deadline) {
			if ok(latest(key)) {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("%s on %s[%s] = %q, want %s", key, comp, ep.Name, latest(key), what)
	}
	is := func(want string) func(string) bool { return func(v string) bool { return v == want } }

	first := ssh.FingerprintSHA256(panel.SSHHostKey())
	waitFor("session-state", is("up"), "up")
	waitFor("ssh-host-key", is(first), "the panel's key, trusted on first use")
	waitFor("video-input", is("hdmi1"), "hdmi1")
	// The server delivers the trusted key back as the pin.
	deadline := time.Now().Add(patience(5 * time.Second))
	for {
		wl, err := gw.OutpostWorklist(ctx, "edge-h")
		if err != nil {
			t.Fatal(err)
		}
		pinned := ""
		for _, task := range wl.Tasks {
			if task.HostKey != "" {
				pinned = task.HostKey
			}
		}
		if pinned == first {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("worklist pin = %q, want %q", pinned, first)
		}
		time.Sleep(25 * time.Millisecond)
	}

	// The panel is replaced: a new key at the same address.
	panel.StopSSH()
	squat, err := net.Listen("tcp", fmt.Sprintf("%s:%d", panelIP, sshPort))
	if err != nil {
		t.Fatalf("take the freed port as a neighbouring suite would: %v", err)
	}
	t.Cleanup(func() { squat.Close() })
	if err := panel.RotateSSHHostKey(); err != nil {
		t.Fatal(err)
	}
	// The replacement binds a port the kernel picks and the endpoint is
	// re-pointed at it: restarting on the old port races whatever else on a
	// busy host takes it in the gap (#2898).
	if err := panel.StartSSH(0, "admin", "newtron", false); err != nil {
		t.Fatal(err)
	}
	newPort := panel.SSHAddr().(*net.TCPAddr).Port
	if newPort == sshPort {
		t.Fatalf("the replacement panel bound the old port %d, which the test holds", sshPort)
	}
	if _, err := gw.UpdateEndpoint(ctx, "", ep.ID, storage.EndpointPatch{
		Inputs: map[string]string{"port": fmt.Sprint(newPort)}, SecretRead: all, SecretBind: all, CanAdmin: true,
	}, all, all); err != nil {
		t.Fatalf("re-point the endpoint at the replacement panel: %v", err)
	}
	second := ssh.FingerprintSHA256(panel.SSHHostKey())
	waitFor("session-state", is("rejected"), "rejected")
	waitFor("session-reason", func(v string) bool {
		return strings.HasPrefix(v, "host-key: ") && strings.Contains(v, first) && strings.Contains(v, second)
	}, "host-key naming both keys")
	if got := latest("ssh-host-key"); got != first {
		t.Fatalf("a refused key replaced the pin: %q", got)
	}
	// The gate carries both keys as data (#1078), what the console names and
	// trusts without parsing the reason.
	waitFor("endpoint-rejection", func(v string) bool {
		g, ok := rejection.Parse(v)
		return ok && g.Class == "host-key" && g.PinnedKey == first && g.OfferedKey == second
	}, "the host-key gate naming the pinned and the offered key")

	// A malformed key is refused at the door; a well-formed key the panel
	// does not offer is stale (the operator confirmed a key that changed
	// since); the offered one is accepted.
	if _, err := gw.RetryEndpoint(ctx, "", ep.ID, storage.RetryPin{HostKey: "SHA256:nope"}, all, all); err == nil {
		t.Fatal("a malformed host key was accepted")
	}
	if _, err := gw.RetryEndpoint(ctx, "", ep.ID, storage.RetryPin{HostKey: first}, all, all); !errors.Is(err, storage.ErrRetryHostKeyStale) {
		t.Fatalf("trusting a key the panel does not offer = %v, want stale", err)
	}
	if _, err := gw.RetryEndpoint(ctx, "", ep.ID, storage.RetryPin{HostKey: second}, all, all); err != nil {
		t.Fatalf("retry with the new key: %v", err)
	}
	waitFor("session-state", is("up"), "up on the accepted key")
	waitFor("ssh-host-key", is(second), "the accepted key")
}
