//go:build linux

package sim

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/component/gantrypoe"
	"github.com/hyperscaleav/omniglass/sim/impair"
	"github.com/hyperscaleav/omniglass/sim/simtest"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/world"
)

// A scripted problem that takes a PDU offline takes its outlets with it: what
// they feed goes dark in the same settle, and once the problem ends it comes
// back after its boot, as it does when an outlet is switched back on (#3831).
func TestAScriptedProblemOnAPDUDarkensWhatItsOutletsFeed(t *testing.T) {
	r := newPowerRig(t)
	rm := world.Room{Name: "100", Building: "1", System: "sys-1"}
	for _, c := range []struct{ name, slot string }{{"pdu-1", "power"}, {"sensor-a", "people-counter"}, {"sensor-b", "people-counter-b"}, {"sensor-c", "people-counter-c"}} {
		rm.Components = append(rm.Components, world.Component{Name: c.name, Slot: c.slot, ID: c.name, Product: c.slot})
	}
	r.e.SetWorld(&world.World{Version: world.Version, Sites: []world.Site{{Name: "HQ", Rooms: []world.Room{rm}}}})
	k := calTestKnobs()
	r.e.SetCalendar(calendar.New(7, func(calendar.Room) (calendar.Knobs, bool) { return k, true }).
		WithProblems(func(calendar.Room) []calendar.ProblemSpec {
			return []calendar.ProblemSpec{{Name: "pdu-dark", Cadence: "daily", At: "10:00", For: time.Hour,
				Scope: calendar.Scope{Rooms: []string{"sys-1"}, Role: "power"}, Impairment: calendar.Impairment{Unplugged: true}}}
		}))
	at := func(h, m, s int) {
		t.Helper()
		now := time.Now().UTC()
		target := time.Date(now.Year(), now.Month(), now.Day(), h, m, s, 0, time.UTC)
		r.at(t, target.Sub(now))
	}
	at(9, 30, 0)
	for _, id := range []string{"pdu-1", "sensor-a", "sensor-b", "sensor-c"} {
		if r.unplugged(id) {
			t.Fatalf("%s is dark before the problem", id)
		}
	}
	at(10, 30, 0)
	for _, id := range []string{"pdu-1", "sensor-a", "sensor-b"} {
		if !r.unplugged(id) {
			t.Errorf("%s answers while a scripted problem has the PDU offline", id)
		}
	}
	if r.unplugged("sensor-c") {
		t.Error("sensor-c, fed by nothing, went dark")
	}
	at(11, 30, 0)
	if r.unplugged("pdu-1") {
		t.Error("the PDU is still dark after the problem ended")
	}
	if !r.unplugged("sensor-a") {
		t.Error("sensor-a answers the moment its PDU came back, before its 10 s boot")
	}
	at(11, 30, 11)
	for _, id := range []string{"sensor-a", "sensor-b"} {
		if r.unplugged(id) {
			t.Errorf("%s is still dark past its boot", id)
		}
	}
}

// A component fed both by an outlet and by a PoE port needs both: it goes
// dark when either one is cut, as the hand-written power and PoE rules had it
// before #3831 (the corporate rack's video bar is fed both ways).
func TestAComponentFedByAnOutletAndPoEGoesDarkWhenEitherIsCut(t *testing.T) {
	e := shippedEngine(t)
	e.SetPortMap(EphemeralPorts)
	t.Cleanup(e.StopAll)
	room := func(id, profile, product string, feeds ...Feed) ComponentSnapshot {
		return ComponentSnapshot{ComponentID: id, Hostname: id, LoopbackIP: simtest.ClaimLoopback(t), ProfileName: profile,
			Product: product, Version: 1, SiteCode: "HQ", Building: "1", Room: "100", PoweredBy: feeds}
	}
	if err := e.Sync([]ComponentSnapshot{
		room("pdu-1", "ferrite-pdu-4c", ""),
		room("sw-1", "gantry-poe", "gantry-poe-8", Feed{Source: "pdu-1", Outlet: "1"}),
		room("bar-1", "kestrel-bar", "kestrel-vroom", Feed{Source: "pdu-1", Outlet: "2"}),
	}); err != nil {
		t.Fatal(err)
	}
	e.Arbiter().SetNet(&fakeSink{})
	settle := func(held map[string]Want) map[string]impair.Impairment {
		t.Helper()
		e.Arbiter().Set("operator", held)
		dark, _ := e.Arbiter().Settle(e.Components())
		return dark
	}
	if settle(nil)["bar-1"].Unplugged {
		t.Fatal("the bar is dark with its outlet and its PoE both on")
	}
	if !settle(map[string]Want{"sw-1": {Impairment: impair.Impairment{Unplugged: true}}})["bar-1"].Unplugged {
		t.Error("the bar stayed up with its outlet on and its PoE switch dark")
	}
	pins, err := componentByID(t, e, "sw-1").FaultPins([]impair.ComponentFault{{Name: "poe-off-ge1"}})
	if err != nil {
		t.Fatal(err)
	}
	if !settle(map[string]Want{"sw-1": {Pins: pins}})["bar-1"].Unplugged {
		t.Error("the bar stayed up with its outlet on and its PoE port off")
	}
}

