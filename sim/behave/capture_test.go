package behave_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/sim/behave"
)

// A capture appliance records the room's recorded meeting while it runs,
// processes it for the recording tail after it ends, and is idle otherwise; a
// room with no calendar keeps what it was doing (#3176).
func TestCaptureStateFollowsTheRecordedMeeting(t *testing.T) {
	for _, tc := range []struct {
		name, hms, want string
	}{
		{"a recorded booked meeting runs", "10:30:00", "recording"},
		{"an unrecorded booked meeting runs", "08:45:00", "idle"},
		{"a recorded one just ended", "10:58:30", "processing"},
		{"the tail is over", "11:09:00", "idle"},
		{"a recorded walk-in", "12:10:00", "recording"},
		{"a no-show records nothing", "13:50:00", "idle"},
		{"between meetings", "09:20:00", "idle"},
	} {
		if got := behave.CaptureState("idle", roomAt(tc.hms), behave.DefaultCapture); got != tc.want {
			t.Errorf("%s (%s): %q, want %q", tc.name, tc.hms, got, tc.want)
		}
	}
	if got := behave.CaptureState("recording", noCalendar, behave.DefaultCapture); got != "recording" {
		t.Errorf("no calendar: %q, want the state it had", got)
	}
}

// The schedule is the room's recorded meetings not yet over, in start order,
// the one recording now included: what the timetable has the appliance record
// for the rest of its day. A meeting the calendar does not record, a no-show
// and one already over are not on it.
func TestCaptureScheduleIsTheRecordedMeetingsAhead(t *testing.T) {
	spans := behave.SpansBetween(pinnedCalendar(), room, day, day.Add(24*time.Hour))
	var recorded []behave.Span
	for _, s := range spans {
		if s.Recorded {
			recorded = append(recorded, s)
			if s.Actual == 0 {
				t.Errorf("the no-show at %s is recorded", time.Unix(s.Start, 0).UTC())
			}
		}
	}
	if len(recorded) < 2 || len(recorded) == len(spans) {
		t.Fatalf("the pinned day records %d of %d meetings, want some but not all", len(recorded), len(spans))
	}
	if got := behave.CaptureSchedule(spans, day); len(got) != len(recorded) {
		t.Errorf("at midnight the schedule holds %d, want every recorded meeting (%d)", len(got), len(recorded))
	}
	now := at("10:30:00")
	got := behave.CaptureSchedule(spans, now)
	if len(got) == 0 || got[0].Start != at("10:03:55").Unix() {
		t.Fatalf("at 10:30 the schedule is %+v, want it to open with the recording running since 10:03:55", got)
	}
	for i, s := range got {
		if !s.Recorded || s.End <= now.Unix() || (i > 0 && s.Start < got[i-1].Start) {
			t.Errorf("entry %d %+v: want recorded, not over, in start order", i, s)
		}
	}
	if late := behave.CaptureSchedule(spans, day.Add(23*time.Hour)); len(late) != 0 {
		t.Errorf("at 23:00 the schedule holds %+v, want none", late)
	}
	if none := behave.CaptureSchedule(nil, now); len(none) != 0 {
		t.Errorf("a room with no calendar schedules %+v", none)
	}
}
