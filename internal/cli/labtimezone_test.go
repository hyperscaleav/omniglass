package cli

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/lab"
	labscenario "github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/sim/world"
)

// A lab whose scenario names no place keeps this computer's zone, one that does
// keeps its own, and a run may name another for either (#4301).
func TestLabRunSettlesTheTimeZone(t *testing.T) {
	for _, tc := range []struct {
		name, scenario, flag, env, tz string
		want                          string
		named                         bool
	}{
		{"corporate keeps this computer's", "corporate", "", "", "America/New_York", "America/New_York", false},
		{"the university keeps its own", "university", "", "", "America/New_York", "America/Denver", false},
		{"a flag names one", "corporate", "Europe/Paris", "Asia/Tokyo", "America/New_York", "Europe/Paris", true},
		{"the variable names one", "corporate", "", "UTC", "America/New_York", "UTC", false},
		{"the university on this computer's", "university", "local", "", "America/New_York", "America/New_York", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TZ", tc.tz)
			t.Setenv(lab.TimeZoneEnv, tc.env)
			var got lab.Config
			f := labFlags{scenario: tc.scenario, listen: lab.DefaultListen, project: lab.DefaultProject, timeZone: tc.flag,
				start: func(_ context.Context, _ io.Writer, cfg lab.Config) error { got = cfg; return nil }}
			if err := runLab(context.Background(), io.Discard, "test", f); err != nil {
				t.Fatal(err)
			}
			if got.TimeZone != tc.want || got.TimeZoneNamed != tc.named {
				t.Errorf("the lab keeps %q (named %v), want %q (%v)", got.TimeZone, got.TimeZoneNamed, tc.want, tc.named)
			}
		})
	}
}

func TestLabRunRefusesATimeZoneThatIsNone(t *testing.T) {
	f := labFlags{scenario: "corporate", listen: lab.DefaultListen, project: lab.DefaultProject, timeZone: "Mars/Olympus"}
	if err := runLab(context.Background(), io.Discard, "test", f); err == nil || !strings.Contains(err.Error(), "--time-zone") {
		t.Errorf("a zone that is none: %v, want a refusal naming --time-zone", err)
	}
	f.scenario, f.timeZone = lab.EmptyScenario, "UTC"
	if err := runLab(context.Background(), io.Discard, "test", f); err == nil || !strings.Contains(err.Error(), "no rooms") {
		t.Errorf("a zone for the empty install: %v, want a refusal", err)
	}
}

// The seed writes the zone it is handed into every site's world, which is what
// that site's outpost and the server read.
func TestTheSeedWritesTheZoneIntoEverySitesWorld(t *testing.T) {
	t.Setenv(lab.TimeZoneEnv, "America/New_York")
	dir := t.TempDir()
	if err := writeLabWorlds("corporate", 20, false, dir); err != nil {
		t.Fatal(err)
	}
	plan := corporateScalePlan(t, 20)
	for _, site := range plan.Sites {
		w, err := world.Load(filepath.Join(dir, labscenario.SiteOutpost(site.Name)+".json"))
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range w.Sites {
			if s.TimeZone != "America/New_York" {
				t.Errorf("%s's outpost reads %s on %q", site.Name, s.Name, s.TimeZone)
			}
		}
	}
	t.Setenv(lab.TimeZoneEnv, "Mars/Olympus")
	if err := writeLabWorlds("corporate", 20, false, dir); err == nil {
		t.Error("a zone that is none was written")
	}
}
