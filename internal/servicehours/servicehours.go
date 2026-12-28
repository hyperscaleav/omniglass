// Package servicehours is the pure core of a service schedule (#4172): the
// hours a location or system is in service. A schedule has a time zone, the open hours for
// each weekday, and dates that differ from the week (closed on a holiday, open
// late for an event). It answers one question, how much of a time range was
// open, and the intervals behind the answer. It is the one primitive bookings
// and maintenance windows can use later.
//
// It is pure: no clock and no I/O of its own. Zone rules come from Go's
// zone loader, which reads the host's zone database when it has one and falls
// back to the copy embedded in the binary. A host with newer zone data can
// therefore change a result for a date in the future.
//
// Hours are wall-clock hours in the schedule's zone. A span of 00:00 to 05:00
// is five hours on an ordinary day, four on the day clocks jump forward (the
// missing hour was never open) and six on the day they fall back (the repeated
// hour was open twice). A span ends at 24:00 at the latest, so hours past
// midnight is written as two days' spans, and two spans that meet at midnight
// read as one interval. Every interval is half-open, [start, end).
package servicehours

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	_ "time/tzdata" // the fallback when the host has no zone database
)

// MaxRange is the longest range a call will walk, ten years of days. A caller
// with a longer one splits it.
const MaxRange = 3660 * 24 * time.Hour

// MaxDates is the most dates one schedule may list.
const MaxDates = 2000

// Span is one set of open hours inside a local day: From and To are 24-hour clock
// times, "07:00" and "18:00". To may be "24:00", the end of the day.
type Span struct {
	From string `json:"from" doc:"The opening time, 24-hour HH:MM"`
	To   string `json:"to" doc:"The time it closes, 24-hour HH:MM; 24:00 is the end of the day"`
}

// Week is the open hours for each weekday. A day with no spans is closed.
type Week struct {
	Monday    []Span `json:"monday,omitempty" doc:"Open hours on Mondays; none means closed"`
	Tuesday   []Span `json:"tuesday,omitempty" doc:"Open hours on Tuesdays; none means closed"`
	Wednesday []Span `json:"wednesday,omitempty" doc:"Open hours on Wednesdays; none means closed"`
	Thursday  []Span `json:"thursday,omitempty" doc:"Open hours on Thursdays; none means closed"`
	Friday    []Span `json:"friday,omitempty" doc:"Open hours on Fridays; none means closed"`
	Saturday  []Span `json:"saturday,omitempty" doc:"Open hours on Saturdays; none means closed"`
	Sunday    []Span `json:"sunday,omitempty" doc:"Open hours on Sundays; none means closed"`
}

// Day returns the spans for a weekday.
func (w Week) Day(d time.Weekday) []Span {
	switch d {
	case time.Monday:
		return w.Monday
	case time.Tuesday:
		return w.Tuesday
	case time.Wednesday:
		return w.Wednesday
	case time.Thursday:
		return w.Thursday
	case time.Friday:
		return w.Friday
	case time.Saturday:
		return w.Saturday
	default:
		return w.Sunday
	}
}

// DateHours is one date that differs from the week: its own spans replace the
// weekday's, and none means closed that day.
type DateHours struct {
	Date  string `json:"date" doc:"The local date, YYYY-MM-DD, in the schedule's time zone"`
	Hours []Span `json:"hours,omitempty" doc:"Open hours that date, replacing the weekday's; none means closed all day"`
}

// Definition is a schedule as stored and sent: the declared form Compile checks.
type Definition struct {
	TimeZone string      `json:"time_zone" doc:"An IANA time zone name, such as America/Denver, that the hours are read in"`
	Weekly   Week        `json:"weekly" doc:"The open hours for each weekday"`
	Dates    []DateHours `json:"dates,omitempty" doc:"Exceptions to the week, by date: closed on a holiday, or open late for an event"`
}

// Always is the built-in schedule: open around the clock, in UTC.
func Always() Definition {
	all := []Span{{From: "00:00", To: "24:00"}}
	return Definition{TimeZone: "UTC", Weekly: Week{
		Monday: all, Tuesday: all, Wednesday: all, Thursday: all, Friday: all, Saturday: all, Sunday: all,
	}}
}

// Interval is one open interval of real time, [Start, End).
type Interval struct {
	Start, End time.Time
}

// Duration is the interval's length.
func (i Interval) Duration() time.Duration { return i.End.Sub(i.Start) }

type minuteSpan struct{ from, to int }

