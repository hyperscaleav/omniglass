package sim

import (
	"net"
	"sync"
)

// trackedListener remembers every connection it accepts so Close can end
// them along with the accept loop. Closing a plain listener leaves accepted
// connections serving, so a stopped (or darkened) component would keep
// answering clients that were already connected.
type trackedListener struct {
	net.Listener
	onAccept func(net.Conn)        // nil: accept silently
	observe  *componentObservation // nil: connections are not observed
	protocol obsProtocol
	mu       sync.Mutex
	conns    map[net.Conn]struct{}
	closed   bool
}

// observedAs counts each accepted connection, and its end, on a protocol of
// the component's observation.
func (l *trackedListener) observedAs(d *componentObservation, p obsProtocol) *trackedListener {
	l.observe, l.protocol = d, p
	return l
}

func trackConns(l net.Listener, onAccept func(net.Conn)) *trackedListener {
	return &trackedListener{Listener: l, onAccept: onAccept, conns: map[net.Conn]struct{}{}}
}

func (l *trackedListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		_ = c.Close()
		return nil, net.ErrClosed
	}
	tc := &trackedConn{Conn: c, owner: l}
	l.conns[tc] = struct{}{}
	l.observe.connected(l.protocol)
	if l.onAccept != nil {
		l.onAccept(c)
	}
	return tc, nil
}

// Close stops accepting and closes every live accepted connection.
func (l *trackedListener) Close() error {
	l.mu.Lock()
	l.closed = true
	conns := l.conns
	l.conns = map[net.Conn]struct{}{}
	l.mu.Unlock()
	err := l.Listener.Close()
	for c := range conns {
		tc := c.(*trackedConn)
		tc.release()
		_ = tc.Conn.Close()
	}
	return err
}

type trackedConn struct {
	net.Conn
	owner *trackedListener
	once  sync.Once
}

func (c *trackedConn) Close() error {
	c.release()
	return c.Conn.Close()
}

// release forgets the connection and lowers the open gauge, once, whether
// the server or the listener's Close ends it first.
func (c *trackedConn) release() {
	c.once.Do(func() {
		c.owner.mu.Lock()
		delete(c.owner.conns, c)
		c.owner.mu.Unlock()
		c.owner.observe.disconnected(c.owner.protocol)
	})
}

// logConnect reports an accepted connection as a hit: a reachability probe
// connects and closes without a request, and it reached the component as much
// as any request did.
func (d *Component) logConnect(c net.Conn) {
	if d.Logger == nil {
		return
	}
	port := 0
	if a, ok := c.LocalAddr().(*net.TCPAddr); ok {
		port = a.Port
	}
	d.Logger(RequestLog{
		ComponentID: d.ComponentID, Hostname: d.Hostname, Protocol: "tcp", Method: "CONNECT",
		Port: port, Remote: c.RemoteAddr().String(), LocalAddr: c.LocalAddr().String(),
	})
}
