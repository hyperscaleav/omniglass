//go:build linux

package sim

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/sim/simtest"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/world"
)

// #2915: a component fed by outlets is dark while none is on and for its boot
// delay once one is back, dated from the cut; one outlet still on keeps it up.
func TestPowerDarkFollowsTheOutlets(t *testing.T) {
	at := func(s int) time.Time { return time.Unix(1_800_000_000+int64(s), 0) }
	on := func(id string, onAt, offAt time.Time) spec.Outlet {
		return spec.Outlet{ID: id, On: true, OnAt: onAt, OffAt: offAt}
	}
	off := func(id string, onAt, offAt time.Time) spec.Outlet {
		return spec.Outlet{ID: id, OnAt: onAt, OffAt: offAt}
	}
	var never time.Time
	const boot = 20 * time.Second
	cases := []struct {
		name    string
		outlets []spec.Outlet
		now     time.Time
		dark    bool
		since   time.Time
	}{
		{"no outlet found has no say", nil, at(100), false, never},
		{"on since the start", []spec.Outlet{on("1", never, never)}, at(100), false, never},
		{"off since the cut", []spec.Outlet{off("1", never, at(10))}, at(100), true, at(10)},
		{"off from the start, never cut", []spec.Outlet{off("4", never, never)}, at(100), true, never},
		{"back on, booting, dark since the cut", []spec.Outlet{on("1", at(50), at(10))}, at(60), true, at(10)},
		{"back on, the boot done", []spec.Outlet{on("1", at(50), at(10))}, at(70), false, never},
		{"one of two cut keeps it up", []spec.Outlet{on("1", never, never), off("2", never, at(10))}, at(100), false, never},
		{"both cut, dark since the later", []spec.Outlet{off("1", never, at(10)), off("2", never, at(30))}, at(100), true, at(30)},
		{"one back on after both cut, booting", []spec.Outlet{on("1", at(40), at(10)), off("2", never, at(30))}, at(45), true, at(30)},
		{"an outlet on while the other still held it costs no boot",
			[]spec.Outlet{on("1", at(40), at(10)), off("2", never, at(50))}, at(55), false, never},
		{"carried back through a spell that later ended",
			[]spec.Outlet{on("1", at(30), at(10)), off("2", at(20), at(32))}, at(45), false, never},
		{"carried back, still booting from the earlier return",
			[]spec.Outlet{on("1", at(30), at(10)), off("2", at(20), at(32))}, at(35), true, at(10)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			since, dark := powerDark(c.outlets, boot, c.now)
			if dark != c.dark || !since.Equal(c.since) {
				t.Errorf("powerDark = dark %v since %v, want dark %v since %v", dark, since, c.dark, c.since)
			}
		})
	}
}

// powerRig is a shipped Ferrite PDU and two people counters (boot delay 10
// s) on one engine with a recording sink: sensor-a fed by outlet 2, sensor-b
// by outlets 1 and 2, and sensor-c by nothing.
type powerRig struct {
	e    *Engine
	pdu  *Component
	sink *fakeSink
}

func newPowerRig(t *testing.T) *powerRig {
	t.Helper()
	e := shippedEngine(t)
	e.SetPortMap(EphemeralPorts)
	t.Cleanup(e.StopAll)
	pdu := ComponentSnapshot{ComponentID: "pdu-1", Hostname: "pdu-1", LoopbackIP: simtest.ClaimLoopback(t), ProfileName: "ferrite-pdu-4c", Version: 1}
	sensor := func(id string, feeds ...Feed) ComponentSnapshot {
		return ComponentSnapshot{ComponentID: id, Hostname: id, LoopbackIP: simtest.ClaimLoopback(t), ProfileName: "tessellate-census-c1", Version: 1, PoweredBy: feeds}
	}
	if err := e.Sync([]ComponentSnapshot{pdu,
		sensor("sensor-a", Feed{Source: "pdu-1", Outlet: "2"}),
		sensor("sensor-b", Feed{Source: "pdu-1", Outlet: "1"}, Feed{Source: "pdu-1", Outlet: "2"}),
		sensor("sensor-c"),
	}); err != nil {
		t.Fatal(err)
	}
	r := &powerRig{e: e, pdu: componentByProfile(t, e, "ferrite-pdu-4c"), sink: &fakeSink{}}
	r.pdu.StopBehaviors() // the rig ticks the reboot itself
	e.Arbiter().SetNet(r.sink)
	return r
}

// at moves the engine's clock to d past real time and settles.
func (r *powerRig) at(t *testing.T, d time.Duration) {
	t.Helper()
	r.e.SetClock(Clock{Offset: d})
	if _, errs := r.e.Arbiter().Settle(r.e.Components()); len(errs) > 0 {
		t.Fatalf("settle: %v", errs)
	}
}

func (r *powerRig) switchOutlet(t *testing.T, outlet int, state string) {
	t.Helper()
	if code, body := pduSwitch(t, r.pdu, "ferrite", fmt.Sprintf(`{"outlet": %d, "state": %q}`, outlet, state)); code != http.StatusOK {
		t.Fatalf("switch outlet %d %s = %d %s", outlet, state, code, body)
	}
}

