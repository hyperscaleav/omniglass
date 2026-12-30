package calendar

import (
	"fmt"
	"sync"
	"time"

	// A lab reads its calendar in an IANA zone: carry the zone database, so a
	// host (or a distroless image) with none still resolves one (#3219).
	_ "time/tzdata"
)

// zones caches the zones read, by name: time.LoadLocation reads the database
// on every call, and the calendar asks for a day's zone once per day it draws.
var zones sync.Map

// LoadZone is the zone an IANA name (America/Denver) names, and UTC for the
// empty name, which is how a lab with no declared zone has always run. A name
// the database does not know is an error that says so. Daylight saving is the
// zone's own: a wall-clock time is read in the zone on the day asked for.
func LoadZone(name string) (*time.Location, error) {
	if name == "" {
		return time.UTC, nil
	}
	if v, ok := zones.Load(name); ok {
		return v.(*time.Location), nil
	}
	loc, err := time.LoadLocation(name)
	if err != nil || loc == time.Local { // "Local" is whoever asks, never one place
		return nil, fmt.Errorf("%q is not an IANA time zone like America/Denver", name)
	}
	zones.Store(name, loc)
	return loc, nil
}

// zoneOf is the zone of a name already validated, UTC when it is not one (a
// calendar of invalid knobs draws nothing, so this is never the way out of a
// bad name).
func zoneOf(name string) *time.Location {
	loc, err := LoadZone(name)
	if err != nil {
		return time.UTC
	}
	return loc
}

// wall is the wall-clock time d after midnight of day's date, read in day's
// own zone, so 08:00 is 08:00 on the clock of that day whatever the zone's
// offset is then. A d of 24 hours is the next midnight.
func wall(day time.Time, d time.Duration) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), int(d/time.Hour), int(d%time.Hour/time.Minute), 0, 0, day.Location())
}

// midnight is the start of t's date in loc.
func midnight(t time.Time, loc *time.Location) time.Time {
	t = t.In(loc)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
}

// nextDay is the midnight after day's, in day's zone (a day is 23 or 25 hours
// long where the clocks change).
func nextDay(day time.Time) time.Time { return wall(day, 24*time.Hour) }

// minuteOfDay is t's wall-clock minutes since midnight in its own zone, and
// whether it falls on a whole minute.
func minuteOfDay(t time.Time) (int, bool) {
	return t.Hour()*60 + t.Minute(), t.Second() == 0 && t.Nanosecond() == 0
}
