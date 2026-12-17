package simfleet

import (
	"testing"

	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/wire"
)

// defOf is a definition that declares the given interfaces and nothing else,
// as a family does.
func defOf(t testing.TB, ifaces ...wire.Interface) spec.Definition {
	t.Helper()
	f, err := spec.NewFamily(spec.Spec{Name: "x", Interfaces: ifaces})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestPlan(t *testing.T) {
	profiles := map[string][]wire.Interface{
		"x-display": {{Protocol: "http", Port: 80}, {Protocol: "snmp", Port: 161}},
		"x-panel":   {{Protocol: "tcp", Port: 51325}},
		"x-bar":     {{Protocol: "http", Port: 443, TLS: true}},
		"x-sensor":  {{Protocol: "http", Port: 80}, {Protocol: "tcp", Port: 5000}},
		"x-cam":     {{Protocol: "http", Port: 443, TLS: true}},
		"x-player":  {{Protocol: "http", Port: 80}},
	}
	profileFor := func(p string) (spec.Definition, bool) {
		d, ok := profiles[p]
		if !ok {
			return nil, false
		}
		return defOf(t, d...), true
	}
	driverOf := map[string]string{"x-display": "snmp-generic", "x-panel": "newtron-panel-nvp", "x-bar": "kestrel-api", "x-sensor": "tessellate-census-http",
		"x-cam": "a-stub", "x-player": "a-stub"}

	got, err := Plan([]Component{
		{ID: "c3", Product: "x-panel"},
		{ID: "c1", Product: "x-display"},
		{ID: "c9", Product: "x-unsimulated"},
		{ID: "c4", Product: "x-bar"},
		{ID: "c5", Product: "x-sensor"},
		{ID: "c6", Product: "x-cam"},
		{ID: "c7", Product: "x-player"},
	}, nil, Catalog{ProfileFor: profileFor, DriverOf: func(p string) string { return driverOf[p] }, PortOffset: 10000})
	if err != nil {
		t.Fatal(err)
	}

	if len(got) != 6 {
		t.Fatalf("planned %d devices, want the six the simulator serves: %+v", len(got), got)
	}
	// Ordered by id, addresses handed out in that order.
	want := []struct{ id, addr string }{{"c1", "127.60.0.1"}, {"c3", "127.60.0.2"}, {"c4", "127.60.0.3"}, {"c5", "127.60.0.4"}, {"c6", "127.60.0.5"}, {"c7", "127.60.0.6"}}
	for i, w := range want {
		if got[i].ComponentID != w.id || got[i].Address != w.addr {
			t.Fatalf("device %d = %s at %s, want %s at %s", i, got[i].ComponentID, got[i].Address, w.id, w.addr)
		}
	}
	display := got[0].Endpoints
	if len(display) != 1 || display[0].Driver != "snmp-generic" ||
		display[0].Inputs["host"] != "127.60.0.1" || display[0].Inputs["port"] != "10161" || display[0].Inputs["community"] != CommunitySecret {
		t.Errorf("display endpoints = %+v, want an snmp-generic attach at the shifted port", display)
	}
	if panel := got[1].Endpoints; len(panel) != 1 || panel[0].Driver != "newtron-panel-nvp" || panel[0].Inputs["host"] != "127.60.0.2" {
		t.Errorf("panel endpoints = %+v, want a newtron-panel-nvp attach", panel)
	}
	// The http drivers attach with the credential the simulator's face
	// demands (#902): the bar's https on the shifted 443, the sensor's http on
	// the shifted 80.
	if bar := got[2].Endpoints; len(bar) != 1 || bar[0].Driver != "kestrel-api" || bar[0].Inputs["port"] != "10443" || bar[0].Inputs["login"] != KestrelLoginSecret {
		t.Errorf("bar endpoints = %+v, want a kestrel-api attach at the shifted 443", bar)
	}
	if sensor := got[3].Endpoints; len(sensor) != 1 || sensor[0].Driver != "tessellate-census-http" || sensor[0].Inputs["port"] != "10080" || sensor[0].Inputs["key"] != CensusKeySecret {
		t.Errorf("sensor endpoints = %+v, want an tessellate-census-http attach at the shifted 80", sensor)
	}
	// Drivers with no spec yet get a reachability probe: plain HTTP where the
	// component serves it, a TCP port check on a TLS-only component.
	if cam := got[4].Endpoints; len(cam) != 1 || cam[0].Transport != "tcp" || cam[0].Target != "127.60.0.5:10443" {
		t.Errorf("TLS-only device endpoints = %+v, want a tcp probe at the shifted port", cam)
	}
	if player := got[5].Endpoints; len(player) != 1 || player[0].Transport != "http" || player[0].Target != "127.60.0.6:10080" {
		t.Errorf("plain-HTTP device endpoints = %+v, want an http probe", player)
	}
}

func TestAddressesStayInTheBlock(t *testing.T) {
	for i, want := range map[int]string{0: "127.60.0.1", 249: "127.60.0.250", 250: "127.60.1.1", 600: "127.60.2.101"} {
		if got := Address(i); got != want {
			t.Errorf("Address(%d) = %s, want %s", i, got, want)
		}
	}
}

// An address already in use stays its owner's: a component wired on an
// earlier run keeps its address, and a new one takes the lowest free one,
// whatever was deleted or added in between.
func TestPlanNeverHandsOutAnAddressInUse(t *testing.T) {
	prof := []wire.Interface{{Protocol: "http", Port: 80}}
	profileFor := func(string) (spec.Definition, bool) { return defOf(t, prof...), true }
	driverOf := func(string) string { return "" }
	// 01a and 01c were wired on an earlier run at .1 and .3; 01b (which held
	// .2) was deleted; 02b is new.
	used := map[string]bool{"127.60.0.1": true, "127.60.0.3": true}
	got, err := Plan([]Component{{ID: "02b", Product: "x"}}, used, Catalog{ProfileFor: profileFor, DriverOf: driverOf, PortOffset: 10000})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Address != "127.60.0.2" {
		t.Fatalf("plan = %+v, want 02b at the free 127.60.0.2", got)
	}
}

// The simulated block is finite; a plan past it says so rather than
// wrapping into addresses outside the block.
func TestPlanRefusesPastTheBlock(t *testing.T) {
	prof := []wire.Interface{{Protocol: "http", Port: 80}}
	used := map[string]bool{}
	for i := 0; i < AddressCap; i++ {
		used[Address(i)] = true
	}
	_, err := Plan([]Component{{ID: "late", Product: "x"}}, used, Catalog{
		ProfileFor: func(string) (spec.Definition, bool) { return defOf(t, prof...), true }, DriverOf: func(string) string { return "" }})
	if err == nil {
		t.Fatal("a full block planned an address")
	}
}

// A product whose simulator answers on nothing (a service that only pushes,
// #3633) takes no address: there is nothing to reach there.
func TestPlanGivesAServiceThatOnlyPushesNoAddress(t *testing.T) {
	got, err := Plan([]Component{{ID: "booking", Product: "x"}}, nil, Catalog{
		ProfileFor: func(string) (spec.Definition, bool) { return defOf(t), true }, DriverOf: func(string) string { return "" }})
	if err != nil || len(got) != 0 {
		t.Errorf("plan = %+v, %v; want nothing planned", got, err)
	}
}

// A driver that cannot be attached here (an SNMP attach whose community
// secret is missing) falls back to a probe instead of an endpoint that
// cannot resolve.
func TestPlanProbesWhenTheDriverCannotBeAttached(t *testing.T) {
	prof := []wire.Interface{{Protocol: "http", Port: 80}, {Protocol: "snmp", Port: 161}}
	got, err := Plan([]Component{{ID: "c1", Product: "x"}}, nil, Catalog{
		ProfileFor: func(string) (spec.Definition, bool) { return defOf(t, prof...), true },
		DriverOf:   func(string) string { return "snmp-generic" },
		Attachable: func(string) bool { return false },
	})
	if err != nil {
		t.Fatal(err)
	}
	if e := got[0].Endpoints; len(e) != 1 || e[0].Driver != "" || e[0].Transport != "http" || e[0].Target != "127.60.0.1:80" {
		t.Fatalf("endpoints = %+v, want an http probe at the unshifted port", e)
	}
}

func TestFreeAddressIsTheLowestUnused(t *testing.T) {
	if a, ok := FreeAddress(map[string]bool{"127.60.0.1": true, "127.60.0.3": true}); !ok || a != "127.60.0.2" {
		t.Fatalf("FreeAddress = %s %v, want 127.60.0.2", a, ok)
	}
}

// A component asked to take commands gets its component's control face beside
// the driver that reads it, at the same address behind its login (#2649); one
// not asked, or whose control face cannot be attached, keeps the one endpoint.
func TestPlanAddsTheControlFaceOnlyWhereAsked(t *testing.T) {
	prof := []wire.Interface{{Protocol: "http", Port: 80}, {Protocol: "snmp", Port: 161}}
	cat := Catalog{
		ProfileFor: func(string) (spec.Definition, bool) { return defOf(t, prof...), true },
		DriverOf:   func(string) string { return "boreal-edge-snmp" },
		PortOffset: 10000,
	}
	got, err := Plan([]Component{{ID: "c1", Product: "x", Control: true}, {ID: "c2", Product: "x"}}, nil, cat)
	if err != nil {
		t.Fatal(err)
	}
	ctl := got[0].Endpoints
	if len(ctl) != 2 || ctl[0].Driver != "boreal-edge-snmp" || ctl[1].Driver != "boreal-edge-web" {
		t.Fatalf("controlled endpoints = %+v, want the snmp attach then the web admin", ctl)
	}
	if in := ctl[1].Inputs; in["host"] != got[0].Address || in["port"] != "10080" || in["login"] != BorealLoginSecret {
		t.Fatalf("control face inputs = %v, want the device's address, its shifted port 80 and the simulated login", in)
	}
	if e := got[1].Endpoints; len(e) != 1 || e[0].Driver != "boreal-edge-snmp" {
		t.Fatalf("uncontrolled endpoints = %+v, want the snmp attach alone", e)
	}
	cat.Attachable = func(d string) bool { return d != "boreal-edge-web" }
	got, err = Plan([]Component{{ID: "c1", Product: "x", Control: true}}, nil, cat)
	if err != nil {
		t.Fatal(err)
	}
	if e := got[0].Endpoints; len(e) != 1 {
		t.Fatalf("endpoints = %+v, want no control face when its login is out of reach", e)
	}
}

// A video bar asked for its second face gets its control socket beside its
// https API (#2754): kestrel-api on 443 and kestrel-ws on 9443 at the same
// address, both behind the bar's simulated login, the ports lifted as the
// simulator lifts them; one not asked keeps the https API alone.
func TestPlanGivesAControlledVideoBarItsHTTPSAndWSSEndpoints(t *testing.T) {
	prof := []wire.Interface{
		{Protocol: "http", Port: 443, TLS: true}, {Protocol: "websocket", Port: 9443, TLS: true, WebSocket: wire.WebSocket{Path: "/ws"}},
	}
	cat := Catalog{
		ProfileFor: func(string) (spec.Definition, bool) { return defOf(t, prof...), true },
		DriverOf:   func(string) string { return "kestrel-api" },
		PortOffset: 10000,
	}
	got, err := Plan([]Component{{ID: "c1", Product: "bar", Control: true}, {ID: "c2", Product: "bar"}}, nil, cat)
	if err != nil {
		t.Fatal(err)
	}
	e := got[0].Endpoints
	if len(e) != 2 || e[0].Driver != "kestrel-api" || e[1].Driver != "kestrel-ws" {
		t.Fatalf("controlled bar endpoints = %+v, want kestrel-api then kestrel-ws", e)
	}
	if in := e[0].Inputs; in["port"] != "10443" || in["login"] != KestrelLoginSecret {
		t.Errorf("https inputs = %v, want the lifted 443 and the bar's login", in)
	}
	if in := e[1].Inputs; in["host"] != got[0].Address || in["port"] != "9443" || in["login"] != KestrelLoginSecret {
		t.Errorf("wss inputs = %v, want the bar's address, its 9443 and the bar's login", in)
	}
	if e := got[1].Endpoints; len(e) != 1 || e[0].Driver != "kestrel-api" {
		t.Fatalf("uncontrolled bar endpoints = %+v, want the https API alone", e)
	}
}

// Every control face is an attach the plan knows the inputs and secret of.
func TestEveryControlFaceIsAnAttach(t *testing.T) {
	for reads, ctl := range Control {
		if _, ok := Attach[ctl]; !ok {
			t.Errorf("%s's control face %s has no attach", reads, ctl)
		}
		if _, ok := AttachSecret[ctl]; !ok {
			t.Errorf("%s's control face %s names no secret", reads, ctl)
		}
	}
}

// A PDU asked for its second face gets its switching API beside its SNMP
// agent (#2915): ferrite-pdu-api on its port 80, lifted as the simulator
// lifts it, behind the PDU's simulated login, so a console can switch an
// outlet; one not asked keeps the agent alone.
func TestPlanGivesAControlledPDUItsSwitchingEndpoint(t *testing.T) {
	prof := []wire.Interface{{Protocol: "snmp", Port: 161}, {Protocol: "http", Port: 80}}
	cat := Catalog{
		ProfileFor: func(string) (spec.Definition, bool) { return defOf(t, prof...), true },
		DriverOf:   func(string) string { return "ferrite-pdu-snmp" },
		PortOffset: 10000,
	}
	got, err := Plan([]Component{{ID: "c1", Product: "pdu", Control: true}, {ID: "c2", Product: "pdu"}}, nil, cat)
	if err != nil {
		t.Fatal(err)
	}
	e := got[0].Endpoints
	if len(e) != 2 || e[0].Driver != "ferrite-pdu-snmp" || e[1].Driver != "ferrite-pdu-api" {
		t.Fatalf("controlled PDU endpoints = %+v, want ferrite-pdu-snmp then ferrite-pdu-api", e)
	}
	if in := e[1].Inputs; in["host"] != got[0].Address || in["port"] != "10080" || in["login"] != FerriteLoginSecret {
		t.Errorf("switching inputs = %v, want the PDU's address, its lifted 80 and the PDU's login", in)
	}
	if e := got[1].Endpoints; len(e) != 1 || e[0].Driver != "ferrite-pdu-snmp" {
		t.Fatalf("uncontrolled PDU endpoints = %+v, want the SNMP agent alone", e)
	}
}

// A switch asked for its second face gets its PoE control API beside its SNMP
// agent (#3634): gantry-poe-api on its port 80, lifted as the simulator lifts
// it, behind the switch's simulated login, so a console can cycle a port.
func TestPlanGivesAControlledSwitchItsPoEEndpoint(t *testing.T) {
	prof := []wire.Interface{{Protocol: "snmp", Port: 161}, {Protocol: "http", Port: 80}}
	cat := Catalog{
		ProfileFor: func(string) (spec.Definition, bool) { return defOf(t, prof...), true },
		DriverOf:   func(string) string { return "gantry-poe-snmp" },
		PortOffset: 10000,
	}
	got, err := Plan([]Component{{ID: "c1", Product: "switch", Control: true}, {ID: "c2", Product: "switch"}}, nil, cat)
	if err != nil {
		t.Fatal(err)
	}
	e := got[0].Endpoints
	if len(e) != 2 || e[0].Driver != "gantry-poe-snmp" || e[1].Driver != "gantry-poe-api" {
		t.Fatalf("controlled switch endpoints = %+v, want gantry-poe-snmp then gantry-poe-api", e)
	}
	if in := e[1].Inputs; in["host"] != got[0].Address || in["port"] != "10080" || in["login"] != GantryLoginSecret {
		t.Errorf("control inputs = %v, want the switch's address, its lifted 80 and the switch's login", in)
	}
	if e := got[1].Endpoints; len(e) != 1 || e[0].Driver != "gantry-poe-snmp" {
		t.Fatalf("uncontrolled switch endpoints = %+v, want the SNMP agent alone", e)
	}
}
