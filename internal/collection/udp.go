package collection

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/driver"
)

// The datagram primitive (#1037): an endpoint's udp socket. The line
// protocol rides it as datagrams, one line each: an exchange sends the
// request and takes the reply by its declared shape, a lost datagram is
// re-sent within the one timeout (an exchange holding a line that may be an
// earlier one's waits one more), and a datagram from the component that
// no exchange takes is offered to the endpoint's listeners. Each endpoint
// binds its own local port (the driver's listen-port input, else one the
// kernel picks) and its requests leave from it, so a reply and a push
// arrive on one socket with no table of sources (decision 5 of #1076).
//
// The socket is not connected: a connected udp socket filters other
// sources in the kernel, and a datagram from another source must be
// counted, not silently lost. The host's port-unreachable report still
// reaches the exchange (refused, not a timeout) through the socket's error
// queue, which the platform file turns on (IP_RECVERR on Linux; elsewhere a
// closed port reads as a timeout).

// SignalUDPResponseTime is the udp request rung's timing, one observation
// per answered probe (decision 7a of #1076; folded into rtt by #1063).
const SignalUDPResponseTime = probekeys.UDPResponseTime

// DatagramConfig is what an endpoint's socket is made from.
type DatagramConfig struct {
	// Target is the component's host:port.
	Target string
	// LocalPort is the port to bind; zero lets the kernel pick one.
	LocalPort int
	// Inbound hears every line from the component no exchange takes (nil
	// drops them).
	Inbound Inbound
	// Terminal classifies an answer, or the component's refusal, as a
	// refusal retrying cannot fix (the driver's terminal rules).
	Terminal Classifier
	// Resolve turns a named target into an address within ctx (nil: the
	// system resolver). A seam for tests; a literal IP target never calls it.
	Resolve func(ctx context.Context, network, target string) (*net.UDPAddr, error)
	// Guard refuses a target address the collector may not send to, judged on
	// the address the target resolves to, at bind and at every re-resolve (nil:
	// no guard).
	Guard *Guard
}

// DatagramAnswer is an answered exchange: the reply, the time from the send
// it answered, and how many sends the exchange made.
type DatagramAnswer struct {
	Line     string
	RTT      time.Duration
	Attempts int
}

// DatagramExchanger is the slice of an endpoint's socket a poll, a command
// or the request rung borrows. *DatagramConn satisfies it.
type DatagramExchanger interface {
	Exchange(ctx context.Context, line string, reply *driver.Reply, timeout time.Duration, retries int) (DatagramAnswer, error)
}

// maxDatagram bounds one datagram read; a text reply fits well within it.
const maxDatagram = 64 * 1024

// datagramAsk is the exchange awaiting its reply.
type datagramAsk struct {
	reply  *driver.Reply
	answer chan lineAnswer
	held   atomic.Pointer[heldAnswer]
	// line and timeout are what was sent and how long it is given.
	line    string
	timeout time.Duration
	resent  atomic.Bool
}

// datagramGhost is an answered exchange whose surplus replies may still be
// on the way: each send a slow component answers draws a reply, so an
// exchange settled on its third send can leave two behind. Until they are
// absorbed, or the exchange's timeout has passed again, a line repeating its
// answer is that surplus, never the next ask's answer.
//
// Loss settles an exchange on a later send too, but a lost send draws no
// reply, and a ghost then would starve the next ask of its own answer when
// that is the same line (a common ack), failing an ask sent once although the
// component acted. So a ghost is left only when the answer came back too soon
// after the last send to be that send's reply: sooner than half the
// component's latency, which the socket learns from sends answered at once,
// and only for a component slower than half a send's share (a faster one
// answers each send before the next goes out, so it leaves no surplus).
// Before the socket has learned the latency it leaves none. An exchange no
// send of which was answered leaves none either. A reply later than the whole
// timeout is therefore not told from the next ask's (the endpoint's timeout
// should exceed the component's latency), which is why every udp request
// declares its reply's shape.
type datagramGhost struct {
	answer    string
	remaining int
	until     time.Time
}

// absorbs reports a line that is the ghost's surplus.
func (g *datagramGhost) absorbs(line string, now time.Time) bool {
	return g != nil && g.remaining > 0 && !now.After(g.until) && line == g.answer
}

