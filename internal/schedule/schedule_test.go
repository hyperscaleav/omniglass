package schedule

import (
	"strings"
	"testing"
	"time"
)

func utc(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse("2006-01-02 15:04", s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func in(t *testing.T, zone, s string) time.Time {
	t.Helper()
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal(err)
	}
	v, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func hours(from, to string) []Span { return []Span{{From: from, To: to}} }

// weekdays opens Monday to Friday over the same hours.
func weekdays(spans ...Span) Week {
	return Week{Monday: spans, Tuesday: spans, Wednesday: spans, Thursday: spans, Friday: spans}
}

func mustCompile(t *testing.T, d Definition) *Compiled {
	t.Helper()
	s, err := Compile(d)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	return s
}

func TestTimeWithin(t *testing.T) {
	const den = "America/Denver"
	office := Definition{TimeZone: den, Weekly: weekdays(Span{"07:00", "18:00"})}
	withDates := office
	withDates.Dates = []DateHours{
		{Date: "2026-12-25", Hours: nil},                     // closed
		{Date: "2026-12-31", Hours: hours("07:00", "23:00")}, // open late
		{Date: "2026-12-26", Hours: hours("10:00", "14:00")}, // a Saturday that opens
		{Date: "2027-01-01", Hours: []Span{{"08:00", "09:00"}, {"13:00", "15:00"}}},
	}
	always := Definition{TimeZone: "UTC", Weekly: Week{
		Monday: hours("00:00", "24:00"), Tuesday: hours("00:00", "24:00"), Wednesday: hours("00:00", "24:00"),
		Thursday: hours("00:00", "24:00"), Friday: hours("00:00", "24:00"), Saturday: hours("00:00", "24:00"), Sunday: hours("00:00", "24:00"),
	}}
	cases := []struct {
		name     string
		def      Definition
		from, to time.Time
		want     time.Duration
	}{
		{"one open weekday", office, in(t, den, "2026-12-14 00:00"), in(t, den, "2026-12-15 00:00"), 11 * time.Hour},
		{"a week of five weekdays", office, in(t, den, "2026-12-14 00:00"), in(t, den, "2026-12-21 00:00"), 55 * time.Hour},
		{"a weekend is closed", office, in(t, den, "2026-12-19 00:00"), in(t, den, "2026-12-21 00:00"), 0},
		{"a range inside one open span", office, in(t, den, "2026-12-14 09:00"), in(t, den, "2026-12-14 10:30"), 90 * time.Minute},
		{"a range clipped on both ends", office, in(t, den, "2026-12-14 06:00"), in(t, den, "2026-12-14 19:00"), 11 * time.Hour},
		{"a range that starts inside and ends past close", office, in(t, den, "2026-12-14 17:00"), in(t, den, "2026-12-14 23:00"), time.Hour},
		{"an empty range", office, in(t, den, "2026-12-14 09:00"), in(t, den, "2026-12-14 09:00"), 0},
		{"a closed date takes the day off", withDates, in(t, den, "2026-12-25 00:00"), in(t, den, "2026-12-26 00:00"), 0},
		{"the same weekday a week earlier is open", withDates, in(t, den, "2026-12-18 00:00"), in(t, den, "2026-12-19 00:00"), 11 * time.Hour},
		{"a date that opens late replaces the weekday", withDates, in(t, den, "2026-12-31 00:00"), in(t, den, "2027-01-01 00:00"), 16 * time.Hour},
		{"a date opens on a weekend", withDates, in(t, den, "2026-12-26 00:00"), in(t, den, "2026-12-27 00:00"), 4 * time.Hour},
		{"a date with two spans", withDates, in(t, den, "2027-01-01 00:00"), in(t, den, "2027-01-02 00:00"), 3 * time.Hour},
		{"a month with a closed holiday", withDates, in(t, den, "2026-12-01 00:00"), in(t, den, "2027-01-01 00:00"), 251 * time.Hour},
		// 2027-03-14 is the spring-forward Sunday: 02:00 jumps to 03:00 in Denver.
		{"spring forward loses an hour", Definition{TimeZone: den, Weekly: Week{Sunday: hours("00:00", "05:00")}},
			in(t, den, "2027-03-14 00:00"), in(t, den, "2027-03-15 00:00"), 4 * time.Hour},
		{"spring forward before the jump is untouched", Definition{TimeZone: den, Weekly: Week{Sunday: hours("00:00", "02:00")}},
			in(t, den, "2027-03-14 00:00"), in(t, den, "2027-03-15 00:00"), 2 * time.Hour},
		{"spring forward after the jump is untouched", Definition{TimeZone: den, Weekly: Week{Sunday: hours("03:00", "05:00")}},
			in(t, den, "2027-03-14 00:00"), in(t, den, "2027-03-15 00:00"), 2 * time.Hour},
		{"a span that starts in the skipped hour opens at the jump", Definition{TimeZone: den, Weekly: Week{Sunday: hours("02:30", "05:00")}},
			in(t, den, "2027-03-14 00:00"), in(t, den, "2027-03-15 00:00"), 2 * time.Hour},
		{"a span inside the skipped hour is no time at all", Definition{TimeZone: den, Weekly: Week{Sunday: hours("02:15", "02:45")}},
			in(t, den, "2027-03-14 00:00"), in(t, den, "2027-03-15 00:00"), 0},
		// 2026-11-01 is the fall-back Sunday: 02:00 returns to 01:00, a 25 hour day.
		{"fall back gains an hour", Definition{TimeZone: den, Weekly: Week{Sunday: hours("00:00", "05:00")}},
			in(t, den, "2026-11-01 00:00"), in(t, den, "2026-11-02 00:00"), 6 * time.Hour},
		{"a span over the repeated hour counts it twice", Definition{TimeZone: den, Weekly: Week{Sunday: hours("01:00", "02:00")}},
			in(t, den, "2026-11-01 00:00"), in(t, den, "2026-11-02 00:00"), 2 * time.Hour},
		{"an all day span on fall back is 25 hours", Definition{TimeZone: den, Weekly: Week{Sunday: hours("00:00", "24:00")}},
			in(t, den, "2026-11-01 00:00"), in(t, den, "2026-11-02 00:00"), 25 * time.Hour},
		{"an all day span on spring forward is 23 hours", Definition{TimeZone: den, Weekly: Week{Sunday: hours("00:00", "24:00")}},
			in(t, den, "2027-03-14 00:00"), in(t, den, "2027-03-15 00:00"), 23 * time.Hour},
		// A place in another zone: 09:00 to 17:00 in Tokyo (UTC+9) is 00:00 to 08:00 UTC.
		{"another zone read in UTC", Definition{TimeZone: "Asia/Tokyo", Weekly: Week{Monday: hours("09:00", "17:00")}},
			utc(t, "2026-12-14 00:00"), utc(t, "2026-12-15 00:00"), 8 * time.Hour},
		// Tokyo Monday 09:00 local is Sunday 00:00 UTC, so a Sunday UTC day reaches into Tokyo's Monday.
		{"the local weekday decides, not the UTC one", Definition{TimeZone: "Asia/Tokyo", Weekly: Week{Monday: hours("09:00", "17:00")}},
			utc(t, "2026-12-13 00:00"), utc(t, "2026-12-14 00:00"), 0},
		{"a half hour zone", Definition{TimeZone: "Asia/Kolkata", Weekly: Week{Monday: hours("09:00", "10:00")}},
			utc(t, "2026-12-14 03:30"), utc(t, "2026-12-14 04:30"), time.Hour},
		{"a zone west of UTC reaches the next UTC day", Definition{TimeZone: "America/Los_Angeles", Weekly: Week{Monday: hours("20:00", "24:00")}},
			utc(t, "2026-12-15 00:00"), utc(t, "2026-12-15 12:00"), 4 * time.Hour},
		{"a date closed in its own zone", Definition{TimeZone: "Pacific/Auckland", Weekly: Week{Thursday: hours("08:00", "12:00")}, Dates: []DateHours{{Date: "2026-12-24"}}},
			utc(t, "2026-12-23 00:00"), utc(t, "2026-12-25 00:00"), 0},
		{"a span that meets the next day's span is one set of hours", Definition{TimeZone: "UTC", Weekly: Week{Monday: hours("22:00", "24:00"), Tuesday: hours("00:00", "06:00")}},
			utc(t, "2026-12-14 00:00"), utc(t, "2026-12-16 00:00"), 8 * time.Hour},
		{"always is every hour", always, utc(t, "2026-12-14 00:00"), utc(t, "2026-12-21 00:00"), 7 * 24 * time.Hour},
		{"always across daylight saving in UTC", always, utc(t, "2027-03-13 00:00"), utc(t, "2027-03-16 00:00"), 3 * 24 * time.Hour},
		{"a range that crosses a year", Definition{TimeZone: "UTC", Weekly: Week{Thursday: hours("00:00", "01:00")}},
			utc(t, "2026-12-30 00:00"), utc(t, "2027-01-08 00:00"), 2 * time.Hour},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := mustCompile(t, c.def)
			got, err := s.TimeWithin(c.from, c.to)
			if err != nil {
				t.Fatalf("TimeWithin: %v", err)
			}
			if got != c.want {
				t.Errorf("TimeWithin = %v, want %v", got, c.want)
			}
		})
	}
}

