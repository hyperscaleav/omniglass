package collection_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/driver"
)

// cancelledNotSent cancels a command before it can be written (#4494): it must
// read as not sent, the component must never get it, and the next exchange
// must work on the same connection.
func cancelledNotSent(t *testing.T, ex exchange, heard <-chan string, ctx context.Context, shape *driver.Reply) {
	t.Helper()
	_, err := ex(ctx, "REBOOT", shape)
	if err == nil || collection.AnswerLost(err) {
		t.Fatalf("cancelled before the write: err = %v, lost = %t, want a failure that was never sent", err, collection.AnswerLost(err))
	}
	if got, err := ex(t.Context(), "PING", ack); err != nil || got != "OK PING" {
		t.Fatalf("next exchange = %q, %v", got, err)
	}
	if first := <-heard; first != "PING" {
		t.Fatalf("the component got %q first, want the cancelled command never written", first)
	}
}

func recordingScript(heard chan<- string) component {
	return func(lines <-chan string, send func(string)) {
		for l := range lines {
			heard <- l
			send("OK " + l)
		}
	}
}

func recordingWebSocket(t *testing.T, heard chan<- string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = ws.Close() }()
		for {
			_, data, err := ws.ReadMessage()
			if err != nil {
				return
			}
			heard <- string(data)
			_ = ws.WriteMessage(websocket.TextMessage, []byte("OK "+string(data)))
		}
	}))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://")
}

// TestACommandCancelledBeforeItIsWrittenIsNotSent (#4494): every carrier that
// an outpost's stop can cut off before the write.
func TestACommandCancelledBeforeItIsWrittenIsNotSent(t *testing.T) {
	t.Parallel()
	done, cancel := context.WithCancel(context.Background())
	cancel()
	shapes := map[string]*driver.Reply{"set reply": ack, "any reply": nil}
	for name, shape := range shapes {
		t.Run("line, "+name, func(t *testing.T) {
			t.Parallel()
			heard := make(chan string, 4)
			ex := held(t, collection.NewLineSessionDialer(), lineComponent(t, recordingScript(heard)))
			cancelledNotSent(t, ex, heard, done, shape)
		})
		t.Run("websocket, "+name, func(t *testing.T) {
			t.Parallel()
			heard := make(chan string, 4)
			c := openWS(t, recordingWebSocket(t, heard), &collection.HTTPStreamAuth{Request: driver.Request{Path: "/"}}, nil)
			t.Cleanup(func() { _ = c.Close() })
			cancelledNotSent(t, func(ctx context.Context, line string, r *driver.Reply) (string, error) {
				return c.Exchange(ctx, line, r, time.Second)
			}, heard, done, shape)
		})
		// The first line on a connection waits out the banner window, so a
		// stop can land while the reader holds the command unwritten.
		t.Run("line, cancelled while waiting to write, "+name, func(t *testing.T) {
			t.Parallel()
			heard := make(chan string, 4)
			c, err := collection.NewLineSessionDialer().Dial(t.Context(), lineComponent(t, recordingScript(heard)), 4*time.Second, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = c.Close() })
			ctx, stop := context.WithCancel(t.Context())
			time.AfterFunc(20*time.Millisecond, stop)
			cancelledNotSent(t, func(ctx context.Context, line string, r *driver.Reply) (string, error) {
				return c.Exchange(ctx, line, r, 4*time.Second)
			}, heard, ctx, shape)
		})
	}
	t.Run("udp", func(t *testing.T) {
		t.Parallel()
		pc, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = pc.Close() })
		sock, err := collection.ListenDatagram(collection.DatagramConfig{Target: pc.LocalAddr().String()})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = sock.Close() })
		_, err = sock.Exchange(done, "REBOOT", ack, time.Second, 0)
		if err == nil || collection.AnswerLost(err) {
			t.Fatalf("udp cancelled before the send: %v, lost = %t", err, collection.AnswerLost(err))
		}
		_ = pc.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		if n, _, err := pc.ReadFrom(make([]byte, 64)); err == nil {
			t.Fatalf("udp got %d bytes of a cancelled command", n)
		}
	})
}
