package simoutpost

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/impair"
)

// platformReads is what the platform says of the branch: each listed
// component's connection by id, and when it last saw each.
func platformReads(t *testing.T, platform *sim.Component) (connected map[string]bool, seen map[string]string) {
	t.Helper()
	var list struct {
		Components []struct {
			ID        string `json:"device_id"`
			Connected bool   `json:"connected_to_management"`
			Seen      string `json:"last_online"`
		} `json:"devices"`
	}
	_, body := platformCall(t, platform, http.MethodGet, "/api/devices", "")
	if err := json.Unmarshal([]byte(body), &list); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	connected, seen = map[string]bool{}, map[string]string{}
	for _, d := range list.Components {
		connected[d.ID], seen[d.ID] = d.Connected, d.Seen
	}
	return connected, seen
}

// An operator's unplug is held by the simulator that serves the component, and
// a platform at another site reads it from there (#4014).
func TestAPlatformReadsAnUnplugAnotherSimulatorHolds(t *testing.T) {
	hq, branch := twoSites(t)
	srv := httptest.NewServer(peerHandler(branch, "lab-peer-token"))
	defer srv.Close()
	at := time.Date(2026, 3, 4, 9, 0, 0, 0, time.UTC)
	reachPeers(hq, func(string) string { return srv.URL }, "lab-peer-token", func() time.Time { return at })
	platform := componentNamed(t, hq, "ucc-hq")
	arb := branch.Arbiter()
	unplug := func(ids ...string) {
		t.Helper()
		wants := map[string]sim.Want{}
		for _, id := range ids {
			wants[id] = sim.Want{Impairment: impair.Impairment{Unplugged: true}, Since: at}
		}
		arb.Set(operatorSource, wants)
		if _, errs := arb.Settle(branch.Components()); len(errs) > 0 {
			t.Fatal(errs)
		}
		at = at.Add(2 * peerHeld)
	}
	since := at.Format(time.RFC3339)

	unplug("panel")
	connected, seen := platformReads(t, platform)
	if connected["dev-panel"] || !connected["dev-bar"] {
		t.Errorf("connected = %v, want only the panel down", connected)
	}
	if seen["dev-panel"] != since {
		t.Errorf("the panel was last seen %s, want %s", seen["dev-panel"], since)
	}
	unplug("bar")
	connected, _ = platformReads(t, platform)
	if connected["dev-bar"] || !connected["dev-panel"] {
		t.Errorf("connected = %v, want only the bar down", connected)
	}

	unplug()
	connected, _ = platformReads(t, platform)
	if !connected["dev-bar"] || !connected["dev-panel"] {
		t.Errorf("plugged back in: connected = %v", connected)
	}
}

// A simulator from a build before #4014 sends no unplugs: its components read
// connected, and the platform still manages them.
func TestAPlatformReadsASimulatorThatSendsNoUnplugs(t *testing.T) {
	hq, _ := twoSites(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"components":{"branch-r1-bar-1":{"volume":0.5},"branch-r1-panel-1":{}}}`))
	}))
	defer srv.Close()
	reachPeers(hq, func(string) string { return srv.URL }, "lab-peer-token", time.Now)
	platform := componentNamed(t, hq, "ucc-hq")
	connected, _ := platformReads(t, platform)
	if !connected["dev-bar"] || !connected["dev-panel"] {
		t.Errorf("connected = %v, want both", connected)
	}
	if _, body := platformCall(t, platform, http.MethodGet, "/api/devices/volumes", ""); !strings.Contains(body, `"volume": 50`) {
		t.Errorf("volumes = %s, want the bar at 50", body)
	}
}
