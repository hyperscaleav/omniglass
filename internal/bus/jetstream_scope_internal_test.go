package bus

import (
	"os"
	"path/filepath"
	"testing"
)

// JetStream runs for one job only (#3302): draining the stream an earlier
// release left in the store. A store holds that stream when its directory for
// the stream is there, under whichever account the stream was made in.
func TestAStoreHoldsAnEarlierReleasesStreamOnlyWhenItsDirectoryIs(t *testing.T) {
	made := func(parts ...string) string {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(append([]string{dir}, parts...)...), 0o755); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	for _, c := range []struct {
		name string
		dir  string
		want bool
	}{
		{"no directory named", "", false},
		{"a directory that does not exist", filepath.Join(t.TempDir(), "missing"), false},
		{"an empty store", t.TempDir(), false},
		{"a store whose JetStream holds no stream", made("jetstream", "$G", "streams"), false},
		{"a store holding some other stream", made("jetstream", "$G", "streams", "OG_OTHER"), false},
		{"a store holding the telemetry stream", made("jetstream", "$G", "streams", telemetryStream), true},
		{"the telemetry stream under another account", made("jetstream", "ACC", "streams", telemetryStream), true},
	} {
		if got := holdsLegacyStream(c.dir); got != c.want {
			t.Errorf("%s: holdsLegacyStream = %v, want %v", c.name, got, c.want)
		}
	}
}
