package lab

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/sim/calendar"
)

// TimeZoneEnv names one zone for every site of a scale lab (#4301), in place of
// the sites' own: `lab run` reads it when --time-zone is omitted, and hands the
// zone to the seed in it. It is a variable for the seed so an image from before it existed still
// starts, in the zones it always kept.
const TimeZoneEnv = "OMNIGLASS_LAB_TIME_ZONE"

// LocalZone is how a run names the zone of the computer it runs on.
const LocalZone = "local"

// ZoneHost is what a computer says about its own time zone.
type ZoneHost struct {
	// TZ is the TZ variable.
	TZ string
	// Readlink and ReadFile read the computer's files.
	Readlink func(string) (string, error)
	ReadFile func(string) (string, error)
	// Now is the computer's clock, whose offset is the last resort.
	Now time.Time
}

// ThisHost is this computer's; tz is its TZ variable.
func ThisHost(tz string) ZoneHost {
	return ZoneHost{TZ: tz, Readlink: os.Readlink, Now: time.Now(), ReadFile: func(p string) (string, error) {
		b, err := os.ReadFile(p)
		return string(b), err
	}}
}

// Zone is the IANA zone the computer keeps, and a note when it could only be
// matched by its offset from UTC (a computer that names no zone, as Windows
// does not in these terms): such a lab does not follow daylight saving. Pure
// over what it is handed.
func (h ZoneHost) Zone() (zone, note string) {
	names := []string{strings.TrimPrefix(h.TZ, ":")}
	if link, err := h.Readlink("/etc/localtime"); err == nil {
		names = append(names, link)
	}
	if name, err := h.ReadFile("/etc/timezone"); err == nil {
		names = append(names, name)
	}
	for _, name := range names {
		name = strings.TrimSpace(name)
		if _, after, ok := strings.Cut(name, "zoneinfo/"); ok {
			name = after
		}
		if name == "" {
			continue
		}
		if _, err := calendar.LoadZone(name); err == nil {
			return name, ""
		}
	}
	abbreviation, offset := h.Now.Zone()
	if offset == 0 && abbreviation == "UTC" {
		return "UTC", ""
	}
	if offset != 0 && offset%3600 == 0 {
		// Etc zones count hours behind UTC: Etc/GMT+7 is UTC-07:00.
		name := fmt.Sprintf("Etc/GMT%+d", -offset/3600)
		if _, err := calendar.LoadZone(name); err == nil {
			return name, "this computer does not say which time zone it keeps, so the lab keeps its hour today and will not follow a clock change; name one with --time-zone"
		}
	}
	return "UTC", "this computer does not say which time zone it keeps, so the lab keeps UTC; name one with --time-zone"
}