func (r *powerRig) unplugged(id string) bool { return r.sink.last[id].Unplugged }

// offline is what a platform's listing reads of the component: unplugged and
// since when.
func (r *powerRig) offline(id string) (time.Time, bool) {
	s, ok := r.e.Arbiter().Offline(world.Listing{Name: id}, r.e.Now())
	return time.Unix(s, 0), ok
}

// #2915: switching outlet 2 off darkens what it feeds alone from the cut, a
// component fed by two outlets stays up on the other, and on brings the fed one
// back only once its 10 s boot delay has passed.
func TestAnOutletOffDarkensWhatItFeedsFromTheCutUntilItBoots(t *testing.T) {
	r := newPowerRig(t)
	r.at(t, 0)
	if r.unplugged("sensor-a") || r.unplugged("sensor-b") {
		t.Fatalf("a fed sensor is dark with every outlet on: %v", r.sink.last)
	}

	r.switchOutlet(t, 2, "off")
	cut := r.e.Now()
	r.at(t, 0)
	if !r.unplugged("sensor-a") {
		t.Fatalf("sensor-a, fed by outlet 2 alone, answers with the outlet off: %v", r.sink.last)
	}
	if r.unplugged("sensor-b") {
		t.Error("sensor-b, fed by outlets 1 and 2, went dark with outlet 1 still on")
	}
	if r.unplugged("sensor-c") {
		t.Error("sensor-c, fed by nothing, went dark")
	}
	if since, ok := r.offline("sensor-a"); !ok || since.Sub(cut).Abs() > time.Second {
		t.Errorf("sensor-a reads offline %v since %v, want since the cut at %v", ok, since, cut)
	}

	r.switchOutlet(t, 2, "on")
	r.at(t, 5*time.Second) // inside the 10 s boot
	if !r.unplugged("sensor-a") {
		t.Error("sensor-a answers 5 s after power returned, inside its 10 s boot")
	}
	if since, ok := r.offline("sensor-a"); !ok || since.Sub(cut).Abs() > time.Second {
		t.Errorf("sensor-a booting reads offline %v since %v, want since the cut at %v", ok, since, cut)
	}
	r.at(t, 11*time.Second)
	if r.unplugged("sensor-a") {
		t.Error("sensor-a still dark 11 s after power returned, past its 10 s boot")
	}
	if _, ok := r.offline("sensor-a"); ok {
		t.Error("sensor-a still reads offline after its boot")
	}
}

// #2915: with both its outlets cut, the two-fed sensor goes dark from the
// later cut, and one coming back brings it up after its boot.
func TestAComponentFedByTwoOutletsIsDarkOnlyWithBothOff(t *testing.T) {
	r := newPowerRig(t)
	r.switchOutlet(t, 1, "off")
	r.at(t, 0)
	if r.unplugged("sensor-b") {
		t.Fatal("sensor-b went dark with outlet 2 still on")
	}
	r.at(t, 2*time.Second)
	r.switchOutlet(t, 2, "off")
	second := r.e.Now()
	r.at(t, 2*time.Second)
	if !r.unplugged("sensor-b") {
		t.Fatal("sensor-b answers with both its outlets off")
	}
	if since, ok := r.offline("sensor-b"); !ok || since.Sub(second).Abs() > time.Second {
		t.Errorf("sensor-b reads offline %v since %v, want since the second cut at %v", ok, since, second)
	}
	r.switchOutlet(t, 1, "on")
	r.at(t, 2*time.Second+11*time.Second)
	if r.unplugged("sensor-b") {
		t.Error("sensor-b still dark past its boot with outlet 1 back on")
	}
	if !r.unplugged("sensor-a") {
		t.Error("sensor-a, fed by outlet 2 alone, came back while outlet 2 is off")
	}
}

// #2915: a reboot darkens what the outlet feeds for the PDU's 5 s cycle and
// the fed sensor's 10 s boot after it, and the PDU itself stays powered.
func TestARebootDarkensTheFedForTheCyclePlusTheBoot(t *testing.T) {
	r := newPowerRig(t)
	r.switchOutlet(t, 2, "reboot")
	r.at(t, 0)
	if !r.unplugged("sensor-a") {
		t.Fatal("sensor-a answers while its outlet reboots")
	}
	if r.unplugged("pdu-1") {
		t.Error("the PDU went dark rebooting its own outlet")
	}
	r.at(t, 6*time.Second)
	if !r.pdu.TickBehavior("outlet_reboot") {
		t.Fatal("the PDU has no outlet_reboot behavior")
	}
	if got := fmt.Sprint(r.pdu.ReadPath("status.outlets.1.state")); got != "on" {
		t.Fatalf("outlet 2 = %q 6 s into a 5 s reboot, want on", got)
	}
	r.at(t, 6*time.Second)
	if !r.unplugged("sensor-a") {
		t.Error("sensor-a answers the moment its outlet came back, before its boot")
	}
	r.at(t, 17*time.Second)
	if r.unplugged("sensor-a") {
		t.Error("sensor-a still dark past the cycle and its boot")
	}
}
