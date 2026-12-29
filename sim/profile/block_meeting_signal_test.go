package profile

import (
	"testing"

	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/spec/spectest"
)

func TestAMeetingSignalIsThereWhileAMeetingIsHeld(t *testing.T) {
	b := benchOf(t, `      steps:
        - { use: meeting-signal, with: { path: status.word, present: locked, absent: none } }
`)
	b.turn(spectest.IdleRoom())
	b.want("status.word", "idle") // no calendar: as it was
	b.turn(meeting)
	b.want("status.word", "locked")
	b.turn(calendar.RoomState{HasCalendar: true, Scheduled: true})
	b.want("status.word", "none") // a no-show, or between meetings
}
