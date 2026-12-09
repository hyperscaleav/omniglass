package outpost

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
)

// The spool's ack after commit (#3300): one batch in flight, and a failed send
// retried on a jittered backoff. The server's side is in internal/bus.

// gatedPublisher answers every send only when the test lets it, so a test can
// see how many batches the spool has put on the bus at once.
type gatedPublisher struct {
	mu      sync.Mutex
	started []string // each started send's first group tag, in order
	gate    chan error
}

func newGatedPublisher() *gatedPublisher { return &gatedPublisher{gate: make(chan error)} }

func (p *gatedPublisher) publish(_ string, data []byte, _ string) (ackWait, error) {
	tags, err := batchTags(data)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) error {
		p.mu.Lock()
		p.started = append(p.started, tags[0])
		p.mu.Unlock()
		select {
		case err := <-p.gate:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}, nil
}

func (p *gatedPublisher) sent() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.started...)
}

func waitSent(t *testing.T, p *gatedPublisher, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(p.sent()) < n {
		if time.Now().After(deadline) {
			t.Fatalf("%d sends started, want %d", len(p.sent()), n)
		}
		time.Sleep(time.Millisecond)
	}
}

// TestSpoolKeepsOneBatchInFlight: with three batches queued the spool has put
// only the first on the bus, and sends the second only once the first is
// acked: one in flight is what keeps an outpost's batches landing in order
// across servers and retries.
func TestSpoolKeepsOneBatchInFlight(t *testing.T) {
	t.Parallel()
	pub := newGatedPublisher()
	s := newTelemetrySpool("og.v1.telemetry.edge", "edge", pub.publish)
	for _, tag := range []string{"b1", "b2", "b3"} {
		queueTagged(t, s, tag)
	}
	waitSent(t, pub, 1)
	time.Sleep(100 * time.Millisecond)
	if got := pub.sent(); fmt.Sprint(got) != "[b1]" {
		t.Fatalf("started %v while b1 was unacked, want only [b1]", got)
	}
	for i, want := range []string{"[b1 b2]", "[b1 b2 b3]"} {
		pub.gate <- nil
		waitSent(t, pub, i+2)
		time.Sleep(20 * time.Millisecond)
		if got := pub.sent(); fmt.Sprint(got) != want {
			t.Fatalf("after ack %d the sends started are %v, want %s", i+1, got, want)
		}
	}
	pub.gate <- nil
	waitIdle(t, s)
	if n := s.pending(); n != 0 {
		t.Fatalf("pending %d after every ack", n)
	}
}

// backedOff is a spool on a publisher that fails while down, whose backoff
// and clock the test holds: backoff(n) is n hours, so the wait each failure
// asked for reads off the timer armed for it.
func backedOff(pub *stubPublisher) (*telemetrySpool, *fakeTimers, *fakeClock) {
	s, timers := timedSpool(pub)
	clock := &fakeClock{at: time.Now()}
	s.now = clock.now
	s.backoff = func(attempt int) time.Duration { return time.Duration(attempt) * time.Hour }
	return s, timers, clock
}

type fakeClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.at = c.at.Add(d)
	c.mu.Unlock()
}

// backoffTimers is the retry timers armed (not the flush timer), by the wait
// each asked for.
func backoffTimers(f *fakeTimers) []time.Duration {
	var out []time.Duration
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, t := range f.armed {
		if t.every >= time.Hour {
			out = append(out, t.every)
		}
	}
	return out
}

