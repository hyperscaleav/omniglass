package sim

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/sim/surface"
	"github.com/hyperscaleav/omniglass/sim/world"
)

// manageRig is a UCC platform over a world of one system whose codec the
// platform lists, both served by one engine, so the platform can act on it.
func manageRig(t *testing.T) (e *Engine, platform, codec *Component, id string) {
	t.Helper()
	e = shippedEngine(t)
	w := &world.World{Version: world.Version}
	r := world.Room{Name: "r1", Building: "tower", System: "hq-r1"}
	r.Components = []world.Component{{Name: "hq-r1-codec-1", Slot: "codec", ID: "dev-codec-1", Product: "kestrel-relay-c1", Platform: "codec", Firmware: "2.7.3"}}
	w.Sites = []world.Site{{Name: "hq", Rooms: []world.Room{r}}}
	w.Services = []world.Service{{Name: "ucc-hq", Profile: "ucc-platform", Webhook: true,
		Covers: []world.Cover{{System: "hq-r1", Site: "hq", Building: "tower", Room: "r1"}}}}
	e.SetWorld(w)
	snaps := []ComponentSnapshot{
		{ComponentID: "ucc-hq", Hostname: "ucc-hq", LoopbackIP: "127.0.0.1", ProfileName: "ucc-platform", Version: 1},
		{ComponentID: "codec-1", Hostname: "hq-r1-codec-1", LoopbackIP: "127.0.0.2", ProfileName: "kestrel-relay", Product: "kestrel-relay-c1", Version: 1},
	}
	if err := e.LoadComponents(snaps); err != nil {
		t.Fatal(err)
	}
	return e, e.byHostname("ucc-hq"), e.byHostname("hq-r1-codec-1"), "dev-codec-1"
}

func uccPost(d *Component, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	req.Header.Set("X-UCC-Token", "ucc-lab-token")
	req.Header.Set("Content-Type", "application/json")
	d.ServeHTTP(rec, req)
	return rec
}

// A volume set on the platform reaches the codec it lists, and the platform's
// volumes list then reads what the codec holds.
func TestAVolumeSetOnThePlatformReachesTheCodec(t *testing.T) {
	_, platform, codec, id := manageRig(t)
	if rec := uccPost(platform, "/api/devices/"+id+"/volume", `{"volume": 80}`); rec.Code != 200 {
		t.Fatalf("set volume: %d %s", rec.Code, rec.Body)
	}
	if got := codec.ReadPath("status.audio.volume"); got != 0.8 {
		t.Fatalf("the codec holds %v, want 0.8", got)
	}
	var doc struct {
		Volumes []struct {
			ID     string  `json:"device_id"`
			Volume float64 `json:"volume"`
		} `json:"volumes"`
	}
	if err := json.Unmarshal(uccCall(t, platform, http.MethodGet, "/api/devices/volumes", ""), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Volumes) != 1 || doc.Volumes[0].ID != id || doc.Volumes[0].Volume != 80 {
		t.Errorf("volumes = %+v", doc.Volumes)
	}
	if rec := uccPost(platform, "/api/devices/nobody/volume", `{"volume": 10}`); rec.Code != 404 {
		t.Errorf("an id nobody lists: %d", rec.Code)
	}
}

// A codec that has hung is wanted dark under the hang source, and a reboot
// sent through the platform lets it go, though the fault is still planted.
func TestARebootThroughThePlatformClearsAHungCodec(t *testing.T) {
	e, platform, codec, id := manageRig(t)
	if len(e.hangWants(time.Now())) != 0 {
		t.Fatal("a healthy codec is wanted dark")
	}
	if err := codec.WritePath("test", "status.sim.hang", "stuck"); err != nil {
		t.Fatal(err)
	}
	want := e.hangWants(time.Now())
	if !want["codec-1"].Impairment.Unplugged || len(want) != 1 {
		t.Fatalf("a hung codec is not wanted dark: %+v", want)
	}
	// Settling puts it in the arbiter's resolved network, dark.
	e.Arbiter().Settle(e.Components())
	if !e.Arbiter().Resolved()["codec-1"].Unplugged {
		t.Error("after a settle the hung codec is not unplugged")
	}
	if !e.CanHang() {
		t.Error("the engine does not know a component can hang")
	}
	if rec := uccPost(platform, "/api/devices/"+id+"/reboot", `{}`); rec.Code != 200 {
		t.Fatalf("reboot: %d %s", rec.Code, rec.Body)
	}
	if want := e.hangWants(time.Now()); len(want) != 0 {
		t.Fatalf("a rebooted codec is still wanted dark: %+v", want)
	}
	e.Arbiter().Settle(e.Components())
	if e.Arbiter().Resolved()["codec-1"].Unplugged {
		t.Error("after a reboot and a settle the codec is still unplugged")
	}
	if codec.ReadPath("status.sim.hang") != "stuck" {
		t.Error("the reboot undid the planted fault; it should only end the hang")
	}
}

// Every kind of component the platform lists can be rebooted through it, and a
// bar's volume set (#3760): a match makes the platform manage all it lists.
func TestThePlatformManagesABarAndItsPanels(t *testing.T) {
	for product, profile := range map[string]string{"kestrel-vroom": "kestrel-bar", "newtron-panel-7": "newtron-panel", "newtron-slate-5": "newtron-slate"} {
		e := shippedEngine(t)
		w := &world.World{Version: world.Version}
		r := world.Room{Name: "r1", Building: "tower", System: "hq-r1", Components: []world.Component{{Name: "hq-r1-x-1", Slot: "x", ID: "dev-x", Product: product, Platform: "bar"}}}
		w.Sites = []world.Site{{Name: "hq", Rooms: []world.Room{r}}}
		w.Services = []world.Service{{Name: "ucc-hq", Profile: "ucc-platform", Covers: []world.Cover{{System: "hq-r1", Site: "hq", Building: "tower", Room: "r1"}}}}
		e.SetWorld(w)
		if err := e.LoadComponents([]ComponentSnapshot{
			{ComponentID: "ucc-hq", Hostname: "ucc-hq", LoopbackIP: "127.0.0.1", ProfileName: "ucc-platform", Version: 1},
			{ComponentID: "x", Hostname: "hq-r1-x-1", LoopbackIP: "127.0.0.2", ProfileName: profile, Product: product, Version: 1},
		}); err != nil {
			t.Fatal(err)
		}
		platform, x := e.byHostname("ucc-hq"), e.byHostname("hq-r1-x-1")
		if err := (goComponent{x}).WriteMany(surface.Change{Path: "status.device.boot_epoch", Value: int64(5)}); err != nil {
			t.Fatal(err)
		}
		if rec := uccPost(platform, "/api/devices/dev-x/reboot", "{}"); rec.Code != 200 || x.ReadPath("status.device.boot_epoch") == int64(5) {
			t.Errorf("%s: reboot answered %d %s, booted at %v", product, rec.Code, rec.Body, x.ReadPath("status.device.boot_epoch"))
		}
		rec := uccPost(platform, "/api/devices/dev-x/volume", `{"volume": 35}`)
		if product == "kestrel-vroom" {
			if rec.Code != 200 || x.ReadPath("status.audio.volume") != int64(35) {
				t.Errorf("the bar's volume answered %d %s and holds %v", rec.Code, rec.Body, x.ReadPath("status.audio.volume"))
			}
		} else if rec.Code != 409 {
			t.Errorf("%s has no volume and answered %d", product, rec.Code)
		}
	}
}
