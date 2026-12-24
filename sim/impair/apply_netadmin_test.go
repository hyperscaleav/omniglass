//go:build linux && netadmin

// The real applier against the kernel: run only where the test holds
// NET_ADMIN in a network namespace of its own (make test-netadmin runs it in
// a container), never on a host whose firewall it would rewrite.
package impair

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"syscall"
	"testing"
	"time"

	probing "github.com/prometheus-community/pro-bing"
)

func listen(t *testing.T, addr string) {
	t.Helper()
	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
}

// dial reports how long a TCP connect took, and whether it timed out rather
// than being refused.
func dial(addr string) (time.Duration, error) {
	start := time.Now()
	c, err := net.DialTimeout("tcp", addr, 1500*time.Millisecond)
	if err == nil {
		c.Close()
	}
	return time.Since(start), err
}

// pings sends one unprivileged echo, as the collector's pinger does.
func pings(t *testing.T, target string) bool {
	t.Helper()
	p, err := probing.NewPinger(target)
	if err != nil {
		t.Fatalf("ping %s: %v", target, err)
	}
	p.Count, p.Timeout = 1, time.Second
	p.SetPrivileged(false)
	if err := p.RunWithContext(context.Background()); err != nil {
		t.Fatalf("ping %s: %v", target, err)
	}
	return p.Statistics().PacketsRecv > 0
}

func TestNetlinkApplierBreaksAndRestoresComponents(t *testing.T) {
	if os.Getenv("OMNIGLASS_NETADMIN") != "1" {
		t.Fatal("this test rewrites the network it runs in; run it through make test-netadmin")
	}
	a, b := netip.MustParseAddr("127.61.0.1"), netip.MustParseAddr("127.61.0.2")
	listen(t, "127.61.0.1:8080")
	listen(t, "127.61.0.2:8080")
	ap := NewNetlink()
	t.Cleanup(func() { _ = ap.Clear() })

	// Before: everything answers, including an address with no component.
	if !pings(t, "127.61.0.99") {
		t.Fatal("precondition: loopback answers ping for any address")
	}

	if err := ap.Apply(PlanFor([]Component{
		{Addr: a, Impairment: Impairment{LatencyMs: 200}},
		{Addr: b, Impairment: Impairment{Unplugged: true}},
	})); err != nil {
		t.Fatalf("apply: %v", err)
	}
	// Unplugged: dark on TCP (a timeout, not a refusal) and on ICMP.
	if took, err := dial("127.61.0.2:8080"); err == nil || !isTimeout(err) {
		t.Errorf("unplugged device: connect took %v with %v, want a timeout", took, err)
	}
	if pings(t, "127.61.0.2") {
		t.Error("an unplugged device answered ping")
	}
	// Ping tells the truth: a component answers, an empty address does not.
	if !pings(t, "127.61.0.1") {
		t.Error("a served device stopped answering ping")
	}
	if pings(t, "127.61.0.99") {
		t.Error("an address with no device answered ping")
	}
	// Latency: the connect pays the component's delay.
	if took, err := dial("127.61.0.1:8080"); err != nil || took < 180*time.Millisecond {
		t.Errorf("delayed device: connect took %v (%v), want at least the 200ms delay", took, err)
	}

	// Total loss cuts the component off; a re-apply replaces the old state.
	if err := ap.Apply(PlanFor([]Component{{Addr: a, Impairment: Impairment{LossPct: 100}}, {Addr: b}})); err != nil {
		t.Fatalf("re-apply: %v", err)
	}
	if _, err := dial("127.61.0.1:8080"); err == nil {
		t.Error("a device at 100% loss accepted a connection")
	}
	if took, err := dial("127.61.0.2:8080"); err != nil || took > 100*time.Millisecond {
		t.Errorf("a replugged device: connect took %v (%v)", took, err)
	}

	// Clear restores the network as it was.
	if err := ap.Clear(); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if _, err := dial("127.61.0.1:8080"); err != nil {
		t.Errorf("after clear: %v", err)
	}
	if !pings(t, "127.61.0.99") {
		t.Error("after clear, loopback no longer answers for any address")
	}
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// serveBulk answers each connection by reading what the client sends, then
// writing n bytes back: a component a collector downloads from and uploads to.
func serveBulk(t *testing.T, addr string, n int) {
	t.Helper()
	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = io.Copy(io.Discard, c)
				_, _ = c.Write(make([]byte, n))
			}(c)
		}
	}()
}

