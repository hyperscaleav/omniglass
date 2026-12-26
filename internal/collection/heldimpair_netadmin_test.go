//go:build linux && netadmin

// The held dialers against a peer that stops acknowledging (#4021): each held
// transport holds a real session through a relay on its own loopback address,
// the kernel then drops everything to and from that address (a pulled cable),
// and the session must leave up. Only make test-netadmin runs it, in a network
// namespace of its own.
package collection_test

import (
	"io"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/sim/impair"
)

// leavesUpWithin is how long a session may go on reading up after its peer
// falls silent: "about a minute" (#4021).
const leavesUpWithin = 75 * time.Second

// relay forwards a listener on addr to backend, so a test can cut the link to
// one server it did not have to bind there itself.
func relay(t *testing.T, addr netip.Addr, backend string) string {
	t.Helper()
	ln, err := net.Listen("tcp", net.JoinHostPort(addr.String(), "0"))
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			b, err := net.Dial("tcp", backend)
			if err != nil {
				_ = c.Close()
				continue
			}
			go func() { _, _ = io.Copy(b, c); _ = b.Close() }()
			go func() { _, _ = io.Copy(c, b); _ = c.Close() }()
		}
	}()
	return ln.Addr().String()
}

func TestHeldSessionImpairedPeerLeavesUp(t *testing.T) {
	if os.Getenv("OMNIGLASS_NETADMIN") != "1" {
		t.Fatal("this test rewrites the network it runs in; run it through make test-netadmin")
	}

	lineAddr, _, _ := lineServer(t, "")
	sshSrv := newSSHServer(t, &ssh.ServerConfig{PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) {
		return nil, nil
	}})
	_, ws := newWSComponent(t)
	_, sse := newSSEComponent(t, 400)
	_, cert := selfSigned(t, testKey(t), time.Now().Add(time.Hour))
	tlsAddr := newTLSLineServer(t, cert).addr

	sshAuth := &collection.SessionAuth{SSH: &collection.SSHAuth{Username: "admin", Password: "kestrel-pass", Pin: collection.NewHostKeyPin("")}}
	stream := &collection.SessionAuth{HTTP: &collection.HTTPStreamAuth{Request: driver.Request{Path: "/events"}}}

	// send makes the held connection write after the cut, so data sits
	// unacknowledged: the kernel then sends no keepalive probe at all, and
	// only the unacknowledged-data limit can end it.
	cases := []struct {
		name    string
		backend string
		cfg     collection.SessionConfig
		send    bool
		cut     bool
	}{
		{name: "line idle", backend: lineAddr, cfg: collection.SessionConfig{Dialer: collection.NewLineSessionDialer()}, cut: true},
		{name: "line sending", backend: lineAddr, cfg: collection.SessionConfig{Dialer: collection.NewLineSessionDialer()}, send: true, cut: true},
		{name: "telnet sending", backend: lineAddr, cfg: collection.SessionConfig{Dialer: collection.NewTelnetSessionDialer()}, send: true, cut: true},
		{name: "tls sending", backend: tlsAddr, cfg: collection.SessionConfig{Dialer: collection.NewTLSSessionDialer(), TLS: &collection.TLSTrust{Mode: driver.TLSModeSkip}}, send: true, cut: true},
		{name: "ssh idle", backend: sshSrv.addr, cfg: collection.SessionConfig{Dialer: collection.NewSSHSessionDialer(), Auth: sshAuth}, cut: true},
		{name: "ssh sending", backend: sshSrv.addr, cfg: collection.SessionConfig{Dialer: collection.NewSSHSessionDialer(), Auth: sshAuth}, send: true, cut: true},
		{name: "websocket sending", backend: ws.Listener.Addr().String(), cfg: collection.SessionConfig{Dialer: collection.NewWebSocketDialer(), Auth: &collection.SessionAuth{HTTP: &collection.HTTPStreamAuth{Request: driver.Request{Path: "/ws"}}}}, send: true, cut: true},
		{name: "http stream idle", backend: sse, cfg: collection.SessionConfig{Dialer: collection.NewHTTPStreamDialer(), Auth: stream}, cut: true},
		// The control: a quiet session whose peer is healthy is never dropped.
		{name: "line healthy and quiet", backend: lineAddr, cfg: collection.SessionConfig{Dialer: collection.NewLineSessionDialer()}},
	}

	trs := make([]*transitions, len(cases))
	sessions := make([]*collection.Session, len(cases))
	var cut []netip.Addr
	for i, c := range cases {
		addr := netip.AddrFrom4([4]byte{127, 62, 0, byte(i + 1)})
		trs[i] = &transitions{}
		cfg := c.cfg
		cfg.Target, cfg.Timeout = relay(t, addr, c.backend), 5*time.Second
		cfg.Inbound, cfg.OnTransition = newHeard(), trs[i].on
		sessions[i] = collection.StartSession(cfg)
		t.Cleanup(sessions[i].Close)
		if c.cut {
			cut = append(cut, addr)
		}
	}
	for i := range cases {
		trs[i].waitState(t, collection.SessionUp)
	}
	// Let each connection's opening traffic be acknowledged before the cut.
	time.Sleep(time.Second)

	ap := impair.NewNetlink()
	t.Cleanup(func() { _ = ap.Clear() })
	if err := ap.Apply(impair.Plan{Components: cut, Unplugged: cut}); err != nil {
		t.Fatalf("unplug: %v", err)
	}
	cutAt := time.Now()
	for i, c := range cases {
		if c.send {
			// An exchange that outlasts the test: its own timeout must not be
			// what ends the connection.
			go func() {
				_, _ = sessions[i].Exchange(t.Context(), "GET INPUT", nil, 5*time.Minute)
			}()
		}
	}

	left := make([]time.Duration, len(cases))
	for time.Since(cutAt) < leavesUpWithin {
		for i := range cases {
			if left[i] == 0 && stateOf(sessions[i]) != collection.SessionUp {
				left[i] = time.Since(cutAt)
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	for i, c := range cases {
		switch {
		case !c.cut && left[i] != 0:
			t.Errorf("%s: left up after %s", c.name, left[i].Round(time.Second))
		case c.cut && left[i] == 0:
			t.Errorf("%s: still up %s after its peer fell silent", c.name, leavesUpWithin)
		case c.cut:
			t.Logf("%s: left up %s after the cut", c.name, left[i].Round(time.Second))
		}
	}
}

func stateOf(s *collection.Session) collection.SessionState {
	state, _ := s.State()
	return state
}
