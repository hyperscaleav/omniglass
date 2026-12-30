package collection_test

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/websocket"

	"github.com/hyperscaleav/omniglass/internal/collection"
)

// thenHangUp ignores LOST, answers the next line with says and hangs up.
func thenHangUp(t *testing.T, transport string, says ...string) (string, collection.StagedDialer) {
	t.Helper()
	answer := func(read func() (string, bool), send func(string)) {
		for {
			line, ok := read()
			if !ok {
				return
			}
			if !strings.HasPrefix(line, "LOST") {
				for _, s := range says {
					send(s)
				}
				return
			}
		}
	}
	if transport == "websocket" {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer func() { _ = c.Close() }()
			answer(func() (string, bool) {
				_, b, err := c.ReadMessage()
				return string(b), err == nil
			}, func(s string) { _ = c.WriteMessage(websocket.TextMessage, []byte(s)) })
		}))
		t.Cleanup(srv.Close)
		return wsTarget(srv), nil
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				sc := bufio.NewScanner(c)
				answer(func() (string, bool) {
					ok := sc.Scan()
					return strings.TrimSpace(sc.Text()), ok
				}, func(s string) { _, _ = c.Write([]byte(s + "\r\n")) })
			}()
		}
	}()
	return l.Addr().String(), collection.NewLineSessionDialer()
}

// A held line is read even when the component hangs up behind it (#4253).
func TestAHeldLineSurvivesAHangUp(t *testing.T) {
	t.Parallel()
	for _, transport := range []string{"tcp", "websocket"} {
		t.Run(transport+"/success", func(t *testing.T) {
			t.Parallel()
			for range 3 {
				target, dialer := thenHangUp(t, transport, "OK")
				var c collection.HeldConn
				if dialer == nil {
					c = openWS(t, target, nil, nil)
				} else {
					var err error
					if c, err = dialer.Dial(t.Context(), target, owedTimeout, nil); err != nil {
						t.Fatal(err)
					}
				}
				_, _ = c.Exchange(t.Context(), "LOST", ack, owedTimeout)
				if got, err := c.Exchange(t.Context(), "GET", ack, owedTimeout); err != nil || got != "OK" {
					t.Fatalf("a success then a hang-up = %q, %v", got, err)
				}
				_ = c.Close()
			}
		})
	}
	t.Run("tcp/terminal refusal", func(t *testing.T) {
		t.Parallel()
		target, dialer := thenHangUp(t, "tcp", "-ERR LOCKED account")
		rejects(t, target, dialer)
	})
}

// A terminal line followed by the exchange's own answer still refuses the
// session (#4253).
func TestAHeldTerminalLineBeforeAnAnswerRejects(t *testing.T) {
	t.Parallel()
	t.Run("tcp", func(t *testing.T) {
		t.Parallel()
		target, dialer := thenHangUp(t, "tcp", "-ERR LOCKED late", "OK")
		rejects(t, target, dialer)
	})
	t.Run("udp", func(t *testing.T) {
		t.Parallel()
		send := udpComponent(t, func(lines <-chan string, write func(string)) {
			for line := range lines {
				if !strings.HasPrefix(line, "LOST") {
					write("-ERR LOCKED late")
					write("OK")
				}
			}
		}, lockedOut)
		_, _ = send("LOST")
		_, err := send("SET")
		if _, ok := collection.AsTerminal(err); !ok || !collection.AnswerLost(err) {
			t.Fatalf("exchange = %v, want the terminal refusal, unanswered", err)
		}
	})
}

// rejects loses one line, sends the next, and wants the session refused.
func rejects(t *testing.T, target string, dialer collection.StagedDialer) {
	t.Helper()
	states := make(chan collection.SessionTransition, 16)
	s := collection.StartSession(collection.SessionConfig{
		Target: target, Timeout: owedTimeout, Dialer: dialer, Terminal: lockedOut,
		OnTransition: func(tr collection.SessionTransition) { states <- tr },
	})
	t.Cleanup(s.Close)
	awaitTransition(t, states, collection.SessionUp)
	_, _ = s.Exchange(context.Background(), "LOST", ack, owedTimeout)
	_, err := s.Exchange(context.Background(), "SET", ack, owedTimeout)
	if _, ok := collection.AsTerminal(err); !ok || !collection.AnswerLost(err) {
		t.Fatalf("exchange = %v, want the terminal refusal, unanswered", err)
	}
	awaitTransition(t, states, collection.SessionRejected)
}
