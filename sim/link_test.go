package sim

import (
	"fmt"
	"testing"

	"github.com/hyperscaleav/omniglass/sim/impair"
	"github.com/hyperscaleav/omniglass/sim/simtest"
)

// A switch port's link follows what is plugged into it (#2875): a peer that
// goes dark (unplugged by an operator, or powered off by its outlet) drops
// its port's link, so the switch reports that port down until the peer
// answers again, as a real switch does when the far end of its cable dies.
func TestASwitchPortGoesDownWhileItsPeerIsDark(t *testing.T) {
	e := shippedEngine(t)
	e.SetPortMap(EphemeralPorts)
	t.Cleanup(e.StopAll)
	room := func(id, profile, product string) ComponentSnapshot {
		return ComponentSnapshot{ComponentID: id, Hostname: id, LoopbackIP: simtest.ClaimLoopback(t), ProfileName: profile,
			Product: product, Version: 1, SiteCode: "HQ", Building: "1", Room: "100"}
	}
	if err := e.Sync([]ComponentSnapshot{room("sw-1", "gantry-poe", "gantry-poe-8"), room("cam-1", "kestrel-gaze", "kestrel-gaze-p2")}); err != nil {
		t.Fatal(err)
	}
	e.Arbiter().SetNet(&fakeSink{})
	var swc *Component
	for _, d := range e.Components() {
		if d.ComponentID == "sw-1" {
			swc = d
		}
	}
	if swc == nil {
		t.Fatal("the switch is not served")
	}
	// link is the port's link as the switch's state holds it, which its
	// ifOperStatus reads (gantrypoe's TestAPortWhoseLinkIsLostIsDown).
	link := func(i int) any {
		t.Helper()
		if _, errs := e.Arbiter().Settle(e.Components()); len(errs) > 0 {
			t.Fatalf("settle: %v", errs)
		}
		return swc.ReadPath(fmt.Sprintf("status.ports.%d.link", i))
	}
	if got := link(1); got != "up" {
		t.Fatalf("the camera's port (ge2) with the camera up = %v, want up", got)
	}
	e.Arbiter().Set("operator", map[string]Want{"cam-1": {Impairment: impair.Impairment{Unplugged: true}}})
	if got := link(1); got != "down" {
		t.Fatalf("the camera's port with the camera unplugged = %v, want down", got)
	}
	if got := link(0); got != "up" {
		t.Fatalf("port ge1, whose peer the room lacks, = %v, want its link left alone", got)
	}
	e.Arbiter().Release("operator")
	if got := link(1); got != "up" {
		t.Fatalf("the camera's port with the camera plugged back in = %v, want up", got)
	}
}
