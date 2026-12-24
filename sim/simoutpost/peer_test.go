package simoutpost

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/nettest"
	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/simtest/shipped"
	"github.com/hyperscaleav/omniglass/sim/world"
)

// twoSites is a lab's shape (#3984): the headquarters simulator serves a UCC
// platform and no component of the branch, and the branch simulator serves the
// branch's bar and panel, which the platform lists.
func twoSites(t *testing.T) (hq, branch *sim.Engine) {
	t.Helper()
	room := world.Room{Name: "r1", Building: "shop", System: "branch-r1", Components: []world.Component{
		{Name: "branch-r1-bar-1", Slot: "bar", ID: "dev-bar", Product: "kestrel-vroom", Platform: "bar"},
		{Name: "branch-r1-panel-1", Slot: "panel", ID: "dev-panel", Product: "newtron-panel-7", Platform: "panel"},
	}}
	platform := world.Service{Name: "ucc-hq", Profile: "ucc-platform",
		Covers: []world.Cover{{System: "branch-r1", Site: "branch", Building: "shop", Room: "r1"}}}

	load := func(site world.Site, snaps ...sim.ComponentSnapshot) *sim.Engine {
		e := sim.NewEngineOver(shipped.Catalog(t))
		e.SetWorld(&world.World{Version: world.Version, Sites: []world.Site{site}, Services: []world.Service{platform}})
		if err := e.LoadComponents(snaps); err != nil {
			t.Fatal(err)
		}
		return e
	}
	hq = load(world.Site{Name: "branch", Outpost: "edge-branch", Rooms: []world.Room{room}},
		sim.ComponentSnapshot{ComponentID: "ucc", Hostname: "ucc-hq", LoopbackIP: "127.0.0.1", ProfileName: "ucc-platform", Version: 1})
	branch = load(world.Site{Name: "branch", Rooms: []world.Room{room}},
		sim.ComponentSnapshot{ComponentID: "bar", Hostname: "branch-r1-bar-1", LoopbackIP: "127.0.0.2", ProfileName: "kestrel-bar", Product: "kestrel-vroom", Version: 1},
		sim.ComponentSnapshot{ComponentID: "panel", Hostname: "branch-r1-panel-1", LoopbackIP: "127.0.0.3", ProfileName: "newtron-panel", Product: "newtron-panel-7", Version: 1})
	return hq, branch
}

func componentNamed(t *testing.T, e *sim.Engine, hostname string) *sim.Component {
	t.Helper()
	for _, c := range e.Components() {
		if c.Hostname == hostname {
			return c
		}
	}
	t.Fatalf("no component %s", hostname)
	return nil
}

func platformCall(t *testing.T, platform *sim.Component, method, path, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("X-UCC-Token", "ucc-lab-token")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	platform.ServeHTTP(rec, req)
	got, _ := io.ReadAll(rec.Body)
	return rec.Code, string(got)
}

// A platform acts on a component another simulator of the lab serves as on one
// of its own.
func TestAPlatformManagesAComponentAnotherSimulatorServes(t *testing.T) {
	hq, branch := twoSites(t)
	srv := httptest.NewServer(peerHandler(branch, "lab-peer-token"))
	defer srv.Close()
	hq.SetRemoteManaged(remoteManaged(func(outpost string) string {
		if outpost != "edge-branch" {
			t.Errorf("asked %q, want the outpost that serves the branch", outpost)
		}
		return srv.URL
	}, "lab-peer-token"))
	platform := componentNamed(t, hq, "ucc-hq")
	bar, panel := componentNamed(t, branch, "branch-r1-bar-1"), componentNamed(t, branch, "branch-r1-panel-1")

	const boot = "status.device.boot_epoch"
	// Booted long ago, so a restart shows even within the same second.
	before := int64(5)
	if err := panel.WritePath("test", boot, "5"); err != nil {
		t.Fatal(err)
	}
	if code, body := platformCall(t, platform, http.MethodPost, "/api/devices/dev-panel/reboot", "{}"); code != 200 {
		t.Fatalf("reboot a panel at the branch: %d %s", code, body)
	}
	if panel.ReadPath(boot) == before {
		t.Errorf("the panel did not restart: booted at %v", before)
	}

	code, body := platformCall(t, platform, http.MethodPost, "/api/devices/dev-bar/volume", `{"volume": 35}`)
	if code != 200 || !strings.Contains(body, `"volume": 35`) {
		t.Fatalf("set a volume at the branch: %d %s", code, body)
	}
	if got := bar.ReadPath("status.audio.volume"); got != int64(35) {
		t.Errorf("the bar holds %v, want 35", got)
	}
	var doc struct {
		Volumes []struct {
			ID     string  `json:"device_id"`
			Volume float64 `json:"volume"`
		} `json:"volumes"`
	}
	_, body = platformCall(t, platform, http.MethodGet, "/api/devices/volumes", "")
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Volumes) != 1 || doc.Volumes[0].ID != "dev-bar" || doc.Volumes[0].Volume != 35 {
		t.Errorf("volumes = %+v, want the bar at 35", doc.Volumes)
	}

	if code, body := platformCall(t, platform, http.MethodPost, "/api/devices/dev-panel/volume", `{"volume": 10}`); code != 409 || !strings.Contains(body, "has no volume") {
		t.Errorf("a panel has no volume: %d %s", code, body)
	}
	if code, _ := platformCall(t, platform, http.MethodPost, "/api/devices/nobody/reboot", "{}"); code != 404 {
		t.Errorf("an id the platform does not list: %d, want 404", code)
	}
}

// A simulator that cannot be asked leaves its components unreachable, and one
// that does not send the lab's token is refused.
func TestAPlatformCannotReachASimulatorThatDoesNotAnswer(t *testing.T) {
	for name, tc := range map[string]struct {
		token string
		down  bool
	}{"down": {"lab-peer-token", true}, "wrong token": {"other", false}} {
		t.Run(name, func(t *testing.T) {
			hq, branch := twoSites(t)
			srv := httptest.NewServer(peerHandler(branch, "lab-peer-token"))
			defer srv.Close()
			url := srv.URL
			if tc.down {
				url = "http://" + nettest.RefusedAddr(t)
			}
			hq.SetRemoteManaged(remoteManaged(func(string) string { return url }, tc.token))
			code, body := platformCall(t, componentNamed(t, hq, "ucc-hq"), http.MethodPost, "/api/devices/dev-panel/reboot", "{}")
			if code != 409 || !strings.Contains(body, "cannot reach") {
				t.Errorf("reboot: %d %s, want 409 cannot reach", code, body)
			}
		})
	}
}
