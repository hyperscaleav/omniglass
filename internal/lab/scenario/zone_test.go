package scenario

import (
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/world"
)

// firstTeachingStart is the first booked period of a teaching room of site's
// world on the day starting at day (UTC midnight, widened to a full day on
// each side so the zone's own day is covered), and the room it is in.
func firstTeachingStart(t *testing.T, w *world.World, siteName string, day time.Time) time.Time {
	t.Helper()
	cal := w.Calendar()
	var first time.Time
	for _, s := range w.Sites {
		if s.Name != siteName {
			continue
		}
		for _, r := range s.Rooms {
			if !teaching[r.Standard] {
				continue
			}
			room := calendar.Room{Site: s.Name, Building: r.Building, Room: r.Name}
			for _, e := range cal.Entries(room, day, day.Add(24*time.Hour), calendar.MeetingKinds) {
				if m, ok := e.AsMeeting(); ok && m.Origin == calendar.OriginBooked && (first.IsZero() || m.SlotStart.Before(first)) {
					first = m.SlotStart
				}
			}
		}
	}
	if first.IsZero() {
		t.Fatalf("no teaching meeting on %s", day.Format("2006-01-02"))
	}
	return first
}

// #3219: the university keeps the main campus's clock. A timetable period at
// 08:00 America/Denver books at 15:00 UTC in January and 14:00 UTC in July.
func TestUniversityTimetableRunsOnDenversClockThroughDaylightSaving(t *testing.T) {
	m, cat := university(t)
	if got := m.ZoneOf("main"); got != "America/Denver" {
		t.Fatalf("the university's zone is %q, want America/Denver", got)
	}
	p, err := Resolve(m, cat, 40)
	if err != nil {
		t.Fatal(err)
	}
	w, err := SiteWorld(m, cat, p, "main")
	if err != nil {
		t.Fatal(err)
	}
	if w.Sites[0].TimeZone != "America/Denver" {
		t.Fatalf("the main campus's world carries zone %q", w.Sites[0].TimeZone)
	}
	for _, c := range []struct {
		day  time.Time // a Monday in a term
		hour int
	}{
		{time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC), 15}, // MST
		{time.Date(2027, 4, 5, 0, 0, 0, 0, time.UTC), 14}, // MDT
	} {
		// A Denver Monday starts at 07:00 or 06:00 UTC, inside the UTC day.
		got := firstTeachingStart(t, w, "main", c.day).UTC()
		start := time.Date(got.Year(), got.Month(), got.Day(), c.hour, 0, 0, 0, time.UTC)
		if got.Before(start.Add(-2*time.Minute)) || got.After(start.Add(5*time.Minute)) || got.Weekday() != time.Monday {
			t.Errorf("%s: the first 08:00 Denver period books at %s UTC, want about %02d:00 on the Monday", c.day.Format("2006-01-02"), got.Format("Mon 15:04"), c.hour)
		}
	}
}

// A site's own zone wins over the scenario's: a satellite campus on the west
// coast reads the same 08:00 an hour later by the clock of Denver.
func TestAnArchetypesZoneOverridesTheScenarios(t *testing.T) {
	m, cat := university(t)
	var sat string
	for i := range m.Archetypes {
		if m.Archetypes[i].Name.Name == "satellite" {
			m.Archetypes[i].TimeZone = Ref{Name: "America/Los_Angeles", Line: 1}
			sat = "satellite"
		}
	}
	if sat == "" {
		t.Fatal("no satellite archetype")
	}
	if err := Validate(m, cat); err != nil {
		t.Fatal(err)
	}
	if got := m.ZoneOf("satellite"); got != "America/Los_Angeles" {
		t.Errorf("a satellite's zone is %q, want its own America/Los_Angeles", got)
	}
	if got := m.ZoneOf("main"); got != "America/Denver" {
		t.Errorf("the main campus's zone is %q, want the scenario's America/Denver", got)
	}
	p, err := Resolve(m, cat, 400)
	if err != nil {
		t.Fatal(err)
	}
	var satSite string
	for _, s := range p.Sites {
		if s.Archetype == "satellite" {
			satSite = s.Name
			break
		}
	}
	if satSite == "" {
		t.Fatal("the plan has no satellite site")
	}
	w, err := SiteWorld(m, cat, p, satSite)
	if err != nil {
		t.Fatal(err)
	}
	if w.Sites[0].TimeZone != "America/Los_Angeles" {
		t.Fatalf("the satellite's world carries zone %q, want America/Los_Angeles", w.Sites[0].TimeZone)
	}
	// 08:00 Pacific in January is 16:00 UTC, an hour after Denver's 15:00.
	got := firstTeachingStart(t, w, satSite, time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)).UTC()
	if got.Hour() != 16 {
		t.Errorf("the satellite's first period books at %s UTC, want 16:00 (08:00 Pacific)", got.Format("15:04"))
	}
	// The main campus's world still has Denver's.
	mw, err := SiteWorld(m, cat, p, "main")
	if err != nil {
		t.Fatal(err)
	}
	if mw.Sites[0].TimeZone != "America/Denver" {
		t.Errorf("the main campus's world carries zone %q", mw.Sites[0].TimeZone)
	}
}