// DatagramConn is one endpoint's bound socket.
type DatagramConn struct {
	conn    *net.UDPConn
	network string // the socket's family, which a re-resolve keeps
	literal bool   // the target is an ip: nothing to follow
	cfg     DatagramConfig
	xmu     sync.Mutex // one exchange at a time

	owed        owedAnswers
	mu          sync.Mutex
	peer        *net.UDPAddr // the component's current address; Retarget moves it
	armed       *datagramAsk
	ghost       *datagramGhost
	latency     time.Duration // learned from sends answered at once; zero until one is
	foreign     int
	lastForeign string
	err         error

	done      chan struct{}
	closeOnce sync.Once
}

// ListenDatagram binds an endpoint's socket and starts its reader.
func ListenDatagram(cfg DatagramConfig) (*DatagramConn, error) {
	if cfg.Resolve == nil {
		cfg.Resolve = resolveUDPAddr
	}
	literal := literalTarget(cfg.Target)
	var peer *net.UDPAddr
	var err error
	if literal {
		peer, err = net.ResolveUDPAddr("udp", cfg.Target)
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), defaultSessionTimeout)
		defer cancel()
		peer, err = cfg.Resolve(ctx, "udp", cfg.Target)
	}
	if err != nil {
		return nil, fmt.Errorf("collection: udp target %s: %w", cfg.Target, err)
	}
	if err := cfg.Guard.checkTarget(cfg.Target, peer.IP); err != nil {
		return nil, fmt.Errorf("collection: udp target %s: %w", cfg.Target, err)
	}
	network := "udp4"
	if peer.IP.To4() == nil {
		network = "udp6"
	}
	conn, err := net.ListenUDP(network, &net.UDPAddr{Port: cfg.LocalPort})
	if err != nil {
		return nil, fmt.Errorf("collection: udp bind for %s: %w", cfg.Target, err)
	}
	if err := enableErrorQueue(conn, network == "udp6"); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("collection: udp socket for %s: %w", cfg.Target, err)
	}
	c := &DatagramConn{conn: conn, network: network, literal: literal, peer: peer, cfg: cfg, done: make(chan struct{})}
	goSupervised("udp reader "+cfg.Target, c.read, func(pe *PanicError) { c.fail(pe) })
	return c, nil
}

// literalTarget reports a target whose host is an ip address, which no name
// can move.
func literalTarget(target string) bool {
	host, _, err := net.SplitHostPort(target)
	if err != nil {
		return false
	}
	_, err = netip.ParseAddr(host)
	return err == nil
}

// resolveUDPAddr is the system resolver bound by ctx, which net.ResolveUDPAddr
// is not: a slow or hung resolver ends with the context. As it does, a name
// with both families answers its IPv4 address when the network is "udp".
func resolveUDPAddr(ctx context.Context, network, target string) (*net.UDPAddr, error) {
	host, service, err := net.SplitHostPort(target)
	if err != nil {
		return nil, err
	}
	port, err := net.DefaultResolver.LookupPort(ctx, network, service)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip"+strings.TrimPrefix(network, "udp"), host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, &net.DNSError{Err: "no addresses found", Name: host, IsNotFound: true}
	}
	return net.UDPAddrFromAddrPort(netip.AddrPortFrom(preferIPv4(ips), uint16(port))), nil
}

// preferIPv4 picks a resolved name's IPv4 address when it has one, else its
// first. LookupNetIP may answer an IPv4 address in its IPv6-mapped form, which
// is not Is4 and which a udp4 socket cannot send to, so each is unmapped first.
func preferIPv4(ips []netip.Addr) netip.Addr {
	for _, ip := range ips {
		if ip = ip.Unmap(); ip.Is4() {
			return ip
		}
	}
	return ips[0].Unmap()
}

// SessionTimeout is the timeout an endpoint's exchange runs under: the
// endpoint's own, or the default when it sets none.
func SessionTimeout(timeout time.Duration) time.Duration {
	if timeout <= 0 {
		return defaultSessionTimeout
	}
	return timeout
}

