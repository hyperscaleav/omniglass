//go:build linux

package sim

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/sim/calendar"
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
