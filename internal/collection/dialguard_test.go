package collection_test

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/driver"
)

func TestGuardCheck(t *testing.T) {
	cases := []struct {
		addr         string
		allowPrivate bool
		want         string // "" is allowed; else a word the reason holds
	}{
		{"127.0.0.1", false, "loopback"},
		{"127.0.0.1", true, "loopback"},
		{"127.8.9.10", true, "loopback"},
		{"::1", true, "loopback"},
		{"0.0.0.0", true, "loopback"},
		{"::ffff:127.0.0.1", true, "loopback"},
		{"169.254.10.20", false, "link-local"},
		{"169.254.10.20", true, "link-local"},
		{"fe80::1", true, "link-local"},
		{"169.254.169.254", true, "metadata"},
		{"169.254.169.254", false, "metadata"},
		{"fd00:ec2::254", true, "metadata"},
		{"168.63.129.16", true, "metadata"},
		{"10.1.2.3", false, "private"},
		{"172.16.0.9", false, "private"},
		{"192.168.1.1", false, "private"},
		{"100.64.0.1", false, "private"},
		{"fd12:3456::1", false, "private"},
		{"10.1.2.3", true, ""},
		{"172.16.0.9", true, ""},
		{"192.168.1.1", true, ""},
		{"100.64.0.1", true, ""},
		{"fd12:3456::1", true, ""},
		{"93.184.216.34", false, ""},
		{"2606:2800:220:1::1", false, ""},
	}
	for _, c := range cases {
		g := &collection.Guard{AllowPrivate: c.allowPrivate}
		err := g.Check(netip.MustParseAddr(c.addr))
		if c.want == "" {
			if err != nil {
				t.Errorf("%s allowPrivate=%v: refused: %v", c.addr, c.allowPrivate, err)
			}
			continue
		}
		ge, ok := collection.AsGuardError(err)
		if !ok || !strings.Contains(ge.Reason, c.want) || !strings.Contains(ge.Reason, "the server does not connect") {
			t.Errorf("%s allowPrivate=%v: err %v, want a guard reason with %q", c.addr, c.allowPrivate, err, c.want)
		}
	}
}

func TestNilGuardAllowsEverything(t *testing.T) {
	var g *collection.Guard
	if err := g.Check(netip.MustParseAddr("127.0.0.1")); err != nil {
		t.Fatalf("nil guard refused: %v", err)
	}
	if g.Control() != nil {
		t.Fatal("nil guard has a control hook")
	}
}

// A host name is refused when what it resolves to is: the check is on the
// address connected, not the name typed.
func TestGuardRefusesANameResolvingToARefusedAddress(t *testing.T) {
	ln := listenCounting(t)
	_, port, _ := net.SplitHostPort(ln.addr)
	d := collection.NewTCPDialer(collection.WithGuard(&collection.Guard{AllowPrivate: true}))
	_, reach, err := d.Dial(context.Background(), "localhost:"+port, time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	if !strings.Contains(string(reach), "loopback") {
		t.Fatalf("reason %q, want the loopback refusal", reach)
	}
	if ln.accepted.Load() != 0 {
		t.Fatal("the guard connected before refusing")
	}
}

// With no guard a transport dials as it always did.
func TestNoGuardDialsLoopback(t *testing.T) {
	ln := listenCounting(t)
	_, reach, err := collection.NewTCPDialer().Dial(context.Background(), ln.addr, time.Second)
	if err != nil || !reach.Up() {
		t.Fatalf("unguarded dial: reach %q err %v", reach, err)
	}
}

type countingListener struct {
	addr     string
	accepted atomic.Int64
}

func listenCounting(t *testing.T) *countingListener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	c := &countingListener{addr: ln.Addr().String()}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			c.accepted.Add(1)
			_ = conn.Close()
		}
	}()
	return c
}

