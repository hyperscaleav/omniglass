package calendar

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// A Timetable is a teaching timetable (#3052, ADR-3052): the class-hour grid a
// teaching space books by, and the days it teaches on. Each block is a run of
// equal periods on the weekdays it names, spelled as a scripted problem
// spells one (50 minutes Monday, Wednesday and
// Friday; 75 Tuesday and Thursday), the first starting at a time of day on the lab's clock and
// each next one after the passing time. The terms are the stretches of the
// year classes run, each from its first to its last day of classes, and a break
// is a stretch inside one with no classes. Every date is a month and a day,
// the same each year, so a lab teaches whatever year it runs in.
//
// A room whose knobs carry one books by period, not by slot: each period of a
// day in session is booked at the knobs' booking rate, and a day out of
// session (a weekend, a break, between terms) holds nothing at all, walk-ins
// included. It is a calendar primitive a manifest declares by name, not a
// scenario's own code: any standard of any scenario may name one.
type Timetable struct {
	Blocks []PeriodBlock `yaml:"blocks" json:"blocks"`
	Terms  []Term        `yaml:"terms" json:"terms"`
	Breaks []Break       `yaml:"breaks,omitempty" json:"breaks,omitempty"`
}

// PeriodBlock is a run of equal periods on the weekdays it names: Periods of
// them, Minutes long, the first at First ("HH:MM" on the lab's clock) and each next one
// Passing minutes after the last ends.
type PeriodBlock struct {
	Days    []string `yaml:"days" json:"days"`
	First   string   `yaml:"first" json:"first"`
	Minutes int      `yaml:"minutes" json:"minutes"`
	Passing int      `yaml:"passing" json:"passing"`
	Periods int      `yaml:"periods" json:"periods"`
}

// Term is a stretch of the year classes run, from its first day of classes
// to its last, both included, each a "MM-DD".
type Term struct {
	Name  string `yaml:"name" json:"name"`
	First string `yaml:"first" json:"first"`
	Last  string `yaml:"last" json:"last"`
}

// Break is a stretch with no classes, From to To, both included, each a
// "MM-DD".
type Break struct {
	Name string `yaml:"name" json:"name"`
	From string `yaml:"from" json:"from"`
	To   string `yaml:"to" json:"to"`
}

// Period is one period of a day: when it starts and ends.
type Period struct{ Start, End time.Time }

// monthDay reads a "MM-DD" as a number that orders through the year (MMDD).
func monthDay(s string) (int, error) {
	t, err := time.Parse("01-02", s)
	if err != nil || t.Format("01-02") != s {
		return 0, fmt.Errorf("%q is not a month and day, MM-DD", s)
	}
	return int(t.Month())*100 + t.Day(), nil
}

// clock reads a "HH:MM" as the time since midnight.
func clock(s string) (time.Duration, error) {
	t, err := time.Parse("15:04", s)
	if err != nil || t.Format("15:04") != s {
		return 0, fmt.Errorf("%q is not a time of day, HH:MM", s)
	}
	return time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute, nil
}