// Retarget re-resolves a named target, within ctx, and moves the peer to the
// address it now has, so the next send goes there and a reply from it is the
// component's. The socket stays bound: it is unconnected, so a new peer
// needs no rebind. It is called once per tick by the request rung, as the
// tcp-family transports resolve on every dial. A literal ip target never
// resolves. A failed or timed-out resolve keeps the last address and returns
// the error; the name is resolved within the socket's own family, so a name
// that moved to the other one reads as a failed resolve.
func (c *DatagramConn) Retarget(ctx context.Context) (from, to string, moved bool, err error) {
	if c.literal {
		return "", "", false, nil
	}
	next, err := c.cfg.Resolve(ctx, c.network, c.cfg.Target)
	if err != nil {
		return "", "", false, fmt.Errorf("collection: udp target %s: %w", c.cfg.Target, err)
	}
	if err := c.cfg.Guard.checkTarget(c.cfg.Target, next.IP); err != nil {
		return "", "", false, fmt.Errorf("collection: udp target %s: %w", c.cfg.Target, err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if sameAddr(c.peer, next) {
		return "", "", false, nil
	}
	from, to = c.peer.String(), next.String()
	c.peer = next
	// A ghost guards against the old address's surplus, which is now foreign
	// and dropped before routing; left in place it could swallow the new
	// address's genuine reply to the same ask.
	c.ghost = nil
	c.owed.forget()
	return from, to, true, nil
}

func sameAddr(a, b *net.UDPAddr) bool {
	return a.Port == b.Port && a.IP.Equal(b.IP) && a.Zone == b.Zone
}

// peerAddr is the component's current address.
func (c *DatagramConn) peerAddr() *net.UDPAddr {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.peer
}

// LocalAddr is the address the socket bound.
func (c *DatagramConn) LocalAddr() net.Addr { return c.conn.LocalAddr() }

// Done is closed once the socket is closed or its reader failed.
func (c *DatagramConn) Done() <-chan struct{} { return c.done }

// Close closes the socket; a later exchange fails.
func (c *DatagramConn) Close() error {
	c.fail(net.ErrClosed)
	return nil
}

func (c *DatagramConn) fail(err error) {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.err = err
		c.mu.Unlock()
		_ = c.conn.Close()
		close(c.done)
	})
}

// Err is why the socket ended: nil while it is open.
func (c *DatagramConn) Err() error { return c.cause() }

func (c *DatagramConn) cause() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// ForeignCount is how many datagrams from another source were dropped since
// the last drain.
func (c *DatagramConn) ForeignCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.foreign
}

// DrainForeign returns and resets the count of datagrams from another source
// since the last drain, with the last such source.
func (c *DatagramConn) DrainForeign() (n int, last string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n, last = c.foreign, c.lastForeign
	c.foreign, c.lastForeign = 0, ""
	return n, last
}

// fromPeer reports a datagram from the component itself: its address, on any
// port. The socket is the endpoint's own, so the address alone tells the
// component from a stranger, and gear that answers from a second socket or an
// ephemeral port is still the component (#1103).
func (c *DatagramConn) fromPeer(from *net.UDPAddr) bool {
	if from == nil {
		return false
	}
	return from.IP.Equal(c.peerAddr().IP)
}

// read is the reader goroutine: every datagram from the component is split
// into its lines and routed; one from another source is counted and
// dropped; the host's report of an unreachable port answers the exchange
// in flight.
func (c *DatagramConn) read() {
	buf := make([]byte, maxDatagram)
	for {
		n, from, err := c.conn.ReadFromUDP(buf)
		if err != nil {
			var errno syscall.Errno
			if errors.As(err, &errno) {
				// The error queue's report of an earlier send: consumed, so
				// it neither repeats nor holds the receive buffer.
				drainErrorQueue(c.conn)
				c.answer(nil, lineAnswer{err: fmt.Errorf("collection: udp %s: %w", c.cfg.Target, err)})
				continue
			}
			c.fail(err)
			return
		}
		if !c.fromPeer(from) {
			c.mu.Lock()
			c.foreign++
			c.lastForeign = from.String()
			c.mu.Unlock()
			continue
		}
		for _, line := range strings.Split(string(buf[:n]), "\n") {
			if line = trimLine(line); line != "" {
				c.route(line)
			}
		}
	}
}

