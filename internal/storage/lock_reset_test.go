package storage

import (
	"context"
	"net/url"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/nettest"
)

// A partition pass that ends while its database is cut off at the network
// still returns: the reset of its lock timeout is bounded, and a connection
// that could not be reset is closed rather than handed back to the pool
// with the pass's setting. An unbounded reset here held a server's shutdown
// forever, since the clock waits for its running job (#3302).
func TestResetLockTimeoutIsBoundedOnADeadConnection(t *testing.T) {
	t.Parallel()
	if HarnessDSN == nil {
		t.Fatal("HarnessDSN is nil: the external TestMain no longer assigns it")
	}
	u, err := url.Parse(HarnessDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	relay := nettest.NewRelay(t, u.Host)
	u.Host = relay.Addr()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `set lock_timeout = '1000ms'`); err != nil {
		t.Fatal(err)
	}

	relay.Blackhole(true)
	done := make(chan struct{})
	go func() { resetLockTimeout(conn); close(done) }()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("resetting the lock timeout on a dead connection never returned")
	}
	if !conn.IsClosed() {
		t.Error("a connection whose reset failed was left open for the pool to reuse with the pass's lock timeout")
	}
}