// transfer sends up bytes, then reads until the component closes, and reports
// how long the whole exchange took: the component answers only after it has
// read everything sent.
func transfer(t *testing.T, addr string, up int) time.Duration {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	start := time.Now()
	if _, err := c.Write(make([]byte, up)); err != nil {
		t.Fatal(err)
	}
	_ = c.(*net.TCPConn).CloseWrite()
	if _, err := io.Copy(io.Discard, c); err != nil {
		t.Fatal(err)
	}
	return time.Since(start)
}

// A rate limit holds in both directions (what the collector downloads as
// well as what it sends), while the latency still counts once per round
// trip: the return path is rate limited but not delayed.
func TestNetlinkRateLimitsBothDirections(t *testing.T) {
	if os.Getenv("OMNIGLASS_NETADMIN") != "1" {
		t.Fatal("this test rewrites the network it runs in; run it through make test-netadmin")
	}
	const dev = "127.63.0.5"
	serveBulk(t, dev+":9090", 64<<10) // the component sends 64 KiB
	serveBulk(t, dev+":9091", 0)      // the component only takes
	ap := NewNetlink()
	t.Cleanup(func() { _ = ap.Clear() })
	if err := ap.Apply(PlanFor([]Component{{Addr: netip.MustParseAddr(dev), Impairment: Impairment{LatencyMs: 200, RateKbit: 256}}})); err != nil {
		t.Fatal(err)
	}
	// 64 KiB at 256 kbit/s is about two seconds each way.
	if down := transfer(t, dev+":9090", 0); down < 1500*time.Millisecond {
		t.Errorf("downloaded 64 KiB from a 256 kbit/s device in %v; the rate does not hold toward the collector", down)
	}
	if up := transfer(t, dev+":9091", 64<<10); up < 1500*time.Millisecond {
		t.Errorf("uploaded 64 KiB to a 256 kbit/s device in %v; the rate does not hold toward the device", up)
	}
	took, err := dial(dev + ":9090")
	if err != nil {
		t.Fatal(err)
	}
	if took < 190*time.Millisecond || took > 350*time.Millisecond {
		t.Errorf("a connect took %v with 200 ms of latency; want the latency once per round trip", took)
	}
}

// A component with its cable pulled sends nothing either (#3393). If what it
// sends still arrives (a retransmit on a held connection, a datagram), the
// collector's keepalive never gives up and the session goes on reading up.
func TestNetlinkUnpluggedComponentSendsNothing(t *testing.T) {
	if os.Getenv("OMNIGLASS_NETADMIN") != "1" {
		t.Fatal("this test rewrites the network it runs in; run it through make test-netadmin")
	}
	const dev = "127.61.0.3"
	l, err := net.Listen("tcp", dev+":8081")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := l.Accept()
		if err == nil {
			accepted <- c
		}
	}()
	// The collector: a held connection with a short keepalive, and a socket
	// waiting for datagrams.
	d := net.Dialer{Timeout: time.Second, KeepAliveConfig: net.KeepAliveConfig{
		Enable: true, Idle: time.Second, Interval: time.Second, Count: 3}}
	held, err := d.Dial("tcp", dev+":8081")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { held.Close() })
	var side net.Conn
	select {
	case side = <-accepted:
		t.Cleanup(func() { side.Close() })
	case <-time.After(2 * time.Second):
		t.Fatal("the component never accepted the connection")
	}
	in, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.Close() })

	ap := NewNetlink()
	t.Cleanup(func() { _ = ap.Clear() })
	if err := ap.Apply(PlanFor([]Component{{Addr: netip.MustParseAddr(dev), Impairment: Impairment{Unplugged: true}}})); err != nil {
		t.Fatalf("apply: %v", err)
	}

	// A datagram from the component's address never arrives.
	out, err := net.DialUDP("udp", &net.UDPAddr{IP: net.ParseIP(dev)}, in.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { out.Close() })
	if _, err := out.Write([]byte("push")); err != nil {
		t.Fatal(err)
	}
	_ = in.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, err := in.ReadFrom(make([]byte, 16)); err == nil {
		t.Error("a datagram from an unplugged component arrived")
	}

	// What it writes on the held connection never arrives, and the collector's
	// keepalive gives the connection up.
	if _, err := side.Write([]byte("status\r\n")); err != nil {
		t.Fatal(err)
	}
	_ = held.SetReadDeadline(time.Now().Add(15 * time.Second))
	n, err := held.Read(make([]byte, 64))
	if n > 0 {
		t.Fatalf("read %d bytes from an unplugged component", n)
	}
	if !errors.Is(err, syscall.ETIMEDOUT) {
		t.Errorf("the held connection ended with %v, want the keepalive to time it out", err)
	}
}