// TestSpoolBacksOffAFailedSendAndRetriesByItself: a send no server acked is
// not sent again by the next tick, only by its backoff timer, and each failure
// in a row asks for a longer wait; an ack ends the run of failures.
func TestSpoolBacksOffAFailedSendAndRetriesByItself(t *testing.T) {
	t.Parallel()
	pub := &stubPublisher{down: true}
	s, timers, clock := backedOff(pub)
	queueTagged(t, s, "b1")
	waitIdle(t, s)
	if got := pub.attemptCount(); got != 1 {
		t.Fatalf("attempts after the first failure = %d, want 1", got)
	}
	if got := backoffTimers(timers); fmt.Sprint(got) != "[1h0m0s]" {
		t.Fatalf("retry timers %v, want one for the first backoff", got)
	}

	// A tick inside the backoff sends nothing.
	clock.advance(30 * time.Minute)
	tick(t, s)
	if got := pub.attemptCount(); got != 1 {
		t.Fatalf("a tick inside the backoff sent again (%d attempts)", got)
	}

	// The backoff timer's own retry sends, and fails again: a longer wait.
	clock.advance(31 * time.Minute)
	s.retry()
	waitIdle(t, s)
	if got := pub.attemptCount(); got != 2 {
		t.Fatalf("attempts after the backoff ran out = %d, want 2", got)
	}
	if got := backoffTimers(timers); fmt.Sprint(got) != "[1h0m0s 2h0m0s]" {
		t.Fatalf("retry timers %v, want the second wait longer than the first", got)
	}

	// The server comes back: the next retry lands the batch, and the next
	// failure starts from the first backoff again.
	pub.setDown(false)
	clock.advance(3 * time.Hour)
	s.retry()
	waitIdle(t, s)
	if n := s.pending(); n != 0 {
		t.Fatalf("pending %d after the server acked", n)
	}
	pub.setDown(true)
	queueTagged(t, s, "b2")
	waitIdle(t, s)
	if got := backoffTimers(timers); len(got) != 3 || got[2] != time.Hour {
		t.Fatalf("retry timers %v, want the third armed at the first backoff again", got)
	}
}

// TestSpoolDrainWaitsOutABusyServer: a drain at shutdown keeps sending through
// failures, waiting out each backoff, until the server acks or ctx ends.
func TestSpoolDrainWaitsOutABusyServer(t *testing.T) {
	t.Parallel()
	pub := &stubPublisher{down: true}
	s := newTelemetrySpool("og.v1.telemetry.edge", "edge", pub.publish)
	s.backoff = func(int) time.Duration { return 20 * time.Millisecond }
	queueTagged(t, s, "b1")
	waitIdle(t, s)
	go func() {
		time.Sleep(150 * time.Millisecond)
		pub.setDown(false)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.drain(ctx); err != nil {
		t.Fatalf("drain: %v, want it to wait the server out", err)
	}
	if got := pub.tags(); fmt.Sprint(got) != "[b1]" {
		t.Fatalf("stored %v, want [b1] once", got)
	}
}

// TestSpoolDropsABatchAServerRefusedForGood: a server's refusal is not
// retried, and does not hold the batches behind the one it refused.
func TestSpoolDropsABatchAServerRefusedForGood(t *testing.T) {
	t.Parallel()
	pub := newGatedPublisher()
	s := newTelemetrySpool("og.v1.telemetry.edge", "edge", pub.publish)
	queueTagged(t, s, "b1")
	queueTagged(t, s, "b2")
	waitSent(t, pub, 1)
	pub.gate <- fmt.Errorf("telemetry: %w", collection.ErrAckRefused)
	waitSent(t, pub, 2)
	pub.gate <- nil
	waitIdle(t, s)
	if n := s.pending(); n != 0 {
		t.Fatalf("pending %d, want the refused batch dropped and the next acked", n)
	}
	if !s.takeOverflow() {
		t.Fatal("the refusal was not told to the run loop as a drop")
	}
}

// A busy, retry or paused word holds the spool, as a lost reply does: it is not a
// refusal, and the batch stays at the head.
func TestSpoolHoldsABatchAServerAnsweredBusy(t *testing.T) {
	t.Parallel()
	for _, e := range []error{collection.ErrAckBusy, collection.ErrAckRetry, collection.ErrAckPaused, errors.New("nats: timeout")} {
		pub := newGatedPublisher()
		s := newTelemetrySpool("og.v1.telemetry.edge", "edge", pub.publish)
		queueTagged(t, s, "b1")
		waitSent(t, pub, 1)
		pub.gate <- e
		waitIdle(t, s)
		if n := s.pending(); n != 1 {
			t.Fatalf("%v: pending %d, want the batch held", e, n)
		}
	}
}
