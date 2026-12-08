package bus

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// commandsOf is a store whose command queue read fails with err.
type commandsOf struct {
	fakeStore
	err error
}

func (s commandsOf) PendingOutpostCommands(context.Context, string) ([]storage.CommandDelivery, error) {
	return nil, s.err
}

// warnLines is the WARN lines logged, each one carrying facility=command.
func warnLines(t *testing.T, logged string) []string {
	t.Helper()
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(logged), "\n") {
		if strings.Contains(line, "level=WARN") {
			if !strings.Contains(line, "facility=command") {
				t.Errorf("a WARN line without facility=command: %s", line)
			}
			out = append(out, line)
		}
	}
	return out
}

// A command pull whose queue read fails is logged once at WARN with the outpost
// and the error, and the outpost is sent nothing (it re-pulls next tick).
func TestAFailedCommandPullIsLogged(t *testing.T) {
	logged := capture(t, slog.LevelDebug)
	s := &Server{store: commandsOf{err: errors.New("pool exhausted")}}
	calls := 0
	s.answerCommands(context.Background(), "edge-1", collection.ProtocolVersion, func([]byte) error { calls++; return nil })

	if calls != 0 {
		t.Errorf("answered %d times, want no reply", calls)
	}
	lines := warnLines(t, logged.String())
	if len(lines) != 1 || !strings.Contains(lines[0], "outpost=edge-1") || !strings.Contains(lines[0], "pool exhausted") {
		t.Fatalf("logged %q, want one WARN line naming the outpost and the error", logged.String())
	}
}

// A reply the outpost never receives is logged at WARN with the outpost and the
// error.
func TestAnUnsentCommandPullReplyIsLogged(t *testing.T) {
	logged := capture(t, slog.LevelDebug)
	s := &Server{store: commandsOf{}}
	s.answerCommands(context.Background(), "edge-1", collection.ProtocolVersion, func([]byte) error { return errors.New("nats: connection closed") })

	lines := warnLines(t, logged.String())
	if len(lines) != 1 || !strings.Contains(lines[0], "outpost=edge-1") || !strings.Contains(lines[0], "connection closed") {
		t.Fatalf("logged %q, want one WARN line naming the outpost and the error", logged.String())
	}
}

// A status report the server cannot parse is logged at WARN with the outpost
// and the error, never silently dropped.
func TestAnUnparseableCommandStatusIsLogged(t *testing.T) {
	logged := capture(t, slog.LevelDebug)
	s := &Server{store: fakeStore{}}
	s.recordCommandStatus(context.Background(), "edge-1", []byte("{not json"))

	lines := warnLines(t, logged.String())
	if len(lines) != 1 || !strings.Contains(lines[0], "outpost=edge-1") {
		t.Fatalf("logged %q, want one WARN line naming the outpost", logged.String())
	}
}

// A command pull on a protocol the server does not speak is answered with the
// reason, and the queue is not read: a read marks commands dispatched (#3403).
func TestACommandPullOnAnUnknownProtocolIsRefused(t *testing.T) {
	s := &Server{store: commandsOf{err: errors.New("the queue was read")}}
	var got collection.CommandPullReply
	s.answerCommands(context.Background(), "edge-1", 99, func(b []byte) error { return json.Unmarshal(b, &got) })
	if !strings.Contains(got.Refused, "99") || len(got.Commands) != 0 {
		t.Fatalf("reply = %+v, want a refusal naming 99 and no command", got)
	}
}
