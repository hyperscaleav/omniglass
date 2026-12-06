package bus_test

import (
	"testing"
	"time"
)

// A server whose database is cut off at the network still shuts down: the
// settlement sweep that was mid-query when the database went dark is
// cancelled by the shutdown rather than left running under a context nothing
// ends, since Shutdown waits for it (#3302).
func TestShutdownReturnsWhileTheSettlementSweepIsOnADeadDatabase(t *testing.T) {
	t.Parallel()
	_, relay, srv, _ := relayRig(t)

	relay.Blackhole(true)
	// Let a sweep tick (every few seconds) start its query into the black hole.
	time.Sleep(7 * time.Second)

	done := make(chan struct{})
	go func() { srv.Shutdown(); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("Shutdown never returned: the settlement sweep is stuck on a database that no longer answers")
	}
}