// A declaration whose values need each other cannot be worked out: here a
// switch port that powers the camera only while the camera has power. The
// engine refuses it, naming each component and port on the loop, and still
// works out the rest of the fleet (#3831).
func TestADeclaredLoopIsRefusedNamingItsComponentsAndPorts(t *testing.T) {
	loop := gantrypoe.Spec()
	loop.Name = "loop-poe"
	m := loop.Models[0]
	m.Product = "loop-poe-8"
	ports := *m.Ports
	ports.List = slices.Clone(ports.List)
	ge2 := ports.List[1]
	ge2.Values = slices.Clone(ge2.Values)
	for i, v := range ge2.Values {
		if v.Name == "power" {
			ge2.Values[i].Expr = "powered && peer.powered"
		}
	}
	ports.List[1] = ge2
	m.Ports = &ports
	loop.Models = []spec.Model{m}
	e := NewEngineOver(shippedCatalog(t, loop))
	e.SetPortMap(EphemeralPorts)
	t.Cleanup(e.StopAll)
	room := func(id, profile, product string) ComponentSnapshot {
		return ComponentSnapshot{ComponentID: id, Hostname: id, LoopbackIP: simtest.ClaimLoopback(t), ProfileName: profile,
			Product: product, Version: 1, SiteCode: "HQ", Building: "1", Room: "100"}
	}
	err := e.Sync([]ComponentSnapshot{room("sw-1", "loop-poe", "loop-poe-8"), room("bar-1", "kestrel-bar", "kestrel-vroom"),
		room("cam-1", "kestrel-gaze", "kestrel-gaze-p2")})
	if err == nil {
		t.Fatal("a declared loop was not refused")
	}
	for _, want := range []string{"loop", "sw-1", "ge2", "cam-1"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal %q does not name %s", err, want)
		}
	}
	if strings.Contains(err.Error(), "bar-1") {
		t.Errorf("the refusal %q names bar-1, which is not on the loop", err)
	}
	// Off the loop the fleet still settles: the switch held dark darkens the
	// bar it powers on ge1.
	e.Arbiter().SetNet(&fakeSink{})
	e.Arbiter().Set("operator", map[string]Want{"sw-1": {Impairment: impair.Impairment{Unplugged: true}}})
	dark, _ := e.Arbiter().Settle(e.Components())
	if !dark["bar-1"].Unplugged {
		t.Error("the bar on ge1, off the loop, stayed up with its switch dark")
	}
}

// BenchmarkDeclaredWants measures one settle's worked-out wants over rooms of
// a PDU feeding a switch and a codec, the switch powering a bar and a camera.
func BenchmarkDeclaredWants(b *testing.B) {
	for _, rooms := range []int{10, 100} {
		b.Run(fmt.Sprintf("rooms=%d", rooms), func(b *testing.B) {
			e := shippedEngine(b)
			var snaps []ComponentSnapshot
			for r := range rooms {
				room := fmt.Sprint(r)
				add := func(id, profile, product string, feeds ...Feed) {
					snaps = append(snaps, ComponentSnapshot{ComponentID: id + "-" + room, Hostname: id + "-" + room, LoopbackIP: fmt.Sprintf("127.41.%d.%d", r, len(snaps)%250+1),
						ProfileName: profile, Product: product, Version: 1, SiteCode: "HQ", Building: "1", Room: room, PoweredBy: feeds})
				}
				add("pdu", "ferrite-pdu-4c", "")
				add("sw", "gantry-poe", "gantry-poe-8", Feed{Source: "pdu-" + room, Outlet: "1"})
				add("codec", "kestrel-relay", "kestrel-relay-c1", Feed{Source: "pdu-" + room, Outlet: "2"})
				add("bar", "kestrel-bar", "kestrel-vroom")
				add("cam", "kestrel-gaze", "kestrel-gaze-p2")
			}
			if err := e.LoadComponents(snaps); err != nil {
				b.Fatal(err)
			}
			e.setWiring(snaps)
			now := time.Now()
			b.ResetTimer()
			for b.Loop() {
				e.declaredWants(now)
			}
		})
	}
}