// An invalid zone is refused naming its field, at the scenario and at an
// archetype.
func TestAnInvalidTimeZoneIsRefusedWithItsFieldPath(t *testing.T) {
	base := func(top, arch string) string {
		return `name: t
` + top + `standards:
  - name: sign-55
    system_type: sign
    products:
      panel: t-panel-55
      player: t-player
sites: { min: 1, max: 1 }
archetypes:
  - name: a
` + arch + `    headquarters: true
    typical_systems: 1
    buildings: [{ name: b, floors: 1 }]
    systems:
      sign-55: 1
`
	}
	for _, tc := range []struct{ name, yaml, want string }{
		{"scenario", base("time_zone: Mars/Olympus\n", ""), "time_zone: \"Mars/Olympus\" is not an IANA time zone"},
		{"archetype", base("", "    time_zone: Nowhere/City\n"), "archetypes.a.time_zone: \"Nowhere/City\" is not an IANA time zone"},
	} {
		m, err := Parse("t.yaml", []byte(tc.yaml))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		err = Validate(m, fakeCatalog())
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Validate = %v, want it to contain %q", tc.name, err, tc.want)
		}
	}
	for _, good := range []string{"time_zone: America/Denver\n", "time_zone: UTC\n", ""} {
		m, err := Parse("t.yaml", []byte(base(good, "")))
		if err != nil {
			t.Fatal(err)
		}
		if err := Validate(m, fakeCatalog()); err != nil {
			t.Errorf("zone %q is refused: %v", good, err)
		}
	}
}

// Corporate names no place, so it keeps the clock of wherever it runs (#4301):
// a lab started in New York holds its office hours, 08:00 to 18:00, there. Told
// nothing it is UTC, the clock the speed tests' baselines were measured on
// (#2874).
func TestCorporateKeepsTheClockOfWhereItRuns(t *testing.T) {
	m, cat := corporate(t)
	if !m.FollowsHost() {
		t.Fatal("corporate does not follow the computer it runs on")
	}
	if z := m.ZoneOf("headquarters"); z != "UTC" {
		t.Errorf("told no zone, corporate's is %q, want UTC", z)
	}
	ny := m.InZone("America/New_York")
	if ny.FollowsHost() || m.ZoneOf("headquarters") != "UTC" {
		t.Error("placing the lab changed the manifest it came from, or did not settle the zone")
	}
	p, err := Resolve(ny, cat, 20)
	if err != nil {
		t.Fatal(err)
	}
	loc, _ := time.LoadLocation("America/New_York")
	worlds, err := SiteWorlds(ny, cat, p)
	if err != nil {
		t.Fatal(err)
	}
	day := time.Date(2027, 6, 8, 0, 0, 0, 0, loc)
	booked := 0
	for name, w := range worlds {
		cal := w.Calendar()
		for _, site := range w.Sites {
			if site.TimeZone != "America/New_York" {
				t.Errorf("%s: site %s keeps %q", name, site.Name, site.TimeZone)
			}
			for _, r := range site.Rooms {
				for _, e := range cal.Entries(calendar.Room{Site: site.Name, Building: r.Building, Room: r.Name}, day, day.AddDate(0, 0, 1), calendar.MeetingKinds) {
					booked++
					if s, end := e.Start.In(loc), e.End.In(loc); s.Before(day.Add(8*time.Hour-calendar.MaxEarlyStart)) || end.After(day.Add(18*time.Hour)) {
						t.Errorf("%s meets %s to %s New York time, outside 08:00 to 18:00", r.Name, s.Format("15:04"), end.Format("15:04"))
					}
				}
			}
		}
	}
	if booked == 0 {
		t.Fatal("no room meets on a June day in New York")
	}
}

// The university has a place, so it keeps Denver's clock wherever it runs
// unless a run names another.
func TestTheUniversityKeepsItsOwnPlace(t *testing.T) {
	m, err := Shipped("university")
	if err != nil {
		t.Fatal(err)
	}
	if m.FollowsHost() {
		t.Error("the university follows the computer it runs on")
	}
	if z := m.InZone("Europe/Paris").ZoneOf("main"); z != "Europe/Paris" {
		t.Errorf("named another zone, the university keeps %q", z)
	}
}