func TestIntervalsAreHalfOpenSortedAndMerged(t *testing.T) {
	s := mustCompile(t, Definition{TimeZone: "UTC", Weekly: Week{
		Monday:  []Span{{"09:00", "12:00"}, {"13:00", "17:00"}, {"22:00", "24:00"}},
		Tuesday: hours("00:00", "02:00"),
	}})
	got, err := s.Intervals(utc(t, "2026-12-14 00:00"), utc(t, "2026-12-15 12:00"))
	if err != nil {
		t.Fatal(err)
	}
	want := []Interval{
		{utc(t, "2026-12-14 09:00"), utc(t, "2026-12-14 12:00")},
		{utc(t, "2026-12-14 13:00"), utc(t, "2026-12-14 17:00")},
		{utc(t, "2026-12-14 22:00"), utc(t, "2026-12-15 02:00")},
	}
	if len(got) != len(want) {
		t.Fatalf("Intervals = %v, want %v", got, want)
	}
	for i := range want {
		if !got[i].Start.Equal(want[i].Start) || !got[i].End.Equal(want[i].End) {
			t.Errorf("interval %d = %v, want %v", i, got[i], want[i])
		}
	}
}

func TestIntervalsClipToTheRange(t *testing.T) {
	s := mustCompile(t, Definition{TimeZone: "UTC", Weekly: Week{Monday: hours("09:00", "17:00")}})
	got, err := s.Intervals(utc(t, "2026-12-14 12:00"), utc(t, "2026-12-14 13:00"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !got[0].Start.Equal(utc(t, "2026-12-14 12:00")) || !got[0].End.Equal(utc(t, "2026-12-14 13:00")) {
		t.Errorf("Intervals = %v, want exactly the range", got)
	}
}

func TestTimeWithinRefusesAReversedRange(t *testing.T) {
	s := mustCompile(t, Definition{TimeZone: "UTC", Weekly: Week{Monday: hours("09:00", "17:00")}})
	if _, err := s.TimeWithin(utc(t, "2026-12-15 00:00"), utc(t, "2026-12-14 00:00")); err == nil {
		t.Fatal("a range that ends before it starts must be refused")
	}
}

func TestTimeWithinRefusesARangeTooLongToWalk(t *testing.T) {
	s := mustCompile(t, Definition{TimeZone: "UTC", Weekly: Week{Monday: hours("09:00", "17:00")}})
	if _, err := s.TimeWithin(utc(t, "1990-01-01 00:00"), utc(t, "2090-01-01 00:00")); err == nil || !strings.Contains(err.Error(), "range") {
		t.Fatalf("err = %v, want a refusal naming the range", err)
	}
}

func TestIsOpen(t *testing.T) {
	const den = "America/Denver"
	s := mustCompile(t, Definition{TimeZone: den, Weekly: weekdays(Span{"07:00", "18:00"}),
		Dates: []DateHours{{Date: "2026-12-25"}, {Date: "2026-12-19", Hours: hours("10:00", "12:00")}}})
	cases := []struct {
		name string
		at   time.Time
		want bool
	}{
		{"inside", in(t, den, "2026-12-14 07:00"), true},
		{"the start is open", in(t, den, "2026-12-14 07:00"), true},
		{"the end is closed", in(t, den, "2026-12-14 18:00"), false},
		{"a minute before the end", in(t, den, "2026-12-14 17:59"), true},
		{"before opening", in(t, den, "2026-12-14 06:59"), false},
		{"a closed date", in(t, den, "2026-12-25 12:00"), false},
		{"a weekend", in(t, den, "2026-12-20 12:00"), false},
		{"a date that opens on a weekend", in(t, den, "2026-12-19 11:00"), true},
		{"the same instant in UTC", utc(t, "2026-12-14 14:00"), true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := s.Covers(c.at); got != c.want {
				t.Errorf("Covers(%v) = %v, want %v", c.at, got, c.want)
			}
		})
	}
}

func TestCompileRefuses(t *testing.T) {
	cases := []struct {
		name string
		def  Definition
		want string
	}{
		{"no zone", Definition{Weekly: Week{Monday: hours("09:00", "17:00")}}, "time zone"},
		{"an unknown zone", Definition{TimeZone: "Mars/Olympus", Weekly: Week{}}, "time zone"},
		{"a local zone name", Definition{TimeZone: "Local", Weekly: Week{}}, "time zone"},
		{"a span that ends before it starts", Definition{TimeZone: "UTC", Weekly: Week{Monday: hours("17:00", "09:00")}}, "monday"},
		{"an empty span", Definition{TimeZone: "UTC", Weekly: Week{Monday: hours("09:00", "09:00")}}, "monday"},
		{"a clock that is not a time", Definition{TimeZone: "UTC", Weekly: Week{Tuesday: hours("9am", "17:00")}}, "tuesday"},
		{"an hour past a day", Definition{TimeZone: "UTC", Weekly: Week{Friday: hours("09:00", "25:00")}}, "friday"},
		{"24:30 is past the day", Definition{TimeZone: "UTC", Weekly: Week{Friday: hours("09:00", "24:30")}}, "friday"},
		{"24:00 cannot start a span", Definition{TimeZone: "UTC", Weekly: Week{Friday: hours("24:00", "24:00")}}, "friday"},
		{"overlapping spans", Definition{TimeZone: "UTC", Weekly: Week{Sunday: []Span{{"09:00", "12:00"}, {"11:00", "13:00"}}}}, "sunday"},
		{"a date that is not a date", Definition{TimeZone: "UTC", Dates: []DateHours{{Date: "12/25/2026"}}}, "12/25/2026"},
		{"a date that does not exist", Definition{TimeZone: "UTC", Dates: []DateHours{{Date: "2026-02-30"}}}, "2026-02-30"},
		{"a date twice", Definition{TimeZone: "UTC", Dates: []DateHours{{Date: "2026-12-25"}, {Date: "2026-12-25"}}}, "2026-12-25"},
		{"a bad span on a date", Definition{TimeZone: "UTC", Dates: []DateHours{{Date: "2026-12-25", Hours: hours("10:00", "09:00")}}}, "2026-12-25"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Compile(c.def)
			if err == nil {
				t.Fatal("Compile accepted it")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %q, want it to name %q", err, c.want)
			}
		})
	}
}

