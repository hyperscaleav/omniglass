package lab

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// The zone a computer keeps is read from what names it, in the order a program
// there would: TZ, the zone file its clock links to, then the name Debian
// writes. A computer that names none is matched by its offset, and says so.
func TestHostZone(t *testing.T) {
	none := func(string) (string, error) { return "", errors.New("no such file") }
	give := func(v string) func(string) (string, error) { return func(string) (string, error) { return v, nil } }
	denver := time.Date(2027, 1, 5, 12, 0, 0, 0, time.FixedZone("MST", -7*3600))
	india := time.Date(2027, 1, 5, 12, 0, 0, 0, time.FixedZone("IST", 5*3600+1800))
	for _, tc := range []struct {
		name string
		h    ZoneHost
		want string
		note bool
	}{
		{"TZ names it", ZoneHost{TZ: "America/New_York", Readlink: give("/usr/share/zoneinfo/UTC"), ReadFile: none, Now: denver}, "America/New_York", false},
		{"TZ with a colon", ZoneHost{TZ: ":Europe/Paris", Readlink: none, ReadFile: none, Now: denver}, "Europe/Paris", false},
		{"TZ as a file", ZoneHost{TZ: "/usr/share/zoneinfo/Asia/Tokyo", Readlink: none, ReadFile: none, Now: denver}, "Asia/Tokyo", false},
		{"TZ that is a rule is not a name", ZoneHost{TZ: "EST5EDT,M3.2.0,M11.1.0", Readlink: give("../usr/share/zoneinfo/America/Chicago"), ReadFile: none, Now: denver}, "America/Chicago", false},
		{"Linux's link", ZoneHost{Readlink: give("/usr/share/zoneinfo/America/Denver"), ReadFile: none, Now: denver}, "America/Denver", false},
		{"a Mac's link", ZoneHost{Readlink: give("/var/db/timezone/zoneinfo/America/Los_Angeles"), ReadFile: none, Now: denver}, "America/Los_Angeles", false},
		{"Debian's file", ZoneHost{Readlink: none, ReadFile: give("Europe/Berlin\n"), Now: denver}, "Europe/Berlin", false},
		{"only an offset", ZoneHost{Readlink: none, ReadFile: none, Now: denver}, "Etc/GMT+7", true},
		{"an offset of a half hour", ZoneHost{Readlink: none, ReadFile: none, Now: india}, "UTC", true},
		{"London in winter, on UTC's hour but not UTC", ZoneHost{Readlink: none, ReadFile: none, Now: denver.In(time.FixedZone("GMT", 0))}, "UTC", true},
		{"UTC", ZoneHost{Readlink: none, ReadFile: none, Now: denver.UTC()}, "UTC", false},
	} {
		got, note := tc.h.Zone()
		if got != tc.want || (note != "") != tc.note {
			t.Errorf("%s: %q, note %q; want %q, a note %v", tc.name, got, note, tc.want, tc.note)
		}
	}
}

// A scale lab hands its seed the zone its rooms keep, in a variable, so an
// image from before the zone could be chosen still starts.
func TestPlanHandsTheSeedTheTimeZone(t *testing.T) {
	o := scaleOptions()
	s, err := Plan(o)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(s.Seed.Env, func(e string) bool { return strings.HasPrefix(e, TimeZoneEnv+"=") }) {
		t.Errorf("a lab told no zone hands its seed one: %v", s.Seed.Env)
	}
	o.TimeZone = "America/New_York"
	if s, err = Plan(o); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(s.Seed.Env, TimeZoneEnv+"=America/New_York") {
		t.Errorf("the seed's environment has no zone: %v", s.Seed.Env)
	}
	if slices.Contains(s.Seed.Cmd, "--time-zone") {
		t.Errorf("the seed is handed a flag an older image refuses: %v", s.Seed.Cmd)
	}
}

// The command that brings a lab back names the zone only when the run did: a
// lab on its computer's own zone finds it again.
func TestRestartCommandKeepsANamedTimeZone(t *testing.T) {
	o := scaleOptions()
	o.TimeZone = "America/New_York"
	if got := RestartCommand(o); strings.Contains(got, "time-zone") {
		t.Errorf("%q names a zone the run did not", got)
	}
	o.TimeZoneNamed = true
	if got := RestartCommand(o); !strings.HasSuffix(got, " --time-zone America/New_York") {
		t.Errorf("%q drops the zone the run named", got)
	}
}
