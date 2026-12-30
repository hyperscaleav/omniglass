package calendar

import (
	"testing"
	"time"
)

var handRoom = Room{Site: "hq", Building: "tower", Room: "r1"}

// handCal is a room that books every hour of the day, so a meeting of the
// calendar's own always runs around noon.
func handCal() *Calendar {
	k := Knobs{BookingRate: 1, SlotMix: map[int]float64{60: 1}, Attendance: Range{Min: 4, Max: 4}, Hours: Hours{Start: 8, End: 18}}
	return New(7, func(r Room) (Knobs, bool) { return k, r == handRoom })
}

func holding(c *Calendar, hs ...HandMeeting) *Calendar {
	return c.WithHandMeetings(func(r Room) []HandMeeting {
		if r == handRoom {
			return hs
		}
		return nil
	})
}

// A meeting started by hand outside the calendar's hours is acted out as one of
// its own would be: people in the room, a call, and nothing once it ends but the
// cooldown every meeting has.
func TestAHandMeetingFillsAnEmptyRoom(t *testing.T) {
	at := time.Date(2026, 11, 3, 20, 0, 0, 0, time.UTC)
	c := holding(handCal(), HandMeeting{Origin: OriginWalkIn, Attendees: 5, Start: at, End: at.Add(30 * time.Minute)})
	if s := c.StateAt(handRoom, at.Add(-time.Second)); s.InUse {
		t.Errorf("in use before it starts: %+v", s)
	}
	s := c.StateAt(handRoom, at.Add(time.Minute))
	if !s.CallActive || s.Attendees != 5 || !s.InUse {
		t.Errorf("state = %+v, want a call of 5", s)
	}
	if m, _ := s.Meeting.AsMeeting(); m.Origin != OriginWalkIn || m.Organizer != "" || m.Expected != 0 {
		t.Errorf("meeting = %+v, want a walk-in nobody booked", m)
	}
	if s := c.StateAt(handRoom, at.Add(40*time.Minute)); s.InUse || s.Attendees != 0 {
		t.Errorf("still in use after it ended: %+v", s)
	}
	if other := c.StateAt(Room{Site: "hq", Building: "tower", Room: "r2"}, at.Add(time.Minute)); other.CallActive {
		t.Error("another room acts it out")
	}
}

// A booked one has somebody who booked it, the same whoever asks.
func TestAHandBookedMeetingHasAnOrganizer(t *testing.T) {
	at := time.Date(2026, 11, 3, 20, 0, 0, 0, time.UTC)
	h := HandMeeting{Origin: OriginBooked, Attendees: 3, Start: at, End: at.Add(time.Hour)}
	a, _ := holding(handCal(), h).StateAt(handRoom, at).Meeting.AsMeeting()
	b, _ := holding(handCal(), h).StateAt(handRoom, at.Add(time.Minute)).Meeting.AsMeeting()
	if a.Organizer == "" || a != b || a.Expected != 3 || !a.SlotStart.Equal(at) {
		t.Errorf("meeting = %+v then %+v", a, b)
	}
}

// A room holds one meeting at a time: the calendar's own ends when one is
// started by hand, those that would begin during it are not held, and none comes
// back when it is over.
func TestAHandMeetingTakesTheRoom(t *testing.T) {
	noon := time.Date(2026, 11, 3, 12, 30, 0, 0, time.UTC)
	day := noon.Truncate(24 * time.Hour)
	base := handCal()
	if !base.StateAt(handRoom, noon).CallActive {
		t.Fatal("no meeting of the calendar's own at noon; the test proves nothing")
	}
	h := HandMeeting{Origin: OriginWalkIn, Attendees: 9, Start: noon, End: noon.Add(50 * time.Minute)}
	c := holding(base, h)
	es := c.Entries(handRoom, day, day.Add(24*time.Hour), MeetingKinds)
	for i, e := range es {
		if i > 0 && e.Start.Before(es[i-1].End) {
			t.Errorf("%v starts before %v ends", e.Start, es[i-1].End)
		}
		if e.Start.After(h.Start) && e.Start.Before(h.End) {
			t.Errorf("a meeting begins during it, at %v", e.Start)
		}
	}
	if s := c.StateAt(handRoom, noon); s.Attendees != 9 {
		t.Errorf("attendees = %d, want 9", s.Attendees)
	}
	if s := c.StateAt(handRoom, h.End.Add(time.Second)); s.CallActive {
		t.Errorf("the meeting it displaced came back: %+v", s.Meeting)
	}
	if !c.StateAt(handRoom, noon.Add(3*time.Hour)).CallActive {
		t.Error("the rest of the day is not held")
	}
}

// Ending the calendar's own meeting is a hand meeting of no length: it cuts the
// one running and holds nothing.
func TestAMeetingOfNoLengthEndsTheOneRunning(t *testing.T) {
	noon := time.Date(2026, 11, 3, 12, 30, 0, 0, time.UTC)
	c := holding(handCal(), HandMeeting{Start: noon, End: noon})
	if s := c.StateAt(handRoom, noon); s.CallActive || s.Attendees != 0 {
		t.Errorf("still running: %+v", s)
	}
	was, ok := c.Prev(handRoom, noon, MeetingKinds)
	m, _ := was.AsMeeting()
	if !ok || !was.End.Equal(noon) || m.Outcome != OutcomeEndedEarly || m.SlotEnd.After(noon) {
		t.Errorf("the meeting it ended reads %v %+v", was.End, m)
	}
	// A narrow window that opens after the cut does not bring it back.
	if es := c.Entries(handRoom, noon.Add(time.Second), noon.Add(2*time.Second), MeetingKinds); len(es) != 0 {
		t.Errorf("a window after the cut holds %d meetings", len(es))
	}
}

// A calendar with no hand meetings gives what it always did.
func TestNoHandMeetingChangesNothing(t *testing.T) {
	day := time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC)
	want := handCal().Entries(handRoom, day, day.Add(24*time.Hour), MeetingKinds)
	got := holding(handCal()).Entries(handRoom, day, day.Add(24*time.Hour), MeetingKinds)
	if len(want) == 0 || len(got) != len(want) {
		t.Fatalf("%d entries, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("entry %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}
