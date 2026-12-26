package outpost

import (
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

// judgeHeld is the one rule both transports read a held rung by (ADR-4062):
// each case is a refusal at time zero and the checks after it, a second
// apart, and what the rung reads once they have run.
func TestJudgeHeldReadsARefusedRungByItsPings(t *testing.T) {
	t.Parallel()
	since := gateT0
	const (
		hit  = 'y' // a ping answered; any other letter is one missed
		none = '-' // no ping was sent
	)
	for _, tc := range []struct {
		name    string
		adopted bool
		checks  string
		known   bool
		up      bool
		at      int // the second its answer dates from
	}{
		{"the refusal alone", false, "", true, true, 0},
		{"a component there", false, "yyy", true, true, 3},
		{"one missed ping", false, "yn", true, true, 1},
		{"two missed pings", false, "ynn", true, false, 3},
		{"two missed, not in a row", false, "ynyn", true, true, 3},
		{"a check with no ping between two misses", false, "yn-n", true, false, 4},
		{"a component that never answers ping", false, "nnnnn", true, true, 0},
		{"an outpost that cannot ping", false, "-----", true, true, 0},
		{"back after two misses", false, "ynny", true, true, 4},
		{"back, then one miss", false, "ynnyn", true, true, 4},
		{"ping turned off once it is down", false, "ynn--", true, false, 3},
		{"adopted, nothing heard", true, "--", false, false, 0},
		{"adopted, gone the whole time", true, "nnn", false, false, 0},
		{"adopted, then heard", true, "ny", true, true, 2},
		{"adopted, heard, then gone", true, "ynn", true, false, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := heldState{known: true, up: true, at: since}
			if tc.adopted {
				s = heldState{}
			}
			for i, c := range tc.checks {
				s = judgeHeld(since, s, heldPing{ran: c != none, answered: c == hit, at: since.Add(time.Duration(i+1) * time.Second)})
			}
			if s.known != tc.known || s.up != tc.up {
				t.Fatalf("known, up = %v, %v; want %v, %v", s.known, s.up, tc.known, tc.up)
			}
			if want := since.Add(time.Duration(tc.at) * time.Second); s.known && !s.at.Equal(want) {
				t.Fatalf("the answer dates from %s, want %s", s.at, want)
			}
		})
	}
}

// A ping two endpoints share counts once for each, and one sent before the
// refusal says nothing about the time since.
func TestJudgeHeldHearsEachPingOnceAndNoneFromBeforeTheRefusal(t *testing.T) {
	t.Parallel()
	since := gateT0
	at := func(sec int) time.Time { return since.Add(time.Duration(sec) * time.Second) }
	s := judgeHeld(since, heldState{known: true, up: true, at: since}, heldPing{ran: true, answered: true, at: at(-1)})
	if s.answered {
		t.Fatal("a ping from before the refusal counted as answered since")
	}
	s = judgeHeld(since, s, heldPing{ran: true, answered: true, at: at(1)})
	for range 3 {
		s = judgeHeld(since, s, heldPing{ran: true, at: at(2)})
	}
	if !s.up || s.misses != 1 {
		t.Fatalf("one ping heard three times = %+v, want one miss, still up", s)
	}
}

// The reason says the ping stopped, and since when, only while it reads down.
func TestAHeldReasonSaysThePingStopped(t *testing.T) {
	t.Parallel()
	gt := gate{since: gateT0, class: driver.ClassAuth, probe: heldState{known: true, up: true, at: gateT0}}
	if why := heldWhy(gt); strings.Contains(why, "ping") {
		t.Fatalf("a live refusal's reason = %q", why)
	}
	gt.probe.up, gt.probe.firstMiss = false, gateT0.Add(time.Minute)
	want := "held: auth since " + gateT0.UTC().Format(time.RFC3339) + ", and ping stopped answering at " + gateT0.Add(time.Minute).UTC().Format(time.RFC3339)
	if why := heldWhy(gt); why != want {
		t.Fatalf("reason = %q, want %q", why, want)
	}
}