// Every transport's dial goes through the seam: a guard that refuses the
// loopback address its test server listens on makes each fail with the
// guard's reason, and the server never sees a connection.
func TestEveryTransportDialsThroughTheGuard(t *testing.T) {
	ln := listenCounting(t)
	g := collection.WithGuard(&collection.Guard{})
	ctx := context.Background()
	const wait = 2 * time.Second
	trust := collection.TLSTrust{Mode: driver.TLSModeVerify, ServerName: "localhost"}

	mustGuard := func(t *testing.T, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "the server does not connect to loopback addresses") {
			t.Fatalf("err %v, want the guard's reason", err)
		}
	}
	mustReason := func(t *testing.T, r collection.Reachability) {
		t.Helper()
		if !strings.Contains(string(r), "the server does not connect to loopback addresses") {
			t.Fatalf("reason %q, want the guard's reason", r)
		}
	}

	t.Run("tcp", func(t *testing.T) {
		_, r, err := collection.NewTCPDialer(g).Dial(ctx, ln.addr, wait)
		if err != nil {
			t.Fatal(err)
		}
		mustReason(t, r)
	})
	t.Run("http probe", func(t *testing.T) {
		res, err := collection.NewHTTPProber(g).Probe(ctx, collection.HTTPTask{Target: ln.addr, Timeout: wait})
		if err != nil {
			t.Fatal(err)
		}
		mustReason(t, res.Reason)
	})
	t.Run("http fetch", func(t *testing.T) {
		_, err := collection.NewHTTPFetcher(g).Exchange(ctx, collection.HTTPExchange{Target: ln.addr, Request: driver.Request{Path: "/"}, Timeout: wait})
		mustGuard(t, err)
	})
	t.Run("https fetch", func(t *testing.T) {
		_, err := collection.NewHTTPFetcher(g).Exchange(ctx, collection.HTTPExchange{Target: ln.addr, TLS: &trust, Request: driver.Request{Path: "/"}, Timeout: wait})
		mustGuard(t, err)
	})
	t.Run("tls probe", func(t *testing.T) {
		res, err := collection.NewTLSProber(g).Probe(ctx, ln.addr, trust, wait)
		if err != nil {
			t.Fatal(err)
		}
		mustReason(t, res.Reason)
	})
	t.Run("tls session", func(t *testing.T) {
		_, err := collection.NewTLSSessionDialer(g).ConnectTLS(ctx, ln.addr, wait, trust)
		mustGuard(t, err)
	})
	t.Run("ssh probe", func(t *testing.T) {
		res, err := collection.NewSSHProber(g).Probe(ctx, ln.addr, collection.SSHCredential{}, wait)
		if err != nil {
			t.Fatal(err)
		}
		mustReason(t, res.Reason)
	})
	t.Run("ssh session", func(t *testing.T) {
		_, err := collection.NewSSHSessionDialer(g).Connect(ctx, ln.addr, wait)
		mustGuard(t, err)
	})
	t.Run("telnet probe", func(t *testing.T) {
		res, err := collection.NewTelnetProber(g).Probe(ctx, ln.addr, wait)
		if err != nil {
			t.Fatal(err)
		}
		mustReason(t, res.Reason)
	})
	t.Run("telnet session", func(t *testing.T) {
		_, err := collection.NewTelnetSessionDialer(g).Connect(ctx, ln.addr, wait)
		mustGuard(t, err)
	})
	t.Run("line session", func(t *testing.T) {
		_, err := collection.NewLineSessionDialer(g).Connect(ctx, ln.addr, wait)
		mustGuard(t, err)
	})
	t.Run("line exchange", func(t *testing.T) {
		_, err := collection.NewLineExchanger(g).Exchange(ctx, ln.addr, "PING", wait)
		mustGuard(t, err)
	})
	t.Run("http stream", func(t *testing.T) {
		_, err := collection.NewHTTPStreamDialer(g).Connect(ctx, ln.addr, wait)
		mustGuard(t, err)
		_, err = collection.NewHTTPStreamDialer(g).ConnectTLS(ctx, ln.addr, wait, trust)
		mustGuard(t, err)
	})
	t.Run("websocket", func(t *testing.T) {
		_, err := collection.NewWebSocketDialer(g).Connect(ctx, ln.addr, wait)
		mustGuard(t, err)
		_, err = collection.NewWebSocketDialer(g).ConnectTLS(ctx, ln.addr, wait, trust)
		mustGuard(t, err)
	})
	t.Run("snmp", func(t *testing.T) {
		_, err := collection.NewSNMPGetter(g).Get(ctx, ln.addr, "public", []string{".1.3.6.1.2.1.1.3.0"}, wait)
		mustGuard(t, err)
	})
	t.Run("icmp", func(t *testing.T) {
		res, err := collection.NewICMPPinger(g).Ping(ctx, "127.0.0.1", 1, wait)
		if err != nil {
			t.Fatal(err)
		}
		mustReason(t, res.Reason)
	})
	t.Run("udp", func(t *testing.T) {
		_, err := collection.ListenDatagram(collection.DatagramConfig{Target: "127.0.0.1:9", Guard: &collection.Guard{}})
		mustGuard(t, err)
	})

	if n := ln.accepted.Load(); n != 0 {
		t.Fatalf("the test server saw %d connections; the guard must refuse before connecting", n)
	}
}

// The guard refuses the host's own interface addresses (#3513): an endpoint
// aimed at the server's own LAN or public address would reach the server's own
// listeners, as loopback would. An address the host does not hold is not
// refused for this reason, and a nil guard still allows everything.
func TestGuardRefusesTheHostsOwnAddresses(t *testing.T) {
	g := &collection.Guard{AllowPrivate: true, Self: []netip.Addr{
		netip.MustParseAddr("192.168.1.20"), netip.MustParseAddr("203.0.113.7"), netip.MustParseAddr("fd12::5"),
	}}
	for _, own := range []string{"192.168.1.20", "203.0.113.7", "fd12::5", "::ffff:192.168.1.20"} {
		ge, ok := collection.AsGuardError(g.Check(netip.MustParseAddr(own)))
		if !ok || !strings.Contains(ge.Reason, "the server does not connect to its own addresses ("+strings.TrimPrefix(own, "::ffff:")+")") {
			t.Errorf("%s: err %v, want the own-address reason", own, ge)
		}
	}
	for _, other := range []string{"192.168.1.21", "203.0.113.8", "fd12::6"} {
		if err := g.Check(netip.MustParseAddr(other)); err != nil {
			t.Errorf("%s: refused: %v", other, err)
		}
	}
	// The own-address reason wins over the private-ranges one, which would
	// mislead an operator whose setting is off.
	g.AllowPrivate = false
	if ge, _ := collection.AsGuardError(g.Check(netip.MustParseAddr("192.168.1.20"))); ge == nil || !strings.Contains(ge.Reason, "its own addresses") {
		t.Errorf("own private address with the setting off: %v, want the own-address reason", ge)
	}
	var nilGuard *collection.Guard
	if err := nilGuard.Check(netip.MustParseAddr("192.168.1.20")); err != nil {
		t.Errorf("a nil guard refused: %v", err)
	}
}

