package outpost

import (
	"bytes"
	"github.com/hyperscaleav/omniglass/internal/outpost/identity/identitytest"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/bus"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// A bus that comes back under another CA is refused, and the outpost's log says
// once what brings it back.
func TestARunningOutpostSaysWhenTheCAWasReplaced(t *testing.T) {
	// Serial: it swaps the process's default logger and shortens the reconnect wait.
	f := newSpoolFixture(t)
	other, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, f.gw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(other.Shutdown)
	wait := reconnectWait
	reconnectWait = 20 * time.Millisecond
	defer func() { reconnectWait = wait }()
	log, prior := &syncBuffer{}, slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(log, nil)))
	defer slog.SetDefault(prior)

	relay := newBusRelay(t, f.srv.ClientURL())
	nc, err := connectBus(Credentials{NatsURL: relay.url(), Username: "edge-1", CACert: f.srv.CACert(),
		Identity: identitytest.Identity(t, f.srv.ClientURL(), f.srv.CACert(), "edge-1", "token-1")}, "edge-1")
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	relay.setDown(true)
	relay.mu.Lock()
	relay.upstream = strings.TrimPrefix(other.ClientURL(), "tls://")
	relay.mu.Unlock()
	relay.setDown(false)

	const advice = "enroll the outpost again"
	for end := time.Now().Add(20 * time.Second); !strings.Contains(log.String(), advice); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the outpost never said why it cannot connect")
		}
	}
	time.Sleep(time.Second) // several more attempts
	if n := strings.Count(log.String(), advice); n != 1 {
		t.Errorf("said %d times, want once", n)
	}
	if nc.IsConnected() {
		t.Error("the outpost joined a bus under another CA")
	}
}
