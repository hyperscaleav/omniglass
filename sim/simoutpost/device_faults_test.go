package simoutpost

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/impair"
	"github.com/hyperscaleav/omniglass/sim/simtest/shipped"
)

// An operator's device faults (#3175) become pins under the operator source:
// a projector's lamp held near the end of its life and no sync on its selected
// input, beside the network's impairment; clearing them puts the state back.
// A fault the component's family does not declare, or an input it does not
// offer, holds nothing and says why.
func TestOperatorDeviceFaultsHoldTheComponentsStateAndClearingRestoresIt(t *testing.T) {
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
	stored := map[string]impair.Impairment{"p1": {LatencyMs: 50, Faults: []impair.DeviceFault{{Name: "lamp-near-end"}, {Name: "no-sync"}}}}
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

	_, errs = operatorWants(e.Components(), map[string]impair.Impairment{"p1": {Faults: []impair.DeviceFault{{Name: "fan-stuck"}, {Name: "no-sync", Input: "dp1"}}}})
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "fan-stuck") || !strings.Contains(errs[0].Error(), "dp1") {
		t.Errorf("an unknown fault and an input not offered = %v, want both named", errs)
	}
}
