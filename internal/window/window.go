// Package window is the built-in standard windows (#3103): the fixed
// vocabulary a calculated value is read over, and the exact span each one
// covers at an instant. It is pure: no I/O and no clock (the caller passes
// now, from the database clock). Zone rules come from Go's zone loader, which
// reads the host's zone database when it has one and falls back to the copy
// embedded in the binary.
//
// The vocabulary:
//
//   - last_<N><unit>: a rolling window, the last N minutes (m), hours (h) or
//     days (d, each 24 hours) ending now. It has no zone and no boundary.
//   - day, week, week(<weekday>), month, quarter, year: a calendar period in
//     an IANA zone, rolling over at its local boundary. A bare week starts
//     on Monday.
//   - over(<window>) is the window itself (the current period); it is
//     accepted as the spelling a rule reads naturally in.
//   - previous(<window>) is the period immediately before the window's.
//
// Every span is half-open, [start, end): consecutive spans meet exactly, one
// span's end the next one's start. A local day is 23 or 25 hours across a
// daylight-saving change; a rolling day is always 24.
package window

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	_ "time/tzdata" // the fallback when the host has no zone database
)

// Default is the word an input names to read its owner's default window
// through the variable cascade instead of an inline one. It is not a window:
// Parse refuses it, and the caller resolves it first.
const Default = "default"

// IsDefault reports whether a window expression names the default.
func IsDefault(expr string) bool { return strings.TrimSpace(expr) == Default }

// Period is a calendar window's unit.
type Period string

const (
	Day     Period = "day"
	Week    Period = "week"
	Month   Period = "month"
	Quarter Period = "quarter"
	Year    Period = "year"
)

// MaxRolling is the longest rolling window: a hundred years, the longest
// retention a setting may keep (36,500 days), so N never overflows.
const MaxRolling = 36500 * 24 * time.Hour

// Window is one parsed standard window. The zero value is not a window.
// Comparable: two windows are equal when they read the same span.
type Window struct {
	// Every is a rolling window's length; zero for a calendar window.
	Every time.Duration
	// unit is the rolling window's unit as written (m, h or d), kept for
	// String.
	unit byte
	// Period is a calendar window's unit; empty for a rolling window.
	Period Period
	// WeekStart is a week's first day (Monday for a bare week).
	WeekStart time.Weekday
	// Prev is previous(...): the span before the window's.
	Prev bool
	// zone is a calendar window's IANA zone name; empty for rolling.
	zone string
}

var weekdays = map[string]time.Weekday{
	"sunday": time.Sunday, "monday": time.Monday, "tuesday": time.Tuesday, "wednesday": time.Wednesday,
	"thursday": time.Thursday, "friday": time.Friday, "saturday": time.Saturday,
}

const vocabulary = "a window is last_<N><m|h|d>, day, week, week(<weekday>), month, quarter or year, optionally inside over(...) or previous(...)"