// Validate names the first field that is wrong, as timetable.<field>: a block
// with no known weekday, a start that is no time of day, no length or no
// periods, a weekday two blocks both claim, a date that is no month and day, a
// term that ends before it starts. hours is the knobs' span: every period must
// fall inside it. Pure.
func (t *Timetable) Validate(hours Hours) error {
	if len(t.Blocks) == 0 {
		return fmt.Errorf("timetable.blocks: a timetable needs at least one block of periods")
	}
	if len(t.Terms) == 0 {
		return fmt.Errorf("timetable.terms: a timetable needs at least one term")
	}
	open, closeT := hours.bounds()
	claimed := map[string]int{}
	for i, b := range t.Blocks {
		field := fmt.Sprintf("timetable.blocks[%d]", i)
		if len(b.Days) == 0 {
			return fmt.Errorf("%s.days: a block names no weekday", field)
		}
		for _, d := range b.Days {
			if _, ok := weekdays[d]; !ok {
				return fmt.Errorf("%s.days: %q is not a weekday (monday to sunday, as a scripted problem names one)", field, d)
			}
			if j, dup := claimed[d]; dup {
				return fmt.Errorf("%s.days: %s is block %d's already", field, d, j)
			}
			claimed[d] = i
		}
		first, err := clock(b.First)
		if err != nil {
			return fmt.Errorf("%s.first: %v", field, err)
		}
		switch {
		case b.Minutes < 1:
			return fmt.Errorf("%s.minutes: a period of %d minutes is no period", field, b.Minutes)
		case b.Passing < 0:
			return fmt.Errorf("%s.passing: %d minutes of passing time is below 0", field, b.Passing)
		case b.Periods < 1:
			return fmt.Errorf("%s.periods: a block of %d periods holds none", field, b.Periods)
		}
		last := first + time.Duration(b.Periods-1)*time.Duration(b.Minutes+b.Passing)*time.Minute + time.Duration(b.Minutes)*time.Minute
		if first < open || last > closeT {
			return fmt.Errorf("%s: its periods run %s to %s, outside the hours %d to %d", field, b.First, fmtClock(last), int(open/time.Hour), int(closeT/time.Hour))
		}
	}
	for i, tm := range t.Terms {
		field := fmt.Sprintf("timetable.terms[%d]", i)
		f, err := monthDay(tm.First)
		if err != nil {
			return fmt.Errorf("%s.first: %v", field, err)
		}
		l, err := monthDay(tm.Last)
		if err != nil {
			return fmt.Errorf("%s.last: %v", field, err)
		}
		if l < f {
			return fmt.Errorf("%s: the term ends (%s) before it starts (%s); a term runs within one year", field, tm.Last, tm.First)
		}
	}
	for i, br := range t.Breaks {
		field := fmt.Sprintf("timetable.breaks[%d]", i)
		f, err := monthDay(br.From)
		if err != nil {
			return fmt.Errorf("%s.from: %v", field, err)
		}
		l, err := monthDay(br.To)
		if err != nil {
			return fmt.Errorf("%s.to: %v", field, err)
		}
		if l < f {
			return fmt.Errorf("%s: the break ends (%s) before it starts (%s)", field, br.To, br.From)
		}
	}
	return nil
}

func fmtClock(d time.Duration) string {
	return fmt.Sprintf("%02d:%02d", int(d/time.Hour), int(d%time.Hour/time.Minute))
}

// InSession says whether day (its date in its own zone, UTC for a UTC day) is a day of classes: a weekday a
// block teaches on, inside a term, outside every break. A timetable that does
// not validate is in session on no day.
func (t *Timetable) InSession(day time.Time) bool {
	wd := strings.ToLower(day.Weekday().String())
	taught := false
	for _, b := range t.Blocks {
		for _, d := range b.Days {
			taught = taught || d == wd
		}
	}
	if !taught {
		return false
	}
	md := int(day.Month())*100 + day.Day()
	inTerm := false
	for _, tm := range t.Terms {
		f, err1 := monthDay(tm.First)
		l, err2 := monthDay(tm.Last)
		inTerm = inTerm || (err1 == nil && err2 == nil && md >= f && md <= l)
	}
	if !inTerm {
		return false
	}
	for _, br := range t.Breaks {
		f, err1 := monthDay(br.From)
		l, err2 := monthDay(br.To)
		if err1 == nil && err2 == nil && md >= f && md <= l {
			return false
		}
	}
	return true
}

// Periods is the periods of day's weekday, read on day's own clock (its zone),
// in start order, whether or not
// the day is in session (InSession says that).
func (t *Timetable) Periods(day time.Time) []Period {
	day = midnight(day, day.Location())
	wd := strings.ToLower(day.Weekday().String())
	var out []Period
	for _, b := range t.Blocks {
		on := false
		for _, d := range b.Days {
			on = on || d == wd
		}
		first, err := clock(b.First)
		if !on || err != nil || b.Minutes < 1 {
			continue
		}
		for i := 0; i < b.Periods; i++ {
			start := wall(day, first+time.Duration(i)*time.Duration(b.Minutes+b.Passing)*time.Minute)
			out = append(out, Period{Start: start, End: start.Add(time.Duration(b.Minutes) * time.Minute)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start.Before(out[j].Start) })
	return out
}