type civilDate struct {
	year  int
	month time.Month
	day   int
}

// Schedule is a checked Definition, ready to answer. The zero value is not a
// schedule: build one with Compile. It is read-only and safe to share.
type Schedule struct {
	loc    *time.Location
	weekly [7][]minuteSpan
	dates  map[civilDate][]minuteSpan
}

var weekdayNames = [7]string{"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"}

// Compile checks a definition and returns the schedule it describes. The error
// names the weekday, date or field at fault.
func Compile(d Definition) (*Schedule, error) {
	// "localtime" and "posixrules" are files in the host's zone directory, not
	// zones: the first is whatever this machine is set to.
	switch strings.ToLower(d.TimeZone) {
	case "", "local", "localtime", "posixrules":
		return nil, errors.New("servicehours: time zone must be an IANA name such as America/Denver")
	}
	loc, err := time.LoadLocation(d.TimeZone)
	if err != nil {
		return nil, fmt.Errorf("servicehours: time zone %q is not an IANA zone name", d.TimeZone)
	}
	s := &Schedule{loc: loc, dates: map[civilDate][]minuteSpan{}}
	for wd := time.Sunday; wd <= time.Saturday; wd++ {
		spans, err := compileSpans(d.Weekly.Day(wd))
		if err != nil {
			return nil, fmt.Errorf("servicehours: %s: %w", weekdayNames[wd], err)
		}
		s.weekly[wd] = spans
	}
	if len(d.Dates) > MaxDates {
		return nil, fmt.Errorf("servicehours: a schedule lists at most %d dates", MaxDates)
	}
	for _, dh := range d.Dates {
		day, err := time.Parse("2006-01-02", dh.Date)
		if err != nil {
			return nil, fmt.Errorf("servicehours: date %q is not a date written YYYY-MM-DD", dh.Date)
		}
		key := civilDate{day.Year(), day.Month(), day.Day()}
		if _, dup := s.dates[key]; dup {
			return nil, fmt.Errorf("servicehours: date %s is listed twice", dh.Date)
		}
		spans, err := compileSpans(dh.Hours)
		if err != nil {
			return nil, fmt.Errorf("servicehours: date %s: %w", dh.Date, err)
		}
		s.dates[key] = spans
	}
	return s, nil
}

// compileSpans parses, orders and checks one day's spans: each opens before it
// closes, within the day, and none overlaps another.
func compileSpans(in []Span) ([]minuteSpan, error) {
	out := make([]minuteSpan, 0, len(in))
	for _, sp := range in {
		from, err := parseClock(sp.From, false)
		if err != nil {
			return nil, err
		}
		to, err := parseClock(sp.To, true)
		if err != nil {
			return nil, err
		}
		if from >= to {
			return nil, fmt.Errorf("closing time must be after opening time (%s to %s)", sp.From, sp.To)
		}
		out = append(out, minuteSpan{from, to})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].from < out[j].from })
	for i := 1; i < len(out); i++ {
		if out[i].from < out[i-1].to {
			return nil, errors.New("hours may not overlap")
		}
	}
	return out, nil
}

// parseClock reads HH:MM as minutes since local midnight. 24:00 is allowed only
// as a closing time.
func parseClock(s string, closing bool) (int, error) {
	t, err := time.Parse("15:04", s)
	if err != nil || len(s) != 5 {
		if closing && s == "24:00" {
			return 24 * 60, nil
		}
		return 0, fmt.Errorf("%q is not a time written HH:MM", s)
	}
	return t.Hour()*60 + t.Minute(), nil
}

// localDate is the civil date of an instant in the schedule's zone.
func (s *Schedule) localDate(t time.Time) civilDate {
	y, m, d := t.In(s.loc).Date()
	return civilDate{y, m, d}
}

// spansOn returns the spans that govern a local date: its own entry when the
// schedule lists the date, else its weekday's.
func (s *Schedule) spansOn(d civilDate) []minuteSpan {
	if spans, ok := s.dates[d]; ok {
		return spans
	}
	wd := time.Date(d.year, d.month, d.day, 12, 0, 0, 0, time.UTC).Weekday()
	return s.weekly[wd]
}

