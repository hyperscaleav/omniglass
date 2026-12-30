package calendar

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"time"
)

// HandMeeting is a meeting a person started in a simulated room (#4301). It is
// an input to the calendar, as the seed and the knobs are: whoever is handed the
// same ones computes the same calendar. One of no length holds nobody and only
// ends the meeting running at its start.
type HandMeeting struct {
	Origin    Origin
	Attendees int
	Start     time.Time
	End       time.Time
}

// WithHandMeetings is the calendar with the meetings people started, by room. A
// room holds one meeting at a time, so one started by hand takes the room: the
// calendar's own that was running ends as it starts, and those that would begin
// during it are not held.
func (c *Calendar) WithHandMeetings(byRoom func(Room) []HandMeeting) *Calendar {
	if c == nil {
		return nil
	}
	next := *c
	next.hand = byRoom
	return &next
}

// withHand is the generated meetings with the room's hand meetings laid over
// them, those overlapping [from, to). Pure.
func withHand(generated []Entry, hands []HandMeeting, room Room, k Knobs, seed int64, from, to time.Time) []Entry {
	overlaps := func(e Entry) bool { return e.End.After(from) && e.Start.Before(to) }
	var out []Entry
	for _, e := range generated {
		if e, held := cutBy(e, hands); held && overlaps(e) {
			out = append(out, e)
		}
	}
	for _, h := range hands {
		if !h.End.After(h.Start) {
			continue
		}
		m := Meeting{Origin: h.Origin, Actual: h.Attendees, Outcome: OutcomeHeld, SlotStart: h.Start, SlotEnd: h.End}
		if h.Origin == OriginBooked {
			m.Expected = h.Attendees
			m.Organizer = organizers[organizerDraw(seed, room, h.Start)]
		}
		m.Recorded = recordedDraw(seed, room, h.Start) < k.RecordingRate
		if e := MeetingEntry(h.Start, h.End, room, m); overlaps(e) {
			out = append(out, e)
		}
	}
	return out
}

// cutBy is a generated meeting as the hand meetings leave it: ended where one
// starts during it, and not held at all when it would begin during one.
func cutBy(e Entry, hands []HandMeeting) (Entry, bool) {
	for _, h := range hands {
		if !e.Start.Before(h.Start) && (e.Start.Before(h.End) || e.Start.Equal(h.Start)) {
			return e, false
		}
		if e.Start.Before(h.Start) && h.Start.Before(e.End) {
			m, _ := e.AsMeeting()
			if m.Outcome != OutcomeNoShow {
				m.Outcome = OutcomeEndedEarly
			}
			// The room is given up with the meeting, so its slot ends there too.
			if m.SlotEnd.After(h.Start) {
				m.SlotEnd = h.Start
			}
			if m.SlotStart.After(m.SlotEnd) {
				m.SlotStart = m.SlotEnd
			}
			e.End, e.payload = h.Start, m
		}
	}
	return e, true
}

// organizerDraw picks who booked a meeting started by hand, from the seed, the
// room and its start, so every process names the same person.
func organizerDraw(seed int64, room Room, start time.Time) int {
	sum := sha256.Sum256([]byte(fmt.Sprintf("organizer|%d|%s|%d", seed, room.Key(), start.Unix())))
	return int(binary.BigEndian.Uint64(sum[:8]) % uint64(len(organizers)))
}
