package component

import (
	"os"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/sim/component/kestrelvroom"
	"github.com/hyperscaleav/omniglass/sim/component/meridianextender"
	"github.com/hyperscaleav/omniglass/sim/profile"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/spec/spectest"
)

var moveBodies = []string{"", "{}", "[]", "not json", `{"volume":33}`, `{"volume":33.5}`, `{"volume":"41"}`, `{"volume":"loud"}`, `{"volume":true}`, `{"mute":true}`, `{"mute":"false"}`,
	`{"mute":"no"}`, `{"camera_on":false}`, `{"power":"standby"}`, `{"power":"off"}`, `{"power":"x"}`, `{"power":"on"}`,
	`{"id":"c9001","participants":3}`, `{"id":"c9002"}`, `{"id":"bad id","participants":99}`, `{"id":"c1","participants":"7"}`, `{"id":9001,"participants":0}`,
	`{"id":"007","participants":""}`, `{"id":"1e5","participants":false}`, `{"id":"true","participants":2.5}`, `{"id":"null"}`, `{"id":"<a>&"}`}

// The Go families and the profiles that replace them, side by side.
func TestTheProfilesAnswerAsTheGoFamiliesDid(t *testing.T) {
	for _, c := range []struct {
		file, product string
		want          spec.Spec
	}{
		{"meridian-extender", "meridian-xl-1", meridianextender.Spec()}, {"kestrel-bar", "kestrel-vroom", kestrelvroom.Spec()},
	} {
		dir := os.Getenv("PROFILE_DIR")
		if dir == "" {
			dir = "../../internal/labcatalog/profiles"
		}
		data, err := os.ReadFile(dir + "/" + c.file + ".yaml")
		if err != nil {
			t.Fatal(err)
		}
		got, err := profile.Load(c.file+".yaml", data)
		if err != nil {
			t.Fatal(err)
		}
		r := spectest.Replay(c.want, got, c.product, moveBodies)
		t.Logf("%s: %d checks, %d ticks, %d events, %d different; layout %v; notes %v", c.file, r.Checks, r.Ticks, r.Events, len(r.Differences), r.Layouts, r.Notes)
		if r.Checks < 12_000 || r.Ticks < 11_000 {
			t.Errorf("%s: the run was too small to prove anything", c.file)
		}
		for i, d := range r.Differences {
			// The one listed difference: the older reply to a body that is not an
			// object named the id it could not find in it.
			if strings.Contains(d.What, "POST /api/call/dial []") || strings.Contains(d.What, "POST /api/call/dial not json") {
				continue
			}
			if i < 12 {
				t.Errorf("%s: %s", c.file, d)
			}
		}
	}
}