// SelfAddrs reads the host's interface addresses without a zone, and none of
// them is a loopback address the guard already names.
func TestSelfAddrsReadsTheInterfaceAddresses(t *testing.T) {
	for _, a := range collection.SelfAddrs() {
		if !a.IsValid() || a.Zone() != "" || a.Is4In6() {
			t.Errorf("address %v is not plain", a)
		}
	}
}

// A simulated component is reached only by its address (#4076): a host name that
// resolves to one is refused before the connect on every transport, on an
// outpost, which has no guard, too. Not parallel: it takes
// loopback for the simulated block, so that a name every host has stands for one.
func TestANameCannotStandForASimulatedComponent(t *testing.T) {
	// localhost is ::1 first on some hosts and 127.0.0.1 alone on others.
	restore := collection.SimulatedIs(netip.Addr.IsLoopback)
	t.Cleanup(restore)
	ln := listenCounting(t)
	_, port, _ := net.SplitHostPort(ln.addr)
	ctx, named := context.Background(), "localhost:"+port
	const wait = 2 * time.Second
	trust := collection.TLSTrust{Mode: driver.TLSModeVerify, ServerName: "localhost"}
	for name, dial := range map[string]func() (collection.Reachability, error){
		"tcp": func() (collection.Reachability, error) {
			_, r, err := collection.NewTCPDialer().Dial(ctx, named, wait)
			return r, err
		},
		"http probe": func() (collection.Reachability, error) {
			r, err := collection.NewHTTPProber().Probe(ctx, collection.HTTPTask{Target: named, Timeout: wait})
			return r.Reason, err
		},
		"http fetch": func() (collection.Reachability, error) {
			_, err := collection.NewHTTPFetcher().Exchange(ctx, collection.HTTPExchange{Target: named, Request: driver.Request{Path: "/"}, Timeout: wait})
			return "", err
		},
		"https fetch": func() (collection.Reachability, error) {
			_, err := collection.NewHTTPFetcher().Exchange(ctx, collection.HTTPExchange{Target: named, TLS: &trust, Request: driver.Request{Path: "/"}, Timeout: wait})
			return "", err
		},
		"tls probe": func() (collection.Reachability, error) {
			r, err := collection.NewTLSProber().Probe(ctx, named, trust, wait)
			return r.Reason, err
		},
		"ssh probe": func() (collection.Reachability, error) {
			r, err := collection.NewSSHProber().Probe(ctx, named, collection.SSHCredential{}, wait)
			return r.Reason, err
		},
		"ssh session": func() (collection.Reachability, error) {
			_, err := collection.NewSSHSessionDialer().Connect(ctx, named, wait)
			return "", err
		},
		"line session": func() (collection.Reachability, error) {
			_, err := collection.NewLineSessionDialer().Connect(ctx, named, wait)
			return "", err
		},
		"websocket": func() (collection.Reachability, error) {
			_, err := collection.NewWebSocketDialer().Connect(ctx, named, wait)
			return "", err
		},
		"snmp": func() (collection.Reachability, error) {
			_, err := collection.NewSNMPGetter().Get(ctx, named, "public", []string{".1.3.6.1.2.1.1.3.0"}, wait)
			return "", err
		},
		"icmp": func() (collection.Reachability, error) {
			r, err := collection.NewICMPPinger().Ping(ctx, "localhost", 1, wait)
			return r.Reason, err
		},
		"udp": func() (collection.Reachability, error) {
			_, err := collection.ListenDatagram(collection.DatagramConfig{Target: "localhost:9"})
			return "", err
		},
	} {
		r, err := dial()
		if got := fmt.Sprint(r, err); !strings.Contains(got, "a host name cannot stand for a simulated component") {
			t.Errorf("%s: %s, want the refusal of a name", name, got)
		}
	}
	if n := ln.accepted.Load(); n != 0 {
		t.Errorf("the test server saw %d connections, want none", n)
	}
	if _, r, err := collection.NewTCPDialer().Dial(ctx, ln.addr, wait); err != nil || !r.Up() {
		t.Errorf("dialed by its address: reach %q err %v, want it up", r, err)
	}
	restore()
	if _, r, err := collection.NewTCPDialer().Dial(ctx, named, wait); err != nil || !r.Up() {
		t.Errorf("a name for any other address: reach %q err %v, want it up", r, err)
	}
}
