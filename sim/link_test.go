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

// cableRig is a switch of the given product with a video bar, a camera and a
// codec in its room, each on the port the switch's own rule wires it to.
type cableRig struct {
	e   *Engine
	sw  *Component
	arb *Arbiter
}

func newCableRig(t *testing.T, product string) *cableRig {
	t.Helper()
	e := shippedEngine(t)
	e.SetPortMap(EphemeralPorts)
	t.Cleanup(e.StopAll)
	room := func(id, profile, product string) ComponentSnapshot {
		return ComponentSnapshot{ComponentID: id, Hostname: id, LoopbackIP: simtest.ClaimLoopback(t), ProfileName: profile,
			Product: product, Version: 1, SiteCode: "HQ", Building: "1", Room: "100"}
	}
	if err := e.Sync([]ComponentSnapshot{room("sw-1", "gantry-poe", product), room("bar-1", "kestrel-bar", "kestrel-vroom"),
		room("cam-1", "kestrel-gaze", "kestrel-gaze-p2"), room("codec-1", "kestrel-relay", "kestrel-relay-c1")}); err != nil {
		t.Fatal(err)
	}
	e.Arbiter().SetNet(&fakeSink{})
	r := &cableRig{e: e, arb: e.Arbiter(), sw: componentByID(t, e, "sw-1")}
	r.settle(t)
	return r
}

func componentByID(t *testing.T, e *Engine, id string) *Component {
	t.Helper()
	for _, d := range e.Components() {
		if d.ComponentID == id {
			return d
		}
	}
	t.Fatalf("the engine does not serve %s", id)
	return nil
}

func (r *cableRig) settle(t *testing.T) map[string]impair.Impairment {
	t.Helper()
	got, errs := r.arb.Settle(r.e.Components())
	if len(errs) > 0 {
		t.Fatalf("settle: %v", errs)
	}
	return got
}

// pull holds the named cable faults out on the switch, as an operator would.
func (r *cableRig) pull(t *testing.T, faults ...string) {
	t.Helper()
	var planted []impair.ComponentFault
	for _, f := range faults {
		planted = append(planted, impair.ComponentFault{Name: f})
	}
	pins, err := r.sw.FaultPins(planted)
	if err != nil {
		t.Fatal(err)
	}
	r.arb.Set("operator", map[string]Want{"sw-1": {Pins: pins}})
}

func (r *cableRig) link(i int) any { return r.sw.ReadPath(fmt.Sprintf("status.ports.%d.link", i)) }

// A cable pulled out of one switch port (#3807): the switch reads that port's
// link down, and the component on its far end goes dark in the same settle
// (no path to it), while every other port and peer is left alone. Putting
// the cable back brings both back.
func TestAPulledCableTakesThePortDownAndDarkensItsPeer(t *testing.T) {
	r := newCableRig(t, "gantry-poe-8")
	r.pull(t, "cable-pulled-ge2")
	dark := r.settle(t)
	if got := r.link(1); got != "down" {
		t.Fatalf("ge2 with its cable pulled = %v, want down", got)
	}
	if !dark["cam-1"].Unplugged {
		t.Fatal("the camera on ge2 is not dark with its cable pulled")
	}
	for _, id := range []string{"bar-1", "codec-1", "sw-1"} {
		if dark[id].Unplugged {
			t.Errorf("%s went dark, and its cable was not pulled", id)
		}
	}
	for _, i := range []int{0, 2, 7} {
		if got := r.link(i); got != "up" {
			t.Errorf("port %d link = %v, want up", i+1, got)
		}
	}
	r.arb.Release("operator")
	dark = r.settle(t)
	if dark["cam-1"].Unplugged || r.link(1) != "up" {
		t.Fatal("the camera and ge2 did not come back with the cable put back")
	}
}

// A cable fault is offered for every port of the model the switch is, and
// for no port it does not have (#3807).
func TestCableFaultsFollowTheModelsPortCount(t *testing.T) {
	for _, c := range []struct {
		product string
		ports   int
	}{{"gantry-poe-8", 8}, {"gantry-poe-24", 24}, {"gantry-poe-48", 48}} {
		t.Run(c.product, func(t *testing.T) {
			r := newCableRig(t, c.product)
			last := fmt.Sprintf("cable-pulled-ge%d", c.ports)
			if _, err := r.sw.FaultPins([]impair.ComponentFault{{Name: last}}); err != nil {
				t.Errorf("%s: %v", last, err)
			}
			beyond := fmt.Sprintf("cable-pulled-ge%d", c.ports+1)
			if _, err := r.sw.FaultPins([]impair.ComponentFault{{Name: beyond}}); err == nil {
				t.Errorf("%s is offered by a %d-port switch", beyond, c.ports)
			}
			// Pulling the last port's cable takes that port down alone.
			r.pull(t, last)
			r.settle(t)
			if got := r.link(c.ports - 1); got != "down" {
				t.Errorf("port %d with its cable pulled = %v, want down", c.ports, got)
			}
			if got := r.link(0); got != "up" {
				t.Errorf("port 1 = %v, want up", got)
			}
		})
	}
}