func TestCompileAcceptsSpansInAnyOrder(t *testing.T) {
	s := mustCompile(t, Definition{TimeZone: "UTC", Weekly: Week{Monday: []Span{{"13:00", "17:00"}, {"09:00", "12:00"}}}})
	got, err := s.TimeWithin(utc(t, "2026-12-14 00:00"), utc(t, "2026-12-15 00:00"))
	if err != nil || got != 7*time.Hour {
		t.Errorf("TimeWithin = %v, %v, want 7h", got, err)
	}
}

func TestAlwaysIsOpenAroundTheClockInUTC(t *testing.T) {
	s := mustCompile(t, Always())
	if Always().TimeZone != "UTC" {
		t.Errorf("Always zone = %q, want UTC", Always().TimeZone)
	}
	got, err := s.TimeWithin(utc(t, "2027-03-14 00:00"), utc(t, "2027-03-21 00:00"))
	if err != nil || got != 7*24*time.Hour {
		t.Errorf("TimeWithin = %v, %v, want a full week", got, err)
	}
	if !s.Covers(utc(t, "2026-12-25 03:33")) {
		t.Error("Always must be open at any instant")
	}
}

// A fall-back that crosses midnight puts the local date of the range's end
// before the date of its start. The walk must stop, not run for ever.
func TestIntervalsStopWhenFallBackCrossesMidnight(t *testing.T) {
	s, err := Compile(Definition{TimeZone: "America/St_Johns", Weekly: Week{Monday: hours("09:00", "17:00")}})
	if err != nil {
		t.Fatal(err)
	}
	from := time.Date(2010, 11, 7, 2, 30, 30, 0, time.UTC)
	done := make(chan []Interval, 1)
	go func() {
		iv, _ := s.Intervals(from, from.Add(10*time.Minute))
		done <- iv
	}()
	select {
	case iv := <-done:
		if len(iv) != 0 {
			t.Fatalf("a Sunday night with only Monday hours gave %v, want none", iv)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Intervals did not return")
	}
}

func TestCompileRefusesTheHostsOwnZones(t *testing.T) {
	for _, z := range []string{"localtime", "posixrules", "Local"} {
		if _, err := Compile(Definition{TimeZone: z}); err == nil {
			t.Errorf("zone %q was accepted", z)
		}
	}
}

// The refusal for backwards hours uses the words on screen: start and end.
func TestCompileNamesStartAndEnd(t *testing.T) {
	t.Parallel()
	_, err := Compile(Definition{TimeZone: "UTC", Weekly: Week{Monday: hours("18:00", "07:00")}})
	if err == nil || !strings.Contains(err.Error(), "end time must be after start time") {
		t.Fatalf("want the start and end words, got %v", err)
	}
	if strings.Contains(err.Error(), "opening") || strings.Contains(err.Error(), "closing") {
		t.Fatalf("the old words are still there: %v", err)
	}
}