// at is the instant a local date's minute falls on; minute 1440 is the next
// midnight. Two wall times need a rule, because a clock change breaks the
// one-to-one match with real time:
//
//   - A wall time the spring-forward change skips (02:30 when 02:00 jumps to
//     03:00) falls at the change itself, so an hour that never happened adds no
//     open time.
//   - A wall time the fall-back change repeats (01:30 happens twice) is its
//     first occurrence, so both passes of the repeated hour are open when a
//     span covers it.
func (s *Schedule) at(d civilDate, minute int) time.Time {
	wall := time.Date(d.year, d.month, d.day, 0, minute, 0, 0, time.UTC)
	var first time.Time
	found := false
	for _, probe := range []time.Time{wall.Add(-24 * time.Hour), wall.Add(24 * time.Hour)} {
		_, off := probe.In(s.loc).Zone()
		cand := wall.Add(-time.Duration(off) * time.Second)
		if sameWall(cand.In(s.loc), wall) && (!found || cand.Before(first)) {
			first, found = cand, true
		}
	}
	if found {
		return first
	}
	return s.skipped(wall)
}

// sameWall reports whether t reads as the same wall clock as wall (a UTC time
// standing in for a local one).
func sameWall(t, wall time.Time) bool {
	y, m, d := t.Date()
	hh, mm, ss := t.Clock()
	wy, wm, wd := wall.Date()
	whh, wmm, wss := wall.Clock()
	return y == wy && m == wm && d == wd && hh == whh && mm == wmm && ss == wss
}

// skipped finds the instant the clock jumps over a wall time: the first instant
// whose wall clock reads at or past it.
func (s *Schedule) skipped(wall time.Time) time.Time {
	naive := func(t time.Time) int64 {
		y, m, d := t.In(s.loc).Date()
		hh, mm, ss := t.In(s.loc).Clock()
		return time.Date(y, m, d, hh, mm, ss, 0, time.UTC).Unix()
	}
	lo, hi := wall.Add(-48*time.Hour).Unix(), wall.Add(48*time.Hour).Unix()
	for lo < hi {
		mid := lo + (hi-lo)/2
		if naive(time.Unix(mid, 0)) >= wall.Unix() {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	return time.Unix(lo, 0)
}

// Intervals returns the open intervals inside [from, to), in order, each
// clipped to the range, with intervals that touch joined into one.
func (s *Schedule) Intervals(from, to time.Time) ([]Interval, error) {
	if to.Before(from) {
		return nil, errors.New("servicehours: the range ends before it starts")
	}
	if to.Sub(from) > MaxRange {
		return nil, fmt.Errorf("servicehours: the range is longer than %d days; split it", int(MaxRange/(24*time.Hour)))
	}
	if !to.After(from) {
		return nil, nil
	}
	var out []Interval
	first, last := s.localDate(from), s.localDate(to)
	// The local date of the final instant is included: its spans may start
	// before the range ends. Stepping through noon of each date keeps the
	// walk exact across days of 23 and 25 hours.
	// A fall-back that crosses midnight puts the end's local date before the
	// start's; the walk then covers the start's date only.
	if last.before(first) {
		last = first
	}
	for d := first; ; d = nextDate(d) {
		for _, sp := range s.spansOn(d) {
			start, end := s.at(d, sp.from), s.at(d, sp.to)
			if start.Before(from) {
				start = from
			}
			if end.After(to) {
				end = to
			}
			if !end.After(start) {
				continue
			}
			if n := len(out); n > 0 && !start.After(out[n-1].End) {
				if end.After(out[n-1].End) {
					out[n-1].End = end
				}
				continue
			}
			out = append(out, Interval{start.UTC(), end.UTC()})
		}
		if d == last {
			break
		}
	}
	return out, nil
}

func (d civilDate) before(o civilDate) bool {
	if d.year != o.year {
		return d.year < o.year
	}
	if d.month != o.month {
		return d.month < o.month
	}
	return d.day < o.day
}

func nextDate(d civilDate) civilDate {
	n := time.Date(d.year, d.month, d.day+1, 12, 0, 0, 0, time.UTC)
	return civilDate{n.Year(), n.Month(), n.Day()}
}

// OpenTime is how much of [from, to) the schedule was open.
func (s *Schedule) OpenTime(from, to time.Time) (time.Duration, error) {
	ivs, err := s.Intervals(from, to)
	if err != nil {
		return 0, err
	}
	var total time.Duration
	for _, iv := range ivs {
		total += iv.Duration()
	}
	return total, nil
}

// IsOpen reports whether the schedule is open at an instant.
func (s *Schedule) IsOpen(at time.Time) bool {
	d := s.localDate(at)
	for _, sp := range s.spansOn(d) {
		if !at.Before(s.at(d, sp.from)) && at.Before(s.at(d, sp.to)) {
			return true
		}
	}
	return false
}
