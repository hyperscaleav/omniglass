package driver_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

// A starred key a poll emits is due as often as that poll runs; a key two
// polls emit is due as often as the faster one.
func TestPolledStarIntervals(t *testing.T) {
	s := starSpec()
	s.Polls = append(s.Polls, driver.Poll{
		Name:     "fast",
		Schedule: driver.Schedule{Every: "10s"},
		Request:  driver.Request{Line: "GET FAST"},
		Emits:    []driver.Emit{{Name: "uptime", Extract: driver.Extract{Regex: `^UP (\d+)`}}},
	})
	s.Stars = []string{"uptime", "model-number", "video-input"}
	got := s.PolledStarIntervals()
	if got["uptime"] != 10*time.Second {
		t.Errorf("uptime due every %v, want 10s (the faster poll)", got["uptime"])
	}
	if got["model-number"] != 30*time.Second {
		t.Errorf("model-number due every %v, want 30s (an instanced emit counts by its key)", got["model-number"])
	}
}

// A key only a listener emits is push-only: it has no due time, so it is not
// in the answer and is never missing on its own.
func TestPolledStarIntervalsLeavesPushOnlyOut(t *testing.T) {
	s := starSpec()
	s.Polls = nil
	s.Listeners = []driver.Listener{{Name: "push", Emits: []driver.Emit{{Name: "uptime", Extract: driver.Extract{Regex: `^UP (\d+)`}}}}}
	s.Stars = []string{"uptime"}
	if got := s.PolledStarIntervals(); len(got) != 0 {
		t.Errorf("a push-only star has no due time, got %v", got)
	}
}

// A key that is polled and also pushed is still due by its poll.
func TestPolledStarIntervalsKeepsPolledAndPushed(t *testing.T) {
	s := starSpec()
	s.Listeners = []driver.Listener{{Name: "push", Emits: []driver.Emit{{Name: "uptime", Extract: driver.Extract{Regex: `^UP (\d+)`}}}}}
	s.Stars = []string{"uptime"}
	if got := s.PolledStarIntervals()["uptime"]; got != 30*time.Second {
		t.Errorf("uptime due every %v, want 30s", got)
	}
}
