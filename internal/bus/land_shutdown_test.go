package bus_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/protobuf/proto"

	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A request that arrives as the server shuts down is either refused or
// counted among the landings the shutdown waits for: counting it and closing
// the intake are one step under one lock, so the wait for landings never
// begins past a landing that is about to be counted (and WaitGroup.Add never
// races Wait). The request is held where its landing is about to be counted
// while Shutdown starts; Shutdown must not return before that landing ends.
func TestARequestArrivingAsTheServerShutsDownIsWaitedFor(t *testing.T) {
	r := newLedgerRig(t)
	var shutDown atomic.Bool
	var landedAfterShutdown atomic.Bool
	store := &hookStore{PG: r.gw, before: func(context.Context, storage.IngestBatch) error {
		if shutDown.Load() {
			landedAfterShutdown.Store(true)
		}
		return nil
	}}
	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, store)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	nc := r.connect(t, srv)
	b, _ := proto.Marshal(r.ledgered(1, 0))

	held, shutdownStarted := make(chan struct{}), make(chan struct{})
	defer bus.SetLandTakeHook(func() {
		select {
		case <-held:
			return
		default:
		}
		close(held)
		<-shutdownStarted
		time.Sleep(3 * time.Second) // Shutdown, unordered with this request, finishes meanwhile
	})()
	m := nats.NewMsg(collection.TelemetrySubject(ledgerOutpost))
	m.Data = b
	m.Header.Set(jetstream.MsgIDHeader, "shutdown-1")
	m.Reply = collection.InboxPrefix(ledgerOutpost) + ".late"
	if err := nc.PublishMsg(m); err != nil {
		t.Fatal(err)
	}
	<-held
	done := make(chan struct{})
	go func() {
		close(shutdownStarted)
		srv.Shutdown()
		shutDown.Store(true)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		t.Fatal("shutdown did not return")
	}
	if landedAfterShutdown.Load() {
		t.Fatal("a landing began after Shutdown had returned: the wait for landings began past it")
	}
}
