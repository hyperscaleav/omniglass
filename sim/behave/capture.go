package behave

import (
	"time"

	"github.com/hyperscaleav/omniglass/sim/calendar"
)

// CaptureParams name what a lecture-capture appliance reports it is doing.
type CaptureParams struct{ Idle, Recording, Processing string }

// DefaultCapture is the Shinra Capture C2's (#3176).
var DefaultCapture = CaptureParams{Idle: "idle", Recording: "recording", Processing: "processing"}

// CaptureState is what a capture appliance in a room is doing: recording while
// the room's running meeting is recorded, processing it for the recording tail
// after it ends, idle otherwise. Recording wins over processing, so a recorded
// meeting that follows another back to back reads as recording. A room with no
// calendar keeps what it was doing.
func CaptureState(prev string, room calendar.RoomState, p CaptureParams) string {
	switch {
	case !room.HasCalendar:
		return prev
	case recorded(room):
		return p.Recording
	case room.RecordingPending:
		return p.Processing
	}
	return p.Idle
}

// CaptureSchedule is the schedule a capture appliance follows at now: the
// recorded meetings of spans not yet over, in the order given (SpansBetween's
// start order), the one recording now included. A room with no calendar has
// no spans and so schedules nothing.
func CaptureSchedule(spans []Span, now time.Time) []Span {
	var out []Span
	for _, s := range spans {
		if s.Recorded && s.End > now.Unix() {
			out = append(out, s)
		}
	}
	return out
}
