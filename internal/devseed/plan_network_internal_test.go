package devseed

import (
	"testing"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/sim/component/gantrypoe"
)

// A switch links each port to the wired product in its own room (#3807): the
// last such component when the room holds two, none for a product the room
// lacks, none across rooms or sites, and nothing for a component that is not a
// switch of the line.
func TestNetworkLinksPlugTheRoomsPeersIntoTheSwitchPorts(t *testing.T) {
	t.Parallel()
	swProduct := gantrypoe.Rows[0].Product
	wires, _ := gantrypoe.Wiring(swProduct)
	first, fourth := wires[0], wires[3]
	comps := []componentRow{
		{Key: "sw", Product: swProduct, Site: "hq", Room: "r1"},
		{Key: "first-a", Product: first.Product, Site: "hq", Room: "r1"},
		{Key: "first-b", Product: first.Product, Site: "hq", Room: "r1"},
		{Key: "second-far", Product: wires[1].Product, Site: "hq", Room: "r2"},
		{Key: "third-other-site", Product: wires[2].Product, Site: "dc", Room: "r1"},
		{Key: "fourth", Product: fourth.Product, Site: "hq", Room: "r1"},
		{Key: "not-wired", Product: "not-a-wired-product", Site: "hq", Room: "r1"},
		{Key: "service", Product: first.Product, Site: "hq"},
	}
	got := map[string]string{}
	for _, d := range networkLinks(comps) {
		if d.Kind != connection.KindNetworkLink {
			t.Errorf("a link of kind %q, want a network link", d.Kind)
		}
		got[comps[d.Comp].Key] = comps[d.Upstream].Key + " " + d.Port
	}
	want := map[string]string{"first-b": "sw " + first.Port, "fourth": "sw " + fourth.Port}
	if len(got) != len(want) {
		t.Errorf("links = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s links to %q, want %q", k, got[k], v)
		}
	}
}
