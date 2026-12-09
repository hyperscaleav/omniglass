package cli

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/outpost"
)

// The outpost's spool folder and caps (#3413): a flag wins, then its env,
// then the default, which is a folder of the outpost's own under the data
// folder, so two outposts on one machine never share one.
func TestSpoolSettingsComeFromTheFlagThenTheEnvThenTheDefault(t *testing.T) {
	t.Parallel()
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

	got, err := spoolSettingsFrom(spoolFlags{}, "edge-1", env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(".omniglass", "spool", "edge-1"); got.dir != want || got.maxBytes != outpost.DefaultSpoolMaxBytes || got.maxAge != outpost.DefaultSpoolMaxAge {
		t.Fatalf("defaults = %+v, want %s at the default caps", got, want)
	}

	got, err = spoolSettingsFrom(spoolFlags{}, "edge-1", env(map[string]string{"OMNIGLASS_DATA_DIR": "/var/lib/omniglass",
		"OMNIGLASS_OUTPOST_SPOOL_MAX_MIB": "64", "OMNIGLASS_OUTPOST_SPOOL_MAX_AGE": "2h"}))
	if err != nil {
		t.Fatal(err)
	}
	if got.dir != "/var/lib/omniglass/spool/edge-1" || got.maxBytes != 64<<20 || got.maxAge != 2*time.Hour {
		t.Fatalf("from the env = %+v", got)
	}

	got, err = spoolSettingsFrom(spoolFlags{dir: "/srv/spool", dirSet: true, mib: 8, mibSet: true, age: time.Hour, ageSet: true}, "edge-1",
		env(map[string]string{"OMNIGLASS_OUTPOST_SPOOL_DIR": "/elsewhere", "OMNIGLASS_OUTPOST_SPOOL_MAX_MIB": "64"}))
	if err != nil {
		t.Fatal(err)
	}
	if got.dir != "/srv/spool" || got.maxBytes != 8<<20 || got.maxAge != time.Hour {
		t.Fatalf("from the flags = %+v", got)
	}

	if got, _ := spoolSettingsFrom(spoolFlags{}, "edge-1", env(map[string]string{"OMNIGLASS_OUTPOST_SPOOL_DIR": "/elsewhere"})); got.dir != "/elsewhere" {
		t.Fatalf("OMNIGLASS_OUTPOST_SPOOL_DIR is the folder itself, got %s", got.dir)
	}
}

// A cap that cannot work is refused with the reason: no room at all, or an
// age past what the server remembers, after which a batch sent again could
// land twice.
func TestSpoolSettingsRefuseACapThatCannotWork(t *testing.T) {
	t.Parallel()
	none := func(string) string { return "" }
	for _, c := range []struct {
		flags spoolFlags
		want  string
	}{
		{spoolFlags{mib: 0, mibSet: true}, "at least 1"},
		{spoolFlags{age: 0, ageSet: true}, "longer than zero"},
		{spoolFlags{age: 21 * time.Hour, ageSet: true}, "at most 20h"},
	} {
		if _, err := spoolSettingsFrom(c.flags, "edge-1", none); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: err = %v, want it to say %q", c.flags, err, c.want)
		}
	}
	if _, err := spoolSettingsFrom(spoolFlags{}, "edge-1", func(k string) string {
		if k == "OMNIGLASS_OUTPOST_SPOOL_MAX_AGE" {
			return "soon"
		}
		return ""
	}); err == nil || !strings.Contains(err.Error(), "OMNIGLASS_OUTPOST_SPOOL_MAX_AGE") {
		t.Errorf("a bad env value = %v, want it named", err)
	}
}
