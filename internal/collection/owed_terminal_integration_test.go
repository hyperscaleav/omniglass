package collection_test

import (
	"context"
	"net"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/driver"
)

func lockedOut(line string) (string, bool) {
	if strings.HasPrefix(line, "-ERR LOCKED") {
		return driver.ClassAuth, true
	}
	return "", false
}

// lockingOut ignores LOST and refuses everything else with a terminal line.
func lockingOut(lines <-chan string, send func(string)) {
	for line := range lines {
		if !strings.HasPrefix(line, "LOST") {
			send("-ERR LOCKED account")
		}
	}
}

// A terminal refusal rejects the session and is the component's answer. One
// that may belong to an earlier line still rejects it, but says nothing about
// whether this command ran (#4253).
func TestATerminalRefusalRejectsTheSession(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		before []string
		lost   bool
	}{
		"certain":           {nil, false},
		"after a lost line": {[]string{"LOST"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			states := make(chan collection.SessionTransition, 16)
			s := collection.StartSession(collection.SessionConfig{
				Target: lineComponent(t, lockingOut), Timeout: owedTimeout,
				Dialer: collection.NewLineSessionDialer(), Terminal: lockedOut,
				OnTransition: func(tr collection.SessionTransition) { states <- tr },
			})
			t.Cleanup(s.Close)
			awaitTransition(t, states, collection.SessionUp)
			for _, line := range c.before {
				_, _ = s.Exchange(context.Background(), line, ack, owedTimeout)
			}
			_, err := s.Exchange(context.Background(), "SET", ack, owedTimeout)
			if _, ok := collection.AsTerminal(err); !ok || collection.AnswerLost(err) != c.lost {
				t.Fatalf("exchange = %v (lost %v), want the terminal refusal, lost %v", err, collection.AnswerLost(err), c.lost)
			}
			awaitTransition(t, states, collection.SessionRejected)
		})
	}
	// udp has no session: the error alone carries both.
	t.Run("udp after a lost line", func(t *testing.T) {
		t.Parallel()
		exchangeOver := udpComponent(t, lockingOut, lockedOut)
		_, _ = exchangeOver("LOST")
		if _, err := exchangeOver("SET"); err == nil || !collection.AnswerLost(err) {
			t.Fatalf("exchange = %v, want unanswered", err)
		} else if _, ok := collection.AsTerminal(err); !ok {
			t.Fatalf("exchange = %v, want the terminal refusal", err)
		}
	})
}

func udpComponent(t *testing.T, script component, terminal collection.Classifier) func(string) (collection.DatagramAnswer, error) {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	go func() {
		lines := make(chan string, 16)
		var from net.Addr
		started := false
		buf := make([]byte, 1024)
		for {
			n, a, err := pc.ReadFrom(buf)
			if err != nil {
				close(lines)
				return
			}
			if !started {
				from, started = a, true
				go script(lines, func(s string) { _, _ = pc.WriteTo([]byte(s), from) })
			}
			lines <- strings.TrimSpace(string(buf[:n]))
		}
	}()
	c, err := collection.ListenDatagram(collection.DatagramConfig{Target: pc.LocalAddr().String(), Terminal: terminal})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return func(line string) (collection.DatagramAnswer, error) {
		return c.Exchange(t.Context(), line, ack, owedTimeout, 0)
	}
}
