package storage_test

import (
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The hold-set resolver (#1648) is pure: it reads the dependency edges and
// endpoints a loader handed it and names the endpoints a disruptive command
// closes the gates of. These tests feed it rows directly, no database.

const holdOutpost = "outpost-a"

func ep(id, comp string, oob bool) storage.HoldEndpoint {
	return storage.HoldEndpoint{ID: id, ComponentID: comp, Outpost: holdOutpost, OutOfBand: oob}
}

func edge(dependent, upstream, behavior, outlet string) storage.HoldEdge {
	return storage.HoldEdge{ComponentID: dependent, UpstreamID: upstream, Behavior: behavior, Outlet: outlet}
}

func assertHold(t *testing.T, got []string, want ...string) {
	t.Helper()
	slices.Sort(want)
	if want == nil {
		want = []string{}
	}
	if got == nil {
		got = []string{}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("hold set = %v, want %v", got, want)
	}
}

// A reboot holds the target's in-band endpoints only: the BMC answers through
// the reboot, so closing its gate would hide a live device.
func TestHoldSetRebootSkipsOutOfBand(t *testing.T) {
	t.Parallel()
	got := storage.ResolveHoldSet(storage.HoldInput{
		Target: "codec", Outpost: holdOutpost,
		Endpoints: []storage.HoldEndpoint{ep("codec-api", "codec", false), ep("codec-bmc", "codec", true)},
	})
	assertHold(t, got, "codec-api")
}

// host propagates transitively: a codec, the touch panel it hosts and the
// panel's own hosted peripheral all go down with the codec.
func TestHoldSetRebootFollowsHostChain(t *testing.T) {
	t.Parallel()
	got := storage.ResolveHoldSet(storage.HoldInput{
		Target: "codec", Outpost: holdOutpost,
		Edges: []storage.HoldEdge{
			edge("panel", "codec", connection.Reboot, ""),
			edge("cam", "panel", connection.Reboot, ""),
		},
		Endpoints: []storage.HoldEndpoint{
			ep("codec-api", "codec", false), ep("codec-bmc", "codec", true),
			ep("panel-api", "panel", false), ep("panel-oob", "panel", true),
			ep("cam-api", "cam", false), ep("cam-oob", "cam", true),
		},
	})
	assertHold(t, got, "codec-api", "panel-api", "cam-api")
}

// Containment is not dependency, and a path dependent is #1652's: a reboot
// on a parent holds the parent alone.
func TestHoldSetRebootIgnoresContainmentAndPath(t *testing.T) {
	t.Parallel()
	got := storage.ResolveHoldSet(storage.HoldInput{
		Target: "chassis", Outpost: holdOutpost,
		Edges: []storage.HoldEdge{edge("behind-gw", "chassis", "", "")},
		Endpoints: []storage.HoldEndpoint{
			ep("chassis-api", "chassis", false),
			ep("card-api", "card", false), // a child by parent_id, no edge
			ep("behind-api", "behind-gw", false),
		},
	})
	assertHold(t, got, "chassis-api")
}

// A power command on an outlet holds the fed component whole (its BMC loses
// power too) and its host dependents' in-band endpoints; the PDU itself and
// the component on another outlet keep running.
func TestHoldSetPowerFollowsOutlet(t *testing.T) {
	t.Parallel()
	got := storage.ResolveHoldSet(storage.HoldInput{
		Target: "pdu", Outpost: holdOutpost, Power: true, Outlet: "2",
		Edges: []storage.HoldEdge{
			edge("amp", "pdu", connection.Power, "2"),
			edge("dsp", "pdu", connection.Power, "3"),
			edge("amp-panel", "amp", connection.Reboot, ""),
		},
		Endpoints: []storage.HoldEndpoint{
			ep("pdu-snmp", "pdu", false), ep("pdu-oob", "pdu", true),
			ep("amp-api", "amp", false), ep("amp-bmc", "amp", true),
			ep("amp-panel-api", "amp-panel", false), ep("amp-panel-oob", "amp-panel", true),
			ep("dsp-api", "dsp", false),
		},
	})
	assertHold(t, got, "amp-api", "amp-bmc", "amp-panel-api")
}

// A host cycle that slipped past the create check (two racing creates)
// terminates with each endpoint held once, and an endpoint placed on another
// outpost is that outpost's to gate.
func TestHoldSetHostCycleTerminatesAndStaysOnOutpost(t *testing.T) {
	t.Parallel()
	far := ep("b-far", "b", false)
	far.Outpost = "outpost-b"
	got := storage.ResolveHoldSet(storage.HoldInput{
		Target: "a", Outpost: holdOutpost,
		Edges: []storage.HoldEdge{
			edge("b", "a", connection.Reboot, ""),
			edge("a", "b", connection.Reboot, ""),
		},
		Endpoints: []storage.HoldEndpoint{ep("a-api", "a", false), ep("b-api", "b", false), far},
	})
	assertHold(t, got, "a-api", "b-api")
}

// A power command whose outlet param is missing feeds nothing, so it holds
// nothing: the PDU's own endpoints are never in a power hold.
func TestHoldSetPowerWithoutOutletHoldsNothing(t *testing.T) {
	t.Parallel()
	got := storage.ResolveHoldSet(storage.HoldInput{
		Target: "pdu", Outpost: holdOutpost, Power: true,
		Edges:     []storage.HoldEdge{edge("amp", "pdu", connection.Power, "2")},
		Endpoints: []storage.HoldEndpoint{ep("pdu-snmp", "pdu", false), ep("amp-api", "amp", false)},
	})
	assertHold(t, got)
}

// The outlet comes off the command's params under the type's
// power_outlet_param, as a string whether the schema typed it a string or a
// number; a whole number reads as its digits however it is spelled (an
// integer schema admits 2.0, and the PDU switches outlet 2 for it, #1653);
// anything else is no outlet.
func TestOutletParamReadsStringOrNumber(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		params, name, want string
	}{
		{`{"outlet":"2"}`, "outlet", "2"},
		{`{"outlet":12}`, "outlet", "12"},
		{`{"outlet":2.0}`, "outlet", "2"},
		{`{"outlet":20e-1}`, "outlet", "2"},
		{`{"outlet":-3.00}`, "outlet", "-3"},
		{`{"outlet":2.5}`, "outlet", "2.5"},
		{`{"outlet":1e400}`, "outlet", "1e400"},
		{`{"outlet":true}`, "outlet", ""},
		{`{"port":"2"}`, "outlet", ""},
		{``, "outlet", ""},
		{`{"outlet":"2"}`, "", ""},
	} {
		if got := storage.OutletParam([]byte(c.params), c.name); got != c.want {
			t.Errorf("OutletParam(%s, %q) = %q, want %q", c.params, c.name, got, c.want)
		}
	}
}

// A cable that carries a picture (#3099, ADR-2895) holds nothing: a reboot of a video server
// takes down the server, while the decoder fed its stream stays reachable,
// and its "no signal" is worth seeing.
func TestHoldSetRebootIgnoresSignal(t *testing.T) {
	t.Parallel()
	got := storage.ResolveHoldSet(storage.HoldInput{
		Target: "server", Outpost: holdOutpost,
		Edges: []storage.HoldEdge{edge("decoder", "server", "", "")},
		Endpoints: []storage.HoldEndpoint{
			ep("server-api", "server", false),
			ep("decoder-api", "decoder", false),
		},
	})
	assertHold(t, got, "server-api")
}

// A power cycle takes down the component it cycles (#3753), though no power
// cord from the feeder reaches it (a strip between them, or a switch port).
func TestHoldSetHoldsWhatACycleFeeds(t *testing.T) {
	t.Parallel()
	got := storage.ResolveHoldSet(storage.HoldInput{
		Target: "switch", Outpost: holdOutpost, Power: true, Fed: []string{"camera"},
		Endpoints: []storage.HoldEndpoint{
			ep("switch-api", "switch", false),
			ep("camera-api", "camera", false),
			ep("camera-bmc", "camera", true),
		},
	})
	assertHold(t, got, "camera-api", "camera-bmc")
}
