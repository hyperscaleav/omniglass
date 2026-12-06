package nettest

import (
	"net"
	"sync"
	"testing"
)

// Relay is a TCP relay between a test's gateway and its Postgres, so a test
// can take the database away at the network: Down refuses new connections and
// closes the open ones, as a database that went away does; Blackhole keeps
// every connection open and carries nothing, as a database cut off at the
// network does, where no error ever reaches the client.
type Relay struct {
	ln       net.Listener
	upstream string
	mu       sync.Mutex
	down     bool
	hole     bool
	conns    []net.Conn
}

// NewRelay listens on a loopback port and relays each connection to upstream
// (host:port), until the test ends.
func NewRelay(t testing.TB, upstream string) *Relay {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := &Relay{ln: ln, upstream: upstream}
	t.Cleanup(func() { _ = ln.Close(); r.Down(true) })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			r.mu.Lock()
			if r.down {
				r.mu.Unlock()
				_ = c.Close()
				continue
			}
			up, err := net.Dial("tcp", r.upstream)
			if err != nil {
				r.mu.Unlock()
				_ = c.Close()
				continue
			}
			r.conns = append(r.conns, c, up)
			r.mu.Unlock()
			go func() { r.pipe(up, c); _ = up.Close(); _ = c.Close() }()
			go func() { r.pipe(c, up); _ = up.Close(); _ = c.Close() }()
		}
	}()
	return r
}

// Addr is the relay's listen address, to put in a DSN in place of the
// database's.
func (r *Relay) Addr() string { return r.ln.Addr().String() }

// pipe copies src to dst, discarding what it reads while the relay is a hole.
func (r *Relay) pipe(dst, src net.Conn) {
	buf := make([]byte, 32*1024)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			r.mu.Lock()
			hole := r.hole
			r.mu.Unlock()
			if !hole {
				if _, werr := dst.Write(buf[:n]); werr != nil {
					return
				}
			}
		}
		if err != nil {
			return
		}
	}
}

// Blackhole makes the relay swallow traffic with its connections still open.
func (r *Relay) Blackhole(on bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hole = on
}

// Down refuses new connections and closes the open ones (true), or accepts
// them again (false).
func (r *Relay) Down(down bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.down = down
	if down {
		for _, c := range r.conns {
			_ = c.Close()
		}
		r.conns = nil
	}
}
