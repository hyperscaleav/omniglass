package devseed

import "testing"

// A switch links each port to the wired product in its own room (#3807): the
// last such component when the room holds two, none for a product the room
// lacks, none across rooms or sites, and nothing for a component that is not a
// switch of the line.
func TestNetworkLinksPlugTheRoomsPeersIntoTheSwitchPorts(t *testing.T) {
	t.Parallel()
	comps := []componentRow{
		{Key: "sw", Product: "gantry-poe-8", Site: "hq", Room: "r1"},
		{Key: "bar-a", Product: "kestrel-vroom", Site: "hq", Room: "r1"},
		{Key: "bar-b", Product: "kestrel-vroom", Site: "hq", Room: "r1"},
		{Key: "cam-far", Product: "kestrel-gaze-p2", Site: "hq", Room: "r2"},
		{Key: "cam-other-site", Product: "kestrel-gaze-p2", Site: "dc", Room: "r1"},
		{Key: "panel", Product: "newtron-panel-7", Site: "hq", Room: "r1"},
		{Key: "display", Product: "boreal-edge-86", Site: "hq", Room: "r1"},
		{Key: "service", Product: "kestrel-vroom", Site: "hq"},
	}
	got := map[string]string{}
	for _, d := range networkLinks(comps) {
		if d.Kind != "path" || d.Outlet != "" {
			t.Errorf("a link of kind %q with outlet %q, want a path link with no outlet", d.Kind, d.Outlet)
		}
		got[comps[d.Comp].Key] = comps[d.Upstream].Key + " " + d.Port
	}
	want := map[string]string{"bar-b": "sw ge1", "panel": "sw ge4"}
	if len(got) != len(want) {
		t.Errorf("links = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s links to %q, want %q", k, got[k], v)
		}
	}
}
