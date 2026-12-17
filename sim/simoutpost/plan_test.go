package simoutpost

import (
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/sim"
)

func TestParseCapEff(t *testing.T) {
	status := "Name:\tomniglass\nCapInh:\t0000000000000000\nCapEff:\t0000000000001400\nCapBnd:\t000001ffffffffff\n"
	eff, err := parseCapEff(status)
	if err != nil {
		t.Fatal(err)
	}
	// 0x1400 = bit 10 (NET_BIND_SERVICE) and bit 12 (NET_ADMIN).
	if eff&(1<<capNetBindService) == 0 || eff&(1<<capNetAdmin) == 0 {
		t.Fatalf("capEff = %#x, want bind and admin", eff)
	}
	if _, err := parseCapEff("Name:\tx\n"); err == nil {
		t.Fatal("a status with no CapEff parsed")
	}
}

func TestCapabilitiesFrom(t *testing.T) {
	for _, tc := range []struct {
		name        string
		capEff      uint64
		unprivStart int
		offset      int
		want        collection.SimCapabilities
	}{
		{"unprivileged host", 0, 1024, 0, collection.SimCapabilities{}},
		{"container sysctl", 0, 0, 0, collection.SimCapabilities{LowPorts: true}},
		{"setcap bind", 1 << capNetBindService, 1024, 0, collection.SimCapabilities{LowPorts: true}},
		{"sidecar with NET_ADMIN", 1 << capNetAdmin, 0, 0, collection.SimCapabilities{LowPorts: true, NetAdmin: true}},
		{"shifted ports", 0, 1024, 20000, collection.SimCapabilities{PortOffset: 20000}},
	} {
		if got := capabilitiesFrom(tc.capEff, tc.unprivStart, tc.offset); got != tc.want {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestPlanServesKnownProductsOnLoopback(t *testing.T) {
	profileFor := func(p string) (string, bool) {
		switch p {
		case "sim-dsp", "sim-display":
			return p, true
		case "sim-display-small": // served by its family's profile
			return "sim-display", true
		}
		return "", false
	}
	snaps, skips := plan([]collection.SimComponent{
		{ComponentID: "c1", Name: "dsp", Product: "sim-dsp", Address: "127.30.0.1"},
		{ComponentID: "c6", Name: "small", Product: "sim-display-small", Address: "127.30.0.6"},
		{ComponentID: "c2", Name: "laptop", Product: "generic-device", Address: "127.30.0.2"},
		{ComponentID: "c3", Name: "far", Product: "sim-display", Address: "10.20.4.12"},
		{ComponentID: "c4", Name: "named", Product: "sim-display", Address: "display.lan"},
		{ComponentID: "c5", Name: "bare", Product: "sim-display", Address: ""},
	}, profileFor, nil)
	if len(snaps) != 2 {
		t.Fatalf("snapshots = %+v, want dsp and small", snaps)
	}
	s := snaps[0]
	if s.ComponentID != "c1" || s.Hostname != "dsp" || s.ProfileName != "sim-dsp" || s.Product != "sim-dsp" || s.LoopbackIP != "127.30.0.1" || s.State != nil {
		t.Fatalf("snapshot = %+v", s)
	}
	if v := snaps[1]; v.ProfileName != "sim-display" || v.Product != "sim-display-small" {
		t.Fatalf("family product = %+v, want its family's profile and its own product", v)
	}
	reasons := map[string]string{}
	for _, k := range skips {
		reasons[k.Name] = k.Reason
	}
	for name, want := range map[string]string{
		"laptop": "no simulator profile", "far": "not a loopback address",
		"named": "not an IP address", "bare": "no address",
	} {
		if !strings.Contains(reasons[name], want) {
			t.Errorf("%s skipped for %q, want %q", name, reasons[name], want)
		}
	}
}

// TestPlanWiresEachComponentToTheOutletsThatPowerIt (#2915): the outlets the
// server's list names for a component (its power relationships) reach its
// snapshot, so the engine darkens it with them.
func TestPlanWiresEachComponentToTheOutletsThatPowerIt(t *testing.T) {
	profileFor := func(p string) (string, bool) { return p, true }
	snaps, _ := plan([]collection.SimComponent{
		{ComponentID: "pdu", Name: "pdu", Product: "ferrite-pdu-4c", Address: "127.30.0.1"},
		{ComponentID: "display", Name: "display", Product: "boreal-edge-65", Address: "127.30.0.2",
			PoweredBy: []collection.SimPowerFeed{{Source: "pdu", Outlet: "1"}, {Source: "pdu", Outlet: "2"}}},
	}, profileFor, nil)
	if len(snaps) != 2 {
		t.Fatalf("snapshots = %+v, want both", snaps)
	}
	if len(snaps[0].PoweredBy) != 0 {
		t.Errorf("the PDU is powered by %+v, want nothing", snaps[0].PoweredBy)
	}
	want := []sim.Feed{{Source: "pdu", Outlet: "1"}, {Source: "pdu", Outlet: "2"}}
	if !slices.Equal(snaps[1].PoweredBy, want) {
		t.Errorf("the display is powered by %+v, want %+v", snaps[1].PoweredBy, want)
	}
}
