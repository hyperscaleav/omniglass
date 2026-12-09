package storage

import (
	"context"
	"net/url"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/nettest"
)

// The eval-key lookup a landing makes once it commits is bounded on its own:
// with the database cut off at the network it gives up within its bound and
// leaves the wake unkeyed, for its due mark to carry, instead of holding the
// landing's lane until TCP gives up (#3249).
func TestTheWakesEvalKeyLookupIsBounded(t *testing.T) {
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
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p, err := NewPG(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	t.Cleanup(func() { relay.Down(true) }) // frees anything still stuck, so Close returns

	relay.Blackhole(true)
	wakes := []Wake{{Component: "0190a0b0-0000-7000-8000-000000000001", Key: "room-temperature", TS: time.Now()}}
	done := make(chan struct{})
	go func() { p.resolveEvalKeys(context.Background(), wakes); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the eval-key lookup on a dead connection never returned")
	}
	if wakes[0].EvalKey != (EvalKey{}) {
		t.Errorf("a lookup that could not reach the database keyed the wake %v", wakes[0].EvalKey)
	}
}
