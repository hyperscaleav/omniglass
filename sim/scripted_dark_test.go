package sim

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/world"
)

// scriptedRig is the cable rig with a world that names each component's role
// and a calendar whose one daily problem unplugs the component in the given
// role between 10:00 and 11:00. The returned func moves the simulated clock
// to a time of day (UTC) today.
func scriptedRig(t *testing.T, role string) (*cableRig, func(h, m int)) {
	t.Helper()
	r := newCableRig(t, "gantry-poe-8")
	rm := world.Room{Name: "100", Building: "1", System: "sys-1"}
	for _, c := range []struct{ name, slot string }{{"sw-1", "switch"}, {"bar-1", "video-bar"}, {"cam-1", "camera"}, {"codec-1", "codec"}} {
		rm.Components = append(rm.Components, world.Component{Name: c.name, Slot: c.slot, ID: c.name, Product: c.slot})
	}
	r.e.SetWorld(&world.World{Version: world.Version, Sites: []world.Site{{Name: "HQ", Rooms: []world.Room{rm}}}})
	k := calTestKnobs()
	r.e.SetCalendar(calendar.New(7, func(calendar.Room) (calendar.Knobs, bool) { return k, true }).
		WithProblems(func(calendar.Room) []calendar.ProblemSpec {
			return []calendar.ProblemSpec{{Name: "dark", Cadence: "daily", At: "10:00", For: time.Hour,
				Scope: calendar.Scope{Rooms: []string{"sys-1"}, Role: role}, Impairment: calendar.Impairment{Unplugged: true}}}
		}))
	at := func(h, m int) {
		now := time.Now().UTC()
		target := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, time.UTC)
		r.e.SetClock(Clock{Offset: target.Sub(now)})
	}
	return r, at
}

// A scripted problem that takes a camera offline drops its switch port's link
// in the same settle, as unplugging it would, and the link comes back when the
// problem ends (#3829).
func TestAScriptedProblemOnAPeerTakesItsSwitchPortDown(t *testing.T) {
	r, at := scriptedRig(t, "camera")
	at(9, 30)
	r.settle(t)
	if got := r.link(1); got != "up" {
		t.Fatalf("the camera's port before the problem = %v, want up", got)
	}
	at(10, 30)
	r.settle(t)
	if got := r.link(1); got != "down" {
		t.Errorf("the camera's port while a scripted problem has it offline = %v, want down", got)
	}
	if got := r.link(0); got != "up" {
		t.Errorf("port ge1 with no peer = %v, want left alone", got)
	}
	at(11, 30)
	r.settle(t)
	if got := r.link(1); got != "up" {
		t.Errorf("the camera's port after the problem ended = %v, want up", got)
	}
}

// A scripted problem that takes a switch offline darkens, in the same settle,
// the components it powers over PoE; the codec draws no PoE and stays up. They
// all come back when the problem ends (#3829).
func TestAScriptedProblemOnASwitchDarkensWhatItPowers(t *testing.T) {
	r, at := scriptedRig(t, "switch")
	at(9, 30)
	if dark := r.settle(t); dark["cam-1"].Unplugged || dark["bar-1"].Unplugged {
		t.Fatal("PoE components are dark before the problem")
	}
	at(10, 30)
	dark := r.settle(t)
	for _, id := range []string{"bar-1", "cam-1"} {
		if !dark[id].Unplugged {
			t.Errorf("%s is up while a scripted problem has its switch offline", id)
		}
	}
	if dark["codec-1"].Unplugged {
		t.Error("the codec draws no PoE, so it should stay up")
	}
	at(11, 30)
	dark = r.settle(t)
	for _, id := range []string{"bar-1", "cam-1", "codec-1"} {
		if dark[id].Unplugged {
			t.Errorf("%s is still dark after the problem ended", id)
		}
	}
}
