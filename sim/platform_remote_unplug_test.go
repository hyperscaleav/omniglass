package sim

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/sim/impair"
	"github.com/hyperscaleav/omniglass/sim/world"
)

// The platform's rooms list reads offline while another simulator holds the
// room's codec unplugged, and not once it lets go (#4014).
func TestARoomReadsOfflineWhileAnotherSimulatorHoldsItsCodec(t *testing.T) {
	w := &world.World{Version: world.Version}
	room := world.Room{Name: "r1", Building: "shop", System: "branch-r1", Components: []world.Component{
		{Name: "branch-r1-codec-1", Slot: "codec", ID: "dev-codec", Product: "kestrel-relay-c1", Platform: "codec"},
	}}
	w.Sites = []world.Site{{Name: "branch", Outpost: "edge-branch", Rooms: []world.Room{room}}}
	w.Services = []world.Service{{Name: "ucc-hq", Profile: "ucc-platform",
		Covers: []world.Cover{{System: "branch-r1", Site: "branch", Building: "shop", Room: "r1"}}}}
	load := func(snap ComponentSnapshot) *Engine {
		e := shippedEngine(t)
		e.SetWorld(w)
		if err := e.LoadComponents([]ComponentSnapshot{snap}); err != nil {
			t.Fatal(err)
		}
		return e
	}
	hq := load(ComponentSnapshot{ComponentID: "ucc", Hostname: "ucc-hq", LoopbackIP: "127.0.0.1", ProfileName: "ucc-platform", Version: 1})
	branch := load(ComponentSnapshot{ComponentID: "codec", Hostname: "branch-r1-codec-1", LoopbackIP: "127.0.0.2", ProfileName: "kestrel-relay", Product: "kestrel-relay-c1", Version: 1})
	hq.SetRemoteUnplugged(func(_, component string) (int64, bool) { return branch.Arbiter().Held(component) })
	platform := hq.byHostname("ucc-hq")
	at := time.Date(2026, 3, 4, 9, 0, 0, 0, time.UTC)
	platform.SetClock(func() time.Time { return at })

	state := func(unplugged bool) any {
		t.Helper()
		wants := map[string]Want{}
		if unplugged {
			wants["codec"] = Want{Impairment: impair.Impairment{Unplugged: true}, Since: at}
		}
		branch.Arbiter().Set("operator", wants)
		if _, errs := branch.Arbiter().Settle(branch.Components()); len(errs) > 0 {
			t.Fatal(errs)
		}
		tickByName(t, platform, "rooms_calendar")
		return platform.ReadPath("status.rooms.branch-r1.state")
	}
	if got := state(true); got != "offline" {
		t.Errorf("the room reads %v, want offline", got)
	}
	if got := state(false); got == "offline" {
		t.Errorf("the room still reads %v after the codec was plugged back in", got)
	}
}
