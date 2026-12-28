package profile

import (
	"testing"

	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/spec/spectest"
)

func TestAPeopleCountIsWhoCameOrWhoIsInTheCall(t *testing.T) {
	b := benchOf(t, `      steps:
        - { use: people-count, with: { count: status.n, active: status.on, participants: status.m } }
`)
	seen := map[int]bool{}
	for range 200 {
		b.turn(meeting)
		seen[spec.Int(b, "status.n")] = true
	}
	if len(seen) != 2 || !seen[4] || !seen[3] {
		t.Errorf("a meeting of 4 counted as %v, want 4 and now and then 3", seen)
	}
	b.turn(calendar.RoomState{HasCalendar: true})
	b.want("status.n", int64(0))
	// With no calendar it counts the call, and nobody once it is over.
	_ = b.Write("status.m", 6)
	_ = b.Write("status.on", true)
	b.turn(spectest.IdleRoom())
	b.want("status.n", int64(6))
	_ = b.Write("status.on", false)
	b.turn(spectest.IdleRoom())
	b.want("status.n", int64(0))
}
