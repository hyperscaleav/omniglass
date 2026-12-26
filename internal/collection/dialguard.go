package collection

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"syscall"
	"time"

	"github.com/hyperscaleav/omniglass/internal/egress"
)

// The dial seam. Every outbound connection collection makes (tcp, tls, ssh,
// telnet, http, websocket, http stream, line sessions, snmp, udp and icmp)
// takes its dialer from here, so what a collector may reach is written once.
//
// A nil *Guard is no guard: the dial is exactly net.Dialer's, which is what an
// outpost runs. The server collects with a guard, so a device address an
// operator typed cannot point the server at its own machine, its cloud
// metadata service or its private network by mistake. The check runs on the
// address actually connected, at connect time, so a host name that resolves to
// a refused address is refused too.

// Guard says which addresses a collector refuses to connect to.
//
// Loopback, link-local and cloud metadata addresses are always refused. The
// private ranges (RFC 1918, unique-local, carrier-grade NAT and the other
// non-public ranges) are refused unless AllowPrivate is set. The classifier
// is internal/egress's; this type only chooses the rules and words the
// refusal.
type Guard struct {
	AllowPrivate bool
	// Self is the host's own interface addresses (#3513), refused so an
	// endpoint aimed at the server's own LAN or public address cannot reach the
	// server's own listeners. Read with SelfAddrs when the guard is built.
	Self []netip.Addr
}

// SelfAddrs is the addresses of this host's network interfaces, plain (no zone,
// no IPv4-in-IPv6). It returns none when they cannot be read.
func SelfAddrs() []netip.Addr {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	var out []netip.Addr
	for _, a := range addrs {
		var ip net.IP
		switch v := a.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		}
		if addr, ok := netip.AddrFromSlice(ip); ok {
			out = append(out, addr.WithZone("").Unmap())
		}
	}
	return out
}

// GuardError is a connection the guard refused. Its Reason is a plain
// sentence that names the guard; Classify reads it as the probe's reason, so
// it shows on the endpoint's reachability like any other failure.
type GuardError struct{ Reason string }

func (e *GuardError) Error() string { return e.Reason }

// Reachability is the refusal as a probe's reason.
func (e *GuardError) Reachability() Reachability { return Reachability(e.Reason) }

// AsGuardError finds a guard refusal anywhere in err's chain.
func AsGuardError(err error) (*GuardError, bool) {
	var ge *GuardError
	if errors.As(err, &ge) {
		return ge, true
	}
	return nil, false
}

// Check judges one address. It returns nil for a nil guard.
func (g *Guard) Check(a netip.Addr) error {
	if g == nil {
		return nil
	}
	if a.Zone() != "" {
		a = a.WithZone("")
	}
	// An IPv4 address held in 16 bytes reads as the plain address it is.
	a = a.Unmap()
	switch {
	case egress.IsMetadata(a):
		return &GuardError{Reason: fmt.Sprintf("the server does not connect to cloud metadata addresses (%s)", a)}
	case egress.IsLoopback(a):
		return &GuardError{Reason: fmt.Sprintf("the server does not connect to loopback addresses (%s)", a)}
	case egress.IsLinkLocal(a):
		return &GuardError{Reason: fmt.Sprintf("the server does not connect to link-local addresses (%s)", a)}
	case slices.Contains(g.Self, a):
		return &GuardError{Reason: fmt.Sprintf("the server does not connect to its own addresses (%s)", a)}
	case egress.IsInternal(a) && !g.AllowPrivate:
		return &GuardError{Reason: fmt.Sprintf("the server does not connect to private addresses (%s) while the collection setting for private ranges is off", a)}
	}
	return nil
}

// CheckIP is Check on a net.IP.
func (g *Guard) CheckIP(ip net.IP) error {
	if g == nil {
		return nil
	}
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return &GuardError{Reason: "the server does not connect to an unreadable address"}
	}
	return g.Check(a)
}

// Control is a net.Dialer Control hook that runs the check on the socket about
// to connect. It is nil for a nil guard.
func (g *Guard) Control() func(network, address string, c syscall.RawConn) error {
	if g == nil {
		return nil
	}
	return func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return &GuardError{Reason: fmt.Sprintf("the server does not connect to an unreadable address (%s)", address)}
		}
		return g.Check(ap.Addr())
	}
}

// newDialer is the one place collection builds a net.Dialer. keepAlive zero
// leaves the net package's default.
func newDialer(g *Guard, timeout, keepAlive time.Duration) net.Dialer {
	return net.Dialer{Timeout: timeout, KeepAlive: keepAlive, Control: g.Control()}
}

// heldDialer is the dialer of every held session: the keepalive, and the
// limit on a peer that acknowledges nothing (SessionSilenceLimit).
type heldDialer struct{ d net.Dialer }

func newHeldDialer(g *Guard, timeout time.Duration) heldDialer {
	return heldDialer{d: newDialer(g, timeout, SessionKeepAlive)}
}

// DialContext dials, then sets the limit: set before the connect it would cut
// short a connect the endpoint's timeout allows longer.
func (h heldDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	c, err := h.d.DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	if tc, ok := c.(*net.TCPConn); ok {
		raw, err := tc.SyscallConn()
		if err == nil {
			err = limitSilence(raw, SessionSilenceLimit)
		}
		if err != nil {
			_ = c.Close()
			return nil, fmt.Errorf("limit a silent peer: %w", err)
		}
	}
	return c, nil
}

// DialOption tunes a real transport's constructor.
type DialOption func(*dialOptions)

type dialOptions struct{ guard *Guard }

// WithGuard has the transport dial through g. A nil g is no guard.
func WithGuard(g *Guard) DialOption { return func(o *dialOptions) { o.guard = g } }

func guardOf(opts []DialOption) *Guard {
	var o dialOptions
	for _, f := range opts {
		f(&o)
	}
	return o.guard
}
