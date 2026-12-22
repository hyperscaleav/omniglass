package simoutpost

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/impair"
	"github.com/hyperscaleav/omniglass/sim/simtest"
	"github.com/hyperscaleav/omniglass/sim/simtest/shipped"
)

// An operator's component faults (#3175) become pins under the operator source:
// a projector's lamp held near the end of its life and no sync on its selected
// input, beside the network's impairment; clearing them puts the state back.
// A fault the component's family does not declare, or an input it does not
// offer, holds nothing and says why.
func TestOperatorComponentFaultsHoldTheComponentsStateAndClearingRestoresIt(t *testing.T) {
	e := shipped.Engine(t)
	if err := e.LoadComponents([]sim.ComponentSnapshot{{ComponentID: "p1", Hostname: "p1", LoopbackIP: "127.60.0.1",
		ProfileName: "boreal-beam", Product: "boreal-beam-340", Version: 1}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.StopAll)
	arb := e.Arbiter()
	p := e.Components()[0]
	hours, sync := fmt.Sprint(p.ReadPath("status.projector.light_source_hours")), p.ReadPath("status.projector.sync.hdmi1")

	link := impair.Impairment{LatencyMs: 50}
	stored := map[string]impair.Impairment{"p1": {LatencyMs: 50, Faults: []impair.ComponentFault{{Name: "lamp-near-end"}, {Name: "no-sync"}}}}
	wants, errs := operatorWants(e.Components(), stored)
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	if !wants["p1"].Impairment.Equal(link) {
		t.Errorf("the want's network = %+v, want the link alone", wants["p1"].Impairment)
	}
	arb.Set(operatorSource, wants)
	if _, errs := arb.Settle(e.Components()); len(errs) != 0 {
		t.Fatal(errs)
	}
	if got := fmt.Sprint(p.ReadPath("status.projector.light_source_hours")); got != "19400" {
		t.Errorf("lamp-near-end holds the hours at %s, want 19400", got)
	}
	if got := p.ReadPath("status.projector.sync.hdmi1"); got != "absent" {
		t.Errorf("no-sync on the selected input (hdmi1) holds %v, want absent", got)
	}

	wants, _ = operatorWants(e.Components(), map[string]impair.Impairment{})
	arb.Set(operatorSource, wants)
	if _, errs := arb.Settle(e.Components()); len(errs) != 0 {
		t.Fatal(errs)
	}
	if got := fmt.Sprint(p.ReadPath("status.projector.light_source_hours")); got != hours {
		t.Errorf("cleared, the hours read %s, want %s back", got, hours)
	}
	if got := p.ReadPath("status.projector.sync.hdmi1"); got != sync {
		t.Errorf("cleared, hdmi1's sync reads %v, want %v back", got, sync)
	}

	_, errs = operatorWants(e.Components(), map[string]impair.Impairment{"p1": {Faults: []impair.ComponentFault{{Name: "fan-stuck"}, {Name: "no-sync", Input: "dp1"}}}})
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "fan-stuck") || !strings.Contains(errs[0].Error(), "dp1") {
		t.Errorf("an unknown fault and an input not offered = %v, want both named", errs)
	}
}

