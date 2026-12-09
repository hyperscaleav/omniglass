package outpost

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
)

// A reply that is not one of the four ack words is no answer from a server
// (a JetStream stream that still captures the subject sends its PubAck to the
// request's inbox ahead of the server's word): the outpost ignores it, does
// not count it toward its attempts, and keeps waiting for a real word or its
// timeout (#3300).

func telemetryResponder(t *testing.T, replies func(m *nats.Msg)) *nats.Conn {
	t.Helper()
	ns, err := server.NewServer(&server.Options{Host: "127.0.0.1", Port: -1, NoLog: true, NoSigs: true})
	if err != nil {
		t.Fatal(err)
	}
	ns.Start()
	t.Cleanup(ns.Shutdown)
	if !ns.ReadyForConnections(10 * time.Second) {
		t.Fatal("nats-server not ready")
	}
	nc, err := nats.Connect(ns.ClientURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nc.Close)
	if _, err := nc.Subscribe("og.v1.telemetry.edge", replies); err != nil {
		t.Fatal(err)
	}
	if err := nc.Flush(); err != nil {
		t.Fatal(err)
	}
	return nc
}

const stubPubAck = `{"stream":"OG_TELEMETRY","seq":7}`

func TestAForeignReplyIsIgnoredAndTheServersWordIsAwaited(t *testing.T) {
	t.Parallel()
	nc := telemetryResponder(t, func(m *nats.Msg) {
		_ = m.Respond([]byte(stubPubAck))
		time.Sleep(50 * time.Millisecond)
		_ = m.Respond([]byte(collection.AckOK))
	})
	wait, err := requestPublish(nc, "")("og.v1.telemetry.edge", []byte("batch"), "b-1")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := wait(ctx); err != nil {
		t.Fatalf("the server's ok after a PubAck read as %v, want nil", err)
	}
}

func TestAForeignReplyAloneIsNoAnswerAndCountsNoAttempt(t *testing.T) {
	t.Parallel()
	var attempts []string
	nc := telemetryResponder(t, func(m *nats.Msg) {
		attempts = append(attempts, m.Header.Get(collection.AttemptHeader))
		_ = m.Respond([]byte(stubPubAck))
	})
	publish := requestPublish(nc, "")
	for range 2 {
		wait, err := publish("og.v1.telemetry.edge", []byte("batch"), "b-2")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		err = wait(ctx)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("a PubAck alone read as %v, want the wait to run to its timeout", err)
		}
	}
	if len(attempts) != 2 || attempts[0] != "1" || attempts[1] != "1" {
		t.Fatalf("attempt headers %v, want 1 then 1: a foreign reply counts no failed landing", attempts)
	}
}

// A server that does not work with this outpost's version answers paused
// (#3403): the batch is held, its release is sent, and however long the pause
// lasts it counts no failed landing, so it is never abandoned.
func TestAPausedAnswerHoldsTheBatchAndCountsNoAttempt(t *testing.T) {
	t.Parallel()
	var attempts, releases []string
	nc := telemetryResponder(t, func(m *nats.Msg) {
		attempts = append(attempts, m.Header.Get(collection.AttemptHeader))
		releases = append(releases, m.Header.Get(collection.ReleaseHeader))
		_ = m.Respond([]byte(collection.AckPaused))
	})
	publish := requestPublish(nc, "v0.1.0")
	for range 3 {
		wait, err := publish("og.v1.telemetry.edge", []byte("batch"), "b-3")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err = wait(ctx)
		cancel()
		if !errors.Is(err, collection.ErrAckPaused) {
			t.Fatalf("paused read as %v, want ErrAckPaused", err)
		}
	}
	if len(attempts) != 3 || attempts[2] != "1" {
		t.Fatalf("attempt headers %v, want 1 each time: a pause counts no failed landing", attempts)
	}
	if releases[0] != "v0.1.0" {
		t.Fatalf("the batch carried release %q, want v0.1.0", releases[0])
	}
}
