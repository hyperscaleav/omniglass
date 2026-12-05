package calendar

import "time"

// Span is the hours as a half-open span of whole hours of the lab's clock, the whole day
// (0 to 24) when none are declared.
func (h Hours) Span() (start, end int) {
	s, e := h.bounds()
	return int(s / time.Hour), int(e / time.Hour)
}

// Open says whether t falls inside the hours of its day on the lab's clock.
func (h Hours) Open(t time.Time) bool {
	s, e := h.bounds()
	loc := h.zone
	if loc == nil {
		loc = time.UTC
	}
	t = t.In(loc)
	since := time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute +
		time.Duration(t.Second())*time.Second + time.Duration(t.Nanosecond())
	return since >= s && since < e
}

// Hours is the hours the room's knobs declare, and false for a room with no
// knobs (or no calendar). A component that follows the building's day, not a
// meeting, reads it.
func (c *Calendar) Hours(room Room) (Hours, bool) {
	if c == nil || c.knobs == nil {
		return Hours{}, false
	}
	k, ok := c.knobs(room)
	h := k.Hours
	if k.TimeZone != "" {
		h.zone = zoneOf(k.TimeZone)
	}
	return h, ok
}