// A pull re-registers the operator's faults without making their pins newer
// (#3175 review): a pin another source took on the same path after the
// operator's stays the winner across the operator's next pulls, as the
// arbiter's newest-pin-wins rule says.
func TestAPullKeepsTheOperatorsFaultPinsAsOldAsTheyWere(t *testing.T) {
	e := shipped.Engine(t)
	e.SetPortMap(sim.EphemeralPorts)
	t.Cleanup(e.StopAll)
	snaps := []sim.ComponentSnapshot{{ComponentID: "p1", Hostname: "p1", LoopbackIP: simtest.ClaimLoopback(t),
		ProfileName: "boreal-beam", Product: "boreal-beam-340", Version: 1}}
	arb := e.Arbiter()
	stored := map[string]impair.Impairment{"p1": {Faults: []impair.ComponentFault{{Name: "lamp-near-end"}}}}
	if err := serveFleet(e, arb, snaps, stored, nil); err != nil {
		t.Fatal(err)
	}
	arb.Set("scene", map[string]sim.Want{"p1": {Pins: []sim.Pin{{Path: "status.projector.light_source_hours", Value: "100"}}}})
	for range 2 {
		if err := serveFleet(e, arb, snaps, stored, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, errs := arb.Settle(e.Components()); len(errs) != 0 {
		t.Fatal(errs)
	}
	if got := fmt.Sprint(e.Components()[0].ReadPath("status.projector.light_source_hours")); got != "100" {
		t.Errorf("after two pulls the hours read %s, want the newer scene pin's 100", got)
	}
}

// The routing faults of #3208, held through the real arbiter: routing-stuck
// holds one output of the control processor at hdmi2, and input-ignored keeps a
// display on the input named though set-input asks for another; clearing puts
// each back, and set-input works again.
func TestRoutingStuckAndInputIgnoredHoldAndClear(t *testing.T) {
	e := shipped.Engine(t)
	if err := e.LoadComponents([]sim.ComponentSnapshot{
		{ComponentID: "cp", Hostname: "cp", LoopbackIP: "127.60.0.1", ProfileName: "newtron-core", Product: "newtron-core-3", Version: 1},
		{ComponentID: "d1", Hostname: "d1", LoopbackIP: "127.60.0.2", ProfileName: "boreal-edge", Product: "boreal-edge-55", Version: 1},
		{ComponentID: "p1", Hostname: "p1", LoopbackIP: "127.60.0.3", ProfileName: "boreal-beam", Product: "boreal-beam-340", Version: 1},
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.StopAll)
	arb := e.Arbiter()
	byName := map[string]*sim.Component{}
	for _, c := range e.Components() {
		byName[c.Hostname] = c
	}
	cp, display, proj := byName["cp"], byName["d1"], byName["p1"]
	settle := func(stored map[string]impair.Impairment) {
		t.Helper()
		wants, errs := operatorWants(e.Components(), stored)
		if len(errs) != 0 {
			t.Fatal(errs)
		}
		arb.Set(operatorSource, wants)
		if _, errs := arb.Settle(e.Components()); len(errs) != 0 {
			t.Fatal(errs)
		}
	}
	setInput := func(c *sim.Component, path, in string) {
		t.Helper()
		if res := c.Operate(sim.Operation{Kind: "http", Method: "POST", Path: path, Body: fmt.Sprintf(`{"input": %q}`, in)}); res.Status != 200 {
			t.Fatalf("%s: %+v", path, res)
		}
	}

	settle(map[string]impair.Impairment{
		"cp": {Faults: []impair.ComponentFault{{Name: "routing-stuck", Input: "out3"}}},
		"d1": {Faults: []impair.ComponentFault{{Name: "input-ignored", Input: "hdmi1"}}},
		"p1": {Faults: []impair.ComponentFault{{Name: "input-ignored", Input: "hdmi1"}}},
	})
	if got := cp.ReadPath("status.control.routes.out3"); got != "hdmi2" {
		t.Errorf("routing-stuck on out3 holds %v, want hdmi2", got)
	}
	if got := cp.ReadPath("status.control.routes.out1"); got != "hdmi1" {
		t.Errorf("out1 reads %v while only out3 is stuck, want hdmi1", got)
	}
	// A write by anything else is undone by the pin within its interval, so
	// set-input is ignored: the display is back on the input it was planted on.
	setInput(display, "/api/display/input", "hdmi3")
	setInput(proj, "/api/projector/input", "hdmi2")
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) &&
		(display.ReadPath("status.display.input") != "hdmi1" || proj.ReadPath("status.projector.input") != "hdmi1") {
		time.Sleep(200 * time.Millisecond)
	}
	if got := display.ReadPath("status.display.input"); got != "hdmi1" {
		t.Errorf("the display ignoring set-input reads %v, want hdmi1", got)
	}
	if got := proj.ReadPath("status.projector.input"); got != "hdmi1" {
		t.Errorf("the projector ignoring set-input reads %v, want hdmi1", got)
	}

	settle(map[string]impair.Impairment{})
	if got := cp.ReadPath("status.control.routes.out3"); got != "hdmi1" {
		t.Errorf("cleared, out3 reads %v, want hdmi1 back", got)
	}
	setInput(display, "/api/display/input", "hdmi3")
	setInput(proj, "/api/projector/input", "hdmi2")
	if got := display.ReadPath("status.display.input"); got != "hdmi3" {
		t.Errorf("cleared, set-input leaves the display on %v, want hdmi3", got)
	}
	if got := proj.ReadPath("status.projector.input"); got != "hdmi2" {
		t.Errorf("cleared, set-input leaves the projector on %v, want hdmi2", got)
	}
}

// A fault that leaves its component dark (a PDU that lost its mains, #3807)
// unplugs it, beside the pins that turn its outlets off; a fault that does
// not leaves the network alone.
func TestAFaultThatLeavesAComponentDarkUnplugsIt(t *testing.T) {
	e := shipped.Engine(t)
	if err := e.LoadComponents([]sim.ComponentSnapshot{
		{ComponentID: "pdu-1", Hostname: "pdu-1", LoopbackIP: "127.60.0.1", ProfileName: "ferrite-pdu-4c", Version: 1},
		{ComponentID: "p1", Hostname: "p1", LoopbackIP: "127.60.0.2", ProfileName: "boreal-beam", Product: "boreal-beam-340", Version: 1},
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.StopAll)
	wants, errs := operatorWants(e.Components(), map[string]impair.Impairment{
		"pdu-1": {Faults: []impair.ComponentFault{{Name: "mains-lost"}}},
		"p1":    {Faults: []impair.ComponentFault{{Name: "lamp-near-end"}}},
	})
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	if !wants["pdu-1"].Impairment.Unplugged || len(wants["pdu-1"].Pins) != 4 {
		t.Errorf("mains-lost wants %+v, want the PDU unplugged and its four outlets pinned", wants["pdu-1"])
	}
	if wants["p1"].Impairment.Unplugged {
		t.Error("a lamp fault unplugged the projector")
	}
}