// Parse reads a window expression in a zone. An empty zone is UTC; a rolling
// window ignores its zone. Every refusal names what a window may be.
func Parse(expr, zone string) (Window, error) {
	s := strings.ToLower(strings.Join(strings.Fields(expr), ""))
	if s == Default {
		return Window{}, errors.New("default names the owner's default window; resolve it before parsing")
	}
	var w Window
	for {
		inner, ok := call(s, "over")
		if !ok {
			break
		}
		s = inner
	}
	if inner, ok := call(s, "previous"); ok {
		w.Prev = true
		s = inner
		for {
			in, ok := call(s, "over")
			if !ok {
				break
			}
			s = in
		}
		if _, again := call(s, "previous"); again {
			return Window{}, errors.New("previous(...) is taken once: the period before the period before is not a standard window")
		}
	}
	if strings.HasPrefix(s, "last_") {
		return parseRolling(w, s)
	}
	name, arg := s, ""
	if i := strings.IndexByte(s, '('); i >= 0 {
		if !strings.HasSuffix(s, ")") {
			return Window{}, fmt.Errorf("%q: %s", expr, vocabulary)
		}
		name, arg = s[:i], s[i+1:len(s)-1]
	}
	switch Period(name) {
	case Day, Week, Month, Quarter, Year:
		w.Period = Period(name)
	default:
		return Window{}, fmt.Errorf("%q: %s", expr, vocabulary)
	}
	w.WeekStart = time.Monday
	if arg != "" || strings.Contains(s, "(") {
		if w.Period != Week {
			return Window{}, fmt.Errorf("%q: only week takes an argument, its first weekday", expr)
		}
		d, ok := weekdays[arg]
		if !ok {
			return Window{}, fmt.Errorf("%q: a week starts on a weekday (monday to sunday), not %q", expr, arg)
		}
		w.WeekStart = d
	}
	if zone == "" {
		zone = "UTC"
	}
	if _, err := time.LoadLocation(zone); err != nil || strings.ToLower(zone) == "local" {
		return Window{}, fmt.Errorf("%q is not an IANA zone (e.g. America/Denver, UTC)", zone)
	}
	w.zone = zone
	return w, nil
}

// call unwraps fn(inner), ok false when s is not a call of fn.
func call(s, fn string) (string, bool) {
	if strings.HasPrefix(s, fn+"(") && strings.HasSuffix(s, ")") {
		return s[len(fn)+1 : len(s)-1], true
	}
	return "", false
}

func parseRolling(w Window, s string) (Window, error) {
	body := strings.TrimPrefix(s, "last_")
	if len(body) < 2 {
		return Window{}, fmt.Errorf("%q: %s", s, vocabulary)
	}
	unit := body[len(body)-1]
	var per time.Duration
	switch unit {
	case 'm':
		per = time.Minute
	case 'h':
		per = time.Hour
	case 'd':
		per = 24 * time.Hour
	default:
		return Window{}, fmt.Errorf("%q: a rolling window's unit is m, h or d", s)
	}
	n, err := strconv.ParseInt(body[:len(body)-1], 10, 64)
	if err != nil {
		return Window{}, fmt.Errorf("%q: %s", s, vocabulary)
	}
	if n < 1 {
		return Window{}, fmt.Errorf("%q: a rolling window is at least 1%c", s, unit)
	}
	if n > int64(MaxRolling/per) {
		return Window{}, fmt.Errorf("%q: a rolling window is at most %d days", s, int64(MaxRolling/(24*time.Hour)))
	}
	w.Every, w.unit = time.Duration(n)*per, unit
	return w, nil
}

// Rolling reports whether the window is a rolling one.
func (w Window) Rolling() bool { return w.Every > 0 }

// Zone is a calendar window's IANA zone name; empty for a rolling window.
func (w Window) Zone() string { return w.zone }

// Current is the window without previous(...): the period whose span
// Previous steps back from.
func (w Window) Current() Window { w.Prev = false; return w }

// String is the window's canonical expression: over(...) dropped, a bare
// week for one starting Monday, previous(...) kept. Parse(w.String(),
// w.Zone()) == w.
func (w Window) String() string {
	var s string
	switch {
	case w.Rolling():
		per := map[byte]time.Duration{'m': time.Minute, 'h': time.Hour, 'd': 24 * time.Hour}[w.unit]
		s = fmt.Sprintf("last_%d%c", w.Every/per, w.unit)
	case w.Period == Week && w.WeekStart != time.Monday:
		s = "week(" + strings.ToLower(w.WeekStart.String()) + ")"
	default:
		s = string(w.Period)
	}
	if w.Prev {
		s = "previous(" + s + ")"
	}
	return s
}

// Span is a half-open interval of time, [Start, End).
type Span struct {
	Start, End time.Time
}

// Duration is the span's length.
func (s Span) Duration() time.Duration { return s.End.Sub(s.Start) }

// Contains reports whether t falls in the span.
func (s Span) Contains(t time.Time) bool { return !t.Before(s.Start) && t.Before(s.End) }

