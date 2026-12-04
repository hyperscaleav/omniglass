package calendar

import (
	"strings"
	"testing"
	"time"
)

// semester is a teaching timetable as a university declares one (#3052):
// 50-minute periods Monday, Wednesday and Friday, 75-minute ones Tuesday and
// Thursday, passing time between them, a fall and a spring term and a break.
func semester() *Timetable {
	return &Timetable{
		Blocks: []PeriodBlock{
			{Days: []string{"monday", "wednesday", "friday"}, First: "08:00", Minutes: 50, Passing: 10, Periods: 9},
			{Days: []string{"tuesday", "thursday"}, First: "08:00", Minutes: 75, Passing: 15, Periods: 6},
		},
		Terms: []Term{
			{Name: "fall", First: "08-24", Last: "12-11"},
			{Name: "spring", First: "01-19", Last: "05-07"},
		},
		Breaks: []Break{{Name: "fall-break", From: "11-23", To: "11-27"}},
	}
}

func teachingKnobs() Knobs {
	return Knobs{BookingRate: 1, NoShowRate: 0, Attendance: Range{Min: 20, Max: 40}, Hours: Hours{Start: 8, End: 18}, Timetable: semester()}
}

func TestATimetableHoldsItsPeriodsOnTheClassHourGrid(t *testing.T) {
	tt := semester()
	mon := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC) // a Monday in the fall term
	ps := tt.Periods(mon)
	if len(ps) != 9 {
		t.Fatalf("a Monday holds %d periods, want 9", len(ps))
	}
	for i, p := range ps {
		want := mon.Add(8*time.Hour + time.Duration(i)*time.Hour)
		if !p.Start.Equal(want) || p.End.Sub(p.Start) != 50*time.Minute {
			t.Errorf("Monday period %d is %s to %s, want 50 minutes from %s", i+1, p.Start, p.End, want)
		}
	}
	tue := mon.AddDate(0, 0, 1)
	ps = tt.Periods(tue)
	if len(ps) != 6 {
		t.Fatalf("a Tuesday holds %d periods, want 6", len(ps))
	}
	for i, p := range ps {
		want := tue.Add(8*time.Hour + time.Duration(i)*90*time.Minute)
		if !p.Start.Equal(want) || p.End.Sub(p.Start) != 75*time.Minute {
			t.Errorf("Tuesday period %d is %s to %s, want 75 minutes from %s", i+1, p.Start, p.End, want)
		}
	}
	if ps := tt.Periods(mon.AddDate(0, 0, 5)); len(ps) != 0 {
		t.Errorf("a Saturday holds %d periods, want none", len(ps))
	}
}

func TestATimetableTeachesInTermAndGoesQuietBetweenTerms(t *testing.T) {
	tt := semester()
	for _, c := range []struct {
		day  string
		want bool
	}{
		{"2026-08-24", true},  // the first day of classes, a Monday
		{"2026-08-21", false}, // the Friday before
		{"2026-12-11", true},  // the last day of classes
		{"2026-12-14", false}, // a Monday between terms
		{"2027-01-04", false}, // a Monday between terms
		{"2027-01-19", true},  // the spring term's first day, a Tuesday
		{"2026-11-24", false}, // a Tuesday in the break
		{"2026-11-30", true},  // the Monday after the break
		{"2026-12-05", false}, // a Saturday in term
		{"2027-06-14", false}, // a Monday in the summer
	} {
		d, _ := time.Parse("2006-01-02", c.day)
		if got := tt.InSession(d); got != c.want {
			t.Errorf("%s in session = %v, want %v", c.day, got, c.want)
		}
	}
}

// A timetabled room books by period and holds nothing on a day out of
// session, walk-ins included; in session every meeting sits on a period.
func TestATimetabledRoomBooksByPeriodAndIsQuietOutOfSession(t *testing.T) {
	k := teachingKnobs()
	k.WalkInRate = 0.5
	mon := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	got := Generate(roomA, k, 7, mon, mon.Add(24*time.Hour))
	booked := 0
	for _, e := range got {
		m, _ := e.AsMeeting()
		if m.Origin != OriginBooked {
			continue
		}
		booked++
		if m.SlotEnd.Sub(m.SlotStart) != 50*time.Minute || m.SlotStart.Sub(mon.Add(8*time.Hour))%time.Hour != 0 {
			t.Errorf("a Monday booking runs %s to %s, off the 50-minute grid", m.SlotStart, m.SlotEnd)
		}
	}
	if booked != 9 {
		t.Errorf("at a booking rate of 1 a Monday books %d periods, want all 9", booked)
	}
	for _, day := range []string{"2026-12-14", "2026-11-25", "2026-12-12"} {
		d, _ := time.Parse("2006-01-02", day)
		if got := Generate(roomA, k, 7, d, d.Add(24*time.Hour)); len(got) != 0 {
			t.Errorf("%s, out of session, holds %d entries", day, len(got))
		}
	}
}

// A room with no timetable books exactly as it did before the timetable
// existed: the knobs' slots, every day.
func TestARoomWithNoTimetableBooksItsSlotsEveryDay(t *testing.T) {
	sat := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	if got := Generate(roomA, knobs(), 42, sat, sat.Add(24*time.Hour)); len(got) == 0 {
		t.Fatal("a corporate room on a Saturday holds nothing")
	}
}

func TestValidateChecksTheTimetable(t *testing.T) {
	cases := map[string]func(*Knobs){
		"timetable.blocks[0].days":    func(k *Knobs) { k.Timetable.Blocks[0].Days = []string{"funday"} },
		"timetable.blocks[0].first":   func(k *Knobs) { k.Timetable.Blocks[0].First = "8am" },
		"timetable.blocks[0].minutes": func(k *Knobs) { k.Timetable.Blocks[0].Minutes = 0 },
		"timetable.blocks[0].passing": func(k *Knobs) { k.Timetable.Blocks[0].Passing = -5 },
		"timetable.blocks[0].periods": func(k *Knobs) { k.Timetable.Blocks[0].Periods = 0 },
		"timetable.blocks[1].days":    func(k *Knobs) { k.Timetable.Blocks[1].Days = []string{"monday"} },
		"timetable.blocks[0] hours":   func(k *Knobs) { k.Timetable.Blocks[0].Periods = 12 },
		"timetable.terms[0].first":    func(k *Knobs) { k.Timetable.Terms[0].First = "13-01" },
		"timetable.terms[0] ":         func(k *Knobs) { k.Timetable.Terms[0].First, k.Timetable.Terms[0].Last = "12-11", "08-24" },
		"timetable.terms ":            func(k *Knobs) { k.Timetable.Terms = nil },
		"timetable.breaks[0].to":      func(k *Knobs) { k.Timetable.Breaks[0].To = "11-31" },
		"timetable.blocks ":           func(k *Knobs) { k.Timetable.Blocks = nil },
		"slot_mix":                    func(k *Knobs) { k.SlotMix = map[int]float64{60: 1} },
	}
	for want, mut := range cases {
		k := teachingKnobs()
		mut(&k)
		err := k.Validate()
		if err == nil {
			t.Errorf("%s: an invalid timetable accepted", want)
			continue
		}
		if field := strings.Fields(want)[0]; !strings.Contains(err.Error(), field) {
			t.Errorf("%s: error %q does not name %s", want, err, field)
		}
	}
	if err := teachingKnobs().Validate(); err != nil {
		t.Fatalf("a valid timetable refused: %v", err)
	}
}