// route hands a line from the component to the exchange in flight or the
// listeners, with the held line connection's precedence (#817): a line a
// listener claims is the listener's, and the exchange has it too only when
// its declared answer shape matches; with no shape declared, the first line
// no listener claims answers; an unclaimed line matching the error shape
// answers as the component's refusal; whatever is left is unclaimed.
func (c *DatagramConn) route(line string) {
	claimed := c.cfg.Inbound != nil && c.cfg.Inbound.Claim(driver.LineMessage(line))
	c.mu.Lock()
	if g := c.ghost; !claimed && g.absorbs(line, time.Now()) {
		g.remaining--
		c.mu.Unlock()
		return // a surplus reply to an exchange already settled
	}
	a := c.armed
	c.mu.Unlock()
	owedTo, owed := "", false
	if !claimed {
		owedTo, owed = c.owed.take(line, a != nil)
	}
	if a != nil {
		switch {
		case c.owed.hold(a.line, &a.held, a.reply, line, claimed, owedTo, owed, a.resent.Load(), a.timeout):
		case (a.reply != nil && a.reply.Accepts(line)) || (a.reply == nil && !claimed):
			if c.answer(a, lineAnswer{line: line}) {
				return
			}
		case !claimed && a.reply.Fails(line):
			if c.answer(a, lineAnswer{line: line, refused: true}) {
				return
			}
		}
	}
	if !claimed && c.cfg.Inbound != nil {
		c.cfg.Inbound.Unclaimed(driver.LineMessage(line))
	}
}

// answer hands the armed exchange its outcome, once. want names the ask the
// line was judged against (nil: whichever is armed). false when that ask is
// no longer armed.
func (c *DatagramConn) answer(want *datagramAsk, ans lineAnswer) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	a := c.armed
	if a == nil || (want != nil && a != want) {
		return false
	}
	c.armed = nil
	a.answer <- ans // buffered, and disarmed: never blocks
	return true
}

// Exchange sends one line and waits for its reply, re-sending it up to
// retries more times; the attempts share the timeout equally, so a lost
// datagram costs its share and the sends never outlast the timeout. An
// exchange holding a line that may be an earlier one's (owedAnswers) then
// waits one more timeout. A
// reply matching the error shape fails it with the component's text, and
// one the driver declares terminal fails it with a refusal retrying cannot
// fix; neither is retried, nor is the host's report of an unreachable port.
func (c *DatagramConn) Exchange(ctx context.Context, line string, reply *driver.Reply, timeout time.Duration, retries int) (answered DatagramAnswer, failed error) {
	if timeout <= 0 {
		timeout = defaultSessionTimeout
	}
	if retries < 0 {
		retries = 0
	}
	c.xmu.Lock()
	defer c.xmu.Unlock()
	select {
	case <-c.done:
		return DatagramAnswer{}, fmt.Errorf("collection: udp %s: %w", c.cfg.Target, c.cause())
	default:
	}
	ask := &datagramAsk{line: line, reply: reply, timeout: timeout, answer: make(chan lineAnswer, 1)}
	c.mu.Lock()
	c.armed = ask
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		if c.armed == ask {
			c.armed = nil
		}
		c.mu.Unlock()
		// A held terminal line refuses the endpoint whichever line drew it,
		// and then nothing says whether this one ran.
		for _, l := range ask.held.Load().lines() {
			if terr := c.cfg.Terminal.classify(l); terr != nil {
				failed = lostAnswer{fmt.Errorf("collection: udp %s: %w", c.cfg.Target, terr)}
			}
		}
	}()
	share := timeout / time.Duration(retries+1)
	payload := []byte(line + "\r\n")
	first := time.Now()
	for attempt := 1; attempt <= retries+1; attempt++ {
		sent := time.Now()
		if attempt > 1 {
			ask.resent.Store(true)
		}
		if _, err := c.conn.WriteToUDP(payload, c.peerAddr()); err != nil {
			// A retry that cannot be sent leaves the earlier sends unanswered.
			return DatagramAnswer{}, lostIf(attempt > 1, fmt.Errorf("collection: udp send %s: %w", c.cfg.Target, err))
		}
		t := time.NewTimer(share)
		select {
		case a := <-ask.answer:
			t.Stop()
			if a.err == nil {
				c.learn(a.line, attempt, time.Since(sent), share, timeout)
			}
			if a.err != nil && attempt > 1 {
				// A retry that found the port closed leaves the earlier
				// sends unanswered (#4253).
				a.err = lostAnswer{a.err}
			}
			// Timed from the first send: a reply may answer any send, so
			// the time is what the exchange took, a lost datagram's retry
			// included, and never less than the component's latency.
			return c.settle(line, a, DatagramAnswer{Line: a.line, RTT: time.Since(first), Attempts: attempt})
		case <-c.done:
			t.Stop()
			if got, err, ok := cutShort(&ask.held, "udp "+c.cfg.Target, line); ok {
				return DatagramAnswer{Line: got}, err
			}
			return DatagramAnswer{}, lostAnswer{fmt.Errorf("collection: udp %s: %w", c.cfg.Target, c.cause())}
		case <-ctx.Done():
			t.Stop()
			c.owed.abandon(line, reply, attempt, timeout)
			if got, err, ok := cutShort(&ask.held, "udp "+c.cfg.Target, line); ok {
				return DatagramAnswer{Line: got}, err
			}
			return DatagramAnswer{}, lostAnswer{fmt.Errorf("collection: udp %s: %w", c.cfg.Target, ctx.Err())}
		case <-t.C:
		}
	}
	// A held line may be an earlier exchange's: one more timeout for another.
	if ask.held.Load() != nil {
		t := time.NewTimer(timeout)
		defer t.Stop()
		select {
		case a := <-ask.answer:
			return c.settle(line, a, DatagramAnswer{Line: a.line, RTT: time.Since(first), Attempts: retries + 1})
		case <-c.done:
			if got, err, ok := cutShort(&ask.held, "udp "+c.cfg.Target, line); ok {
				return DatagramAnswer{Line: got}, err
			}
			return DatagramAnswer{}, lostAnswer{fmt.Errorf("collection: udp %s: %w", c.cfg.Target, c.cause())}
		case <-ctx.Done():
			c.owed.abandon(line, reply, retries+1, timeout)
			if got, err, ok := cutShort(&ask.held, "udp "+c.cfg.Target, line); ok {
				return DatagramAnswer{Line: got}, err
			}
			return DatagramAnswer{}, lostAnswer{fmt.Errorf("collection: udp %s: %w", c.cfg.Target, ctx.Err())}
		case <-t.C:
		}
	}
	switch held, holding, success := c.owed.giveUp(line, &ask.held, reply, retries+1, timeout); {
	case success:
		return c.settle(line, lineAnswer{line: held}, DatagramAnswer{Line: held, RTT: ask.held.Load().at.Sub(first), Attempts: retries + 1})
	case holding:
		return DatagramAnswer{}, &unsureAnswer{target: "udp " + c.cfg.Target, request: line, line: held}
	}
	return DatagramAnswer{}, &datagramTimeout{target: c.cfg.Target, line: line, timeout: timeout, attempts: retries + 1}
}