func (w Window) loc() *time.Location {
	loc, err := time.LoadLocation(w.zone)
	if err != nil {
		// Parse checked the zone; a zero Window reads UTC.
		return time.UTC
	}
	return loc
}

// midnight is the first instant of a local date: its midnight, or, in a
// zone whose daylight-saving change skips midnight (America/Santiago), the
// instant the change lands on. time.Date normalizes a skipped wall time to
// the zone in effect before the gap, an instant still on the day before.
func midnight(y int, m time.Month, d int, loc *time.Location) time.Time {
	t := time.Date(y, m, d, 0, 0, 0, 0, loc)
	want := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	ly, lm, ld := t.Date()
	if time.Date(ly, lm, ld, 0, 0, 0, 0, time.UTC).Before(want) {
		_, end := t.ZoneBounds()
		return end
	}
	return t
}

// period is the calendar span containing t.
func (w Window) period(t time.Time) Span {
	loc := w.loc()
	l := t.In(loc)
	y, m, d := l.Date()
	var start, end time.Time
	switch w.Period {
	case Day:
		start, end = midnight(y, m, d, loc), midnight(y, m, d+1, loc)
	case Week:
		back := (int(l.Weekday()) - int(w.WeekStart) + 7) % 7
		start, end = midnight(y, m, d-back, loc), midnight(y, m, d-back+7, loc)
	case Month:
		start, end = midnight(y, m, 1, loc), midnight(y, m+1, 1, loc)
	case Quarter:
		q := time.Month((int(m)-1)/3*3 + 1)
		start, end = midnight(y, q, 1, loc), midnight(y, q+3, 1, loc)
	default: // Year
		start, end = midnight(y, 1, 1, loc), midnight(y+1, 1, 1, loc)
	}
	return Span{Start: start, End: end}
}

// current is the span of the window without previous(...).
func (w Window) current(now time.Time) Span {
	if w.Rolling() {
		return Span{Start: now.Add(-w.Every), End: now}
	}
	return w.period(now)
}

// before is the span immediately before s, for the window's kind.
func (w Window) before(s Span) Span {
	if w.Rolling() {
		return Span{Start: s.Start.Add(-w.Every), End: s.Start}
	}
	return w.period(s.Start.Add(-time.Nanosecond))
}

// Resolve is the exact span the window covers at now: a rolling window's
// last N ending now, a calendar window's period containing now (its end is
// the period's end, past now; a read covers it up to now), previous(...)'s
// the span before that.
func (w Window) Resolve(now time.Time) Span {
	s := w.current(now)
	if w.Prev {
		s = w.before(s)
	}
	return s
}

// Previous is the span immediately before Resolve(now): the period a
// period-over-period read compares the window's against.
func (w Window) Previous(now time.Time) Span { return w.before(w.Resolve(now)) }

// NextBoundary is when the window's span next changes shape after now: a
// calendar window's period end (previous(...) rolls over with it). A rolling
// window moves continuously and has no boundary: the zero time.
func (w Window) NextBoundary(now time.Time) time.Time {
	if w.Rolling() {
		return time.Time{}
	}
	return w.period(now).End
}

// maxPeriod is the longest a calendar period can be: its most days, plus an
// hour for a daylight-saving fall back inside it.
var maxPeriod = map[Period]time.Duration{
	Day:     24 * time.Hour,
	Week:    7 * 24 * time.Hour,
	Month:   31 * 24 * time.Hour,
	Quarter: 92 * 24 * time.Hour,
	Year:    366 * 24 * time.Hour,
}

// Reach is the farthest back from now the window can read: its longest span,
// twice that for previous(...). A read tier keeps at least this much history
// for the window to read it whole (the refusal at write compares the two).
func (w Window) Reach() time.Duration {
	d := w.Every
	if !w.Rolling() {
		d = maxPeriod[w.Period] + time.Hour
	}
	if w.Prev {
		d *= 2
	}
	return d
}
