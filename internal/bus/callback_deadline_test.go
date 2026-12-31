package bus_test

import (
	"encoding/json"
	"github.com/hyperscaleav/omniglass/internal/outpost/identity/identitytest"
	"testing"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/collection"
)

// within runs fn on its own goroutine and fails the test, rather than
// wedging the package, when fn has not returned by d.
func within(t *testing.T, d time.Duration, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s did not return within %s", what, d)
	}
}

// A control-plane callback whose database is cut off at the network is
// bounded by its own deadline, so the next message on the same subscription
// is served once the network returns: NATS runs a subscription's callbacks
// serially, and an unbounded call held every later message behind it (#3325).
func TestControlPlaneCallbacksAgainstABlackHoledDatabaseAreBoundedAndTheNextIsServed(t *testing.T) {
	r, relay, _, nc := relayRig(t)
	defer bus.SetCallbackDeadlines(500*time.Millisecond, 500*time.Millisecond)()
	pull := func(wait time.Duration) (*nats.Msg, error) {
		return nc.Request(collection.CommandSubject(ledgerOutpost), nil, wait)
	}
	report := func(wait time.Duration) (*nats.Msg, error) {
		b, _ := json.Marshal(collection.CommandStatus{ID: 1})
		return nc.Request(collection.CommandStatusSubject(ledgerOutpost), b, wait)
	}
	heartbeatAt := func() (at time.Time) {
		if err := r.conn.QueryRow(r.ctx, `select coalesce(last_heartbeat_at, 'epoch') from outpost where name = $1`, ledgerOutpost).Scan(&at); err != nil {
			t.Fatalf("read the heartbeat: %v", err)
		}
		return at
	}
	before := heartbeatAt()

	relay.Blackhole(true)

	// A command pull the store cannot read is not answered (the outpost
	// re-pulls); here it ends at the client's own wait, not at the server's.
	within(t, 20*time.Second, "the blackholed command pull", func() {
		if _, err := pull(3 * time.Second); err == nil {
			t.Error("a command pull against a blackholed database was answered")
		}
	})
	// A report the store could not record is answered retry, inside the bound.
	within(t, 20*time.Second, "the blackholed command report", func() {
		m, err := report(10 * time.Second)
		if err != nil {
			t.Errorf("the report was not answered: %v", err)
			return
		}
		if string(m.Data) != collection.AckRetry {
			t.Errorf("a report the database could not take was answered %q, want %q", m.Data, collection.AckRetry)
		}
	})
	// A heartbeat is dropped.
	if err := nc.Publish(collection.HeartbeatSubject(ledgerOutpost), nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond)

	relay.Blackhole(false)

	// Each subscription serves its next message once the database returns.
	within(t, 60*time.Second, "the command pull after the network returned", func() {
		deadline := time.Now().Add(40 * time.Second)
		for {
			if _, err := pull(3 * time.Second); err == nil {
				return
			}
			if time.Now().After(deadline) {
				t.Error("the command pull was never served once the network returned")
				return
			}
		}
	})
	within(t, 60*time.Second, "the command report after the network returned", func() {
		deadline := time.Now().Add(40 * time.Second)
		for {
			if m, err := report(3 * time.Second); err == nil && string(m.Data) != collection.AckRetry {
				return
			}
			if time.Now().After(deadline) {
				t.Error("the command report was never served once the network returned")
				return
			}
		}
	})
	within(t, 60*time.Second, "the heartbeat after the network returned", func() {
		deadline := time.Now().Add(40 * time.Second)
		for {
			_ = nc.Publish(collection.HeartbeatSubject(ledgerOutpost), nil)
			time.Sleep(300 * time.Millisecond)
			if heartbeatAt().After(before) {
				return
			}
			if time.Now().After(deadline) {
				t.Error("no heartbeat was recorded once the network returned")
				return
			}
		}
	})
}

// An outpost authenticating while the database is cut off at the network is
// refused inside the auth bound rather than held, and is admitted once the
// database returns (#3325).
func TestAnOutpostAuthAgainstABlackHoledDatabaseIsRefusedInTheBoundAndAdmittedAfter(t *testing.T) {
	r, relay, srv, _ := relayRig(t)
	defer bus.SetCallbackDeadlines(500*time.Millisecond, 500*time.Millisecond)()
	connect := func() (*nats.Conn, error) {
		return nats.Connect(srv.ClientURL(), busca.Trust(srv.CACert()), identitytest.Login(t, srv.ClientURL(), srv.CACert(), ledgerOutpost, r.token), nats.Timeout(30*time.Second))
	}

	relay.Blackhole(true)
	within(t, 20*time.Second, "the blackholed outpost auth", func() {
		nc, err := connect()
		if err == nil {
			nc.Close()
			t.Error("an outpost was admitted while the database was away")
		}
	})

	relay.Blackhole(false)
	within(t, 60*time.Second, "the outpost auth after the network returned", func() {
		deadline := time.Now().Add(40 * time.Second)
		for {
			nc, err := connect()
			if err == nil {
				nc.Close()
				return
			}
			if time.Now().After(deadline) {
				t.Errorf("the outpost was never admitted once the network returned: %v", err)
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
	})
}
