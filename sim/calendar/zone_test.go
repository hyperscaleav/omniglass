package calendar

import (
	"strings"
	"testing"
	"time"
)

// A lab runs on its place's clock (#3219): a period at 08:00 in
// America/Denver books at 15:00 UTC in winter (MST, UTC-7) and 14:00 UTC in
// summer (MDT, UTC-6), the zone's own daylight saving, not a fixed offset.
func TestATimetablePeriodReadsInItsZoneThroughDaylightSaving(t *testing.T) {
	k := teachingKnobs()
	k.TimeZone = "America/Denver"
	k.Timetable.Terms = []Term{{Name: "year", First: "01-01", Last: "12-31"}}
	k.Timetable.Breaks = nil
	room := Room{Site: "s", Building: "b", Room: "r"}

	for _, c := range []struct {
		name       string
		day        time.Time
		firstStart time.Time
	}{
		{"winter Monday", time.Date(2027, 1, 11, 0, 0, 0, 0, time.UTC), time.Date(2027, 1, 11, 15, 0, 0, 0, time.UTC)},
		{"summer Monday", time.Date(2027, 7, 12, 0, 0, 0, 0, time.UTC), time.Date(2027, 7, 12, 14, 0, 0, 0, time.UTC)},
	} {
		es := Generate(room, k, 1, c.day, c.day.AddDate(0, 0, 1))
		if len(es) == 0 {
			t.Fatalf("%s: no meetings", c.name)
		}
		got := es[0].Meetings0().SlotStart
		if !got.Equal(c.firstStart) {
			t.Errorf("%s: the 08:00 Denver period books at %s UTC, want %s", c.name, got.UTC().Format("15:04"), c.firstStart.Format("15:04"))
		}
	}

	// The same knobs with no zone read 08:00 as UTC, as a lab always has.
	k.TimeZone = ""
	es := Generate(room, k, 1, time.Date(2027, 1, 11, 0, 0, 0, 0, time.UTC), time.Date(2027, 1, 12, 0, 0, 0, 0, time.UTC))
	if got := es[0].Meetings0().SlotStart; got.Hour() != 8 {
		t.Errorf("no zone: first period at %s UTC, want 08:00", got.Format("15:04"))
	}
}

// Meetings0 is the first meeting payload, for a test.
func (e Entry) Meetings0() Meeting { m, _ := e.AsMeeting(); return m }

// A day is the zone's: a Denver Monday starts at 07:00 UTC, so a window of the
// UTC Monday still holds the Sunday-evening Denver hours and the period that
// opens the Denver Monday at 15:00 UTC lands inside a window starting at 12:00.
func TestAZoneDayIsTheZonesNotUTCs(t *testing.T) {
	k := teachingKnobs()
	k.TimeZone = "America/Denver"
	k.Timetable.Terms = []Term{{Name: "year", First: "01-01", Last: "12-31"}}
	room := Room{Site: "s", Building: "b", Room: "r"}
	// 2027-01-11 is a Monday. 02:00 UTC on Tuesday the 12th is Monday 19:00 in
	// Denver: that Monday's periods all ended by 16:00 local, none after 18:00.
	from := time.Date(2027, 1, 12, 1, 0, 0, 0, time.UTC) // Monday 18:00 Denver
	to := time.Date(2027, 1, 12, 7, 0, 0, 0, time.UTC)   // Monday 24:00 Denver
	for _, e := range Generate(room, k, 1, from, to) {
		t.Errorf("a meeting at %s UTC in Denver's Monday night", e.Start.Format("15:04"))
	}
	// And Tuesday morning Denver (15:00 UTC) the first 75-minute period runs.
	from = time.Date(2027, 1, 12, 15, 0, 0, 0, time.UTC)
	if es := Generate(room, k, 1, from, from.Add(time.Hour)); len(es) == 0 {
		t.Errorf("no meeting in Denver's first Tuesday period (08:00 local, 15:00 UTC)")
	}
}

func TestHoursAreReadOnTheLabsClock(t *testing.T) {
	c := New(1, func(Room) (Knobs, bool) {
		return Knobs{Hours: Hours{Start: 8, End: 18}, TimeZone: "America/Denver"}, true
	})
	h, ok := c.Hours(Room{Site: "s"})
	if !ok {
		t.Fatal("no hours")
	}
	for _, tc := range []struct {
		at   time.Time
		open bool
	}{
		{time.Date(2027, 1, 11, 14, 59, 0, 0, time.UTC), false}, // 07:59 MST
		{time.Date(2027, 1, 11, 15, 0, 0, 0, time.UTC), true},   // 08:00 MST
		{time.Date(2027, 7, 12, 13, 59, 0, 0, time.UTC), false}, // 07:59 MDT
		{time.Date(2027, 7, 12, 14, 0, 0, 0, time.UTC), true},   // 08:00 MDT
		{time.Date(2027, 7, 13, 0, 0, 0, 0, time.UTC), false},   // 18:00 MDT
		{time.Date(2027, 7, 12, 23, 59, 0, 0, time.UTC), true},  // 17:59 MDT
	} {
		if got := h.Open(tc.at); got != tc.open {
			t.Errorf("Open(%s) = %v, want %v", tc.at.Format(time.RFC3339), got, tc.open)
		}
	}
}

func TestAProblemStartsAtItsTimeOnTheLabsClock(t *testing.T) {
	p := ProblemSpec{
		Name: "p", Cadence: "daily", At: "14:00", For: time.Hour, TimeZone: "America/Denver",
		Scope: Scope{Standard: "s", Role: "r"}, Impairment: Impairment{Unplugged: true},
	}
	room := Room{Site: "s"}
	for _, c := range []struct {
		day  time.Time
		want int
	}{
		{time.Date(2027, 1, 11, 0, 0, 0, 0, time.UTC), 21}, // MST
		{time.Date(2027, 7, 12, 0, 0, 0, 0, time.UTC), 20}, // MDT
	} {
		var starts []time.Time
		for _, e := range p.entries(room, 1, c.day, c.day.AddDate(0, 0, 1)) {
			starts = append(starts, e.Start)
		}
		found := false
		for _, s := range starts {
			found = found || (s.UTC().Hour() == c.want && s.UTC().Minute() == 0)
		}
		if !found {
			t.Errorf("14:00 Denver on %s starts at %v UTC, want %02d:00", c.day.Format("2006-01-02"), starts, c.want)
		}
	}
}

func TestAnInvalidZoneIsRefusedByName(t *testing.T) {
	k := teachingKnobs()
	k.TimeZone = "Mars/Olympus"
	err := k.Validate()
	if err == nil || !strings.Contains(err.Error(), "time_zone") || !strings.Contains(err.Error(), "Mars/Olympus") {
		t.Errorf("Validate = %v, want a refusal naming time_zone and the zone", err)
	}
	if es := Generate(Room{}, k, 1, time.Now(), time.Now().Add(24*time.Hour)); len(es) != 0 {
		t.Errorf("an invalid zone drew %d entries", len(es))
	}
	p := ProblemSpec{Name: "p", Cadence: "daily", At: "14:00", For: time.Hour, TimeZone: "Nope/Zone",
		Scope: Scope{Standard: "s", Role: "r"}, Impairment: Impairment{Unplugged: true}}
	if err := p.Validate(); err == nil {
		t.Error("a problem with a bad zone validated")
	}
}