// learn takes an answered exchange's timing: a send answered at once is a
// latency sample (averaged, so the estimate follows a component that slows),
// and an answer on a later send that came back sooner than half that latency
// after the last send answered an earlier one, so the sends after it may
// still draw replies: their ghost is left for one more timeout.
func (c *DatagramConn) learn(answer string, attempt int, sinceLast, share, timeout time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if attempt == 1 {
		if c.latency == 0 {
			c.latency = sinceLast
		} else {
			c.latency = (4*c.latency + sinceLast) / 5
		}
		return
	}
	if c.latency > share/2 && sinceLast < c.latency/2 {
		c.ghost = &datagramGhost{answer: answer, remaining: attempt - 1, until: time.Now().Add(timeout)}
	}
}

// settle turns a delivered outcome into the exchange's result: an error
// (the host's report), the component's refusal, or the answer, each
// classified by the driver's terminal rules first.
func (c *DatagramConn) settle(line string, a lineAnswer, ans DatagramAnswer) (DatagramAnswer, error) {
	if a.err != nil {
		return DatagramAnswer{}, a.err
	}
	if terr := c.cfg.Terminal.classify(a.line); terr != nil {
		return DatagramAnswer{}, terr
	}
	if a.refused {
		// The component's refusal is still its answer: its round trip
		// comes back beside the refusal.
		var err error = &RefusedError{Request: line, Line: a.line}
		if ans.Attempts > 1 {
			// An earlier send may have run with its reply lost (#4253).
			err = lostAnswer{err}
		}
		return ans, err
	}
	return ans, nil
}

// datagramTimeout is an exchange no attempt of which was answered: a
// timeout (net.Error), and ErrNoAnswer.
type datagramTimeout struct {
	target   string
	line     string
	timeout  time.Duration
	attempts int
}

func (e *datagramTimeout) Error() string {
	return fmt.Sprintf("collection: udp %s: %q got no answer within %s (%d sent): %v", e.target, e.line, e.timeout, e.attempts, ErrNoAnswer)
}
func (e *datagramTimeout) Unwrap() error    { return ErrNoAnswer }
func (e *datagramTimeout) answerLost() bool { return true }
func (e *datagramTimeout) Timeout() bool    { return true }
func (e *datagramTimeout) Temporary() bool  { return true }
