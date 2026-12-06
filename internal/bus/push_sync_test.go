package bus_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The push path lands in the request (#3300): the API's push and webhook routes
// answer after the batch's transaction has committed, through the same landing
// function and pool an outpost's request uses. Real Postgres; the store wrapper
// only holds a landing at a chosen point.

// A push is answered only after its commit: PublishTelemetry does not return
// while the landing is held before its commit, and the batch's rows are stored
// by the time it does.
func TestAPushIsAnsweredOnlyAfterItsCommit(t *testing.T) {
	f := newDeliveryFixture(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	store := &hookStore{PG: f.gw, before: func(ctx context.Context, _ storage.IngestBatch) error {
		once.Do(func() { close(entered) })
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, store)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()

	done := make(chan error, 1)
	go func() { done <- srv.PublishTelemetry(f.ctx, pushBatch("held-push")) }()
	<-entered
	select {
	case err := <-done:
		t.Fatalf("PublishTelemetry returned (%v) while the landing was held before its commit", err)
	case <-time.After(500 * time.Millisecond):
	}
	if _, _, _, l := f.tagged(t, "held-push"); l != 0 {
		t.Fatalf("%d log lines landed while the landing was held", l)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("PublishTelemetry: %v", err)
	}
	f.assertOnce(t, "held-push", 1)
}

// A push tried again under its id (its answer lost after the commit) lands
// once: the receipt keeps the second attempt a no-op, and it is answered all
// the same.
func TestAPushTriedAgainUnderItsIDLandsOnce(t *testing.T) {
	f := newDeliveryFixture(t)
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, f.gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	id := collection.NewBatchID()
	for i := range 3 {
		if err := srv.LandPushAs(f.ctx, pushBatch("again"), id); err != nil {
			t.Fatalf("attempt %d: %v", i+1, err)
		}
	}
	f.assertOnce(t, "again", 1)
}

// A landing that fails is retried under the push's one id, and the push is
// answered once an attempt commits.
func TestAPushWhoseLandingFailsIsRetriedAndLandsOnce(t *testing.T) {
	f := newDeliveryFixture(t)
	var mu sync.Mutex
	calls := 0
	store := &hookStore{PG: f.gw, before: func(context.Context, storage.IngestBatch) error {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if calls <= 2 {
			return errors.New("the database blinked")
		}
		return nil
	}}
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, store)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	if err := srv.PublishTelemetry(f.ctx, pushBatch("blink")); err != nil {
		t.Fatalf("PublishTelemetry: %v", err)
	}
	f.assertOnce(t, "blink", 1)
	mu.Lock()
	defer mu.Unlock()
	if calls != 3 {
		t.Fatalf("landed in %d attempts, want 2 failures and the one that committed", calls)
	}
}

// A landing that keeps failing is an error, and nothing landed: the route
// answers 503 and the pusher still holds the batch.
func TestAPushWhoseLandingKeepsFailingIsAnError(t *testing.T) {
	f := newDeliveryFixture(t)
	store := &hookStore{PG: f.gw, before: func(context.Context, storage.IngestBatch) error {
		return errors.New("the database is away")
	}}
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, store)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	if err := srv.PublishTelemetry(f.ctx, pushBatch("down")); err == nil {
		t.Fatal("PublishTelemetry answered nil with no landing committed")
	}
	if m, _, _, l := f.tagged(t, "down"); m != 0 || l != 0 {
		t.Fatalf("rows landed (metric=%d log=%d) from a push that failed", m, l)
	}
}
