package gantrypoe

import (
	"maps"
	"strconv"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/sim/behave"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/spec/spectest"
	"github.com/hyperscaleav/omniglass/sim/surface"
)

func TestFamilyConforms(t *testing.T) { spectest.Conform(t, Spec()) }

// oids is what the agent serves for the component as it now stands, by OID:
// its scalars and every row of its tables.
func oids(f *spectest.Fake) map[string]surface.OID {
	got := map[string]surface.OID{}
	sf := Spec().Surface(f)
	for _, o := range sf.OIDs {
		got[o.OID] = o
	}
	for _, sub := range sf.Subtrees {
		for _, o := range sub.OIDs() {
			got[o.OID] = o
		}
	}
	return got
}

// The line is one family: the 8-, 24- and 48-port models differ by their
// port count alone. Each serves one row per port, named by ifName, with the
// rack's peers on the first ports, the uplink on the last and every port
// between them empty and down.
func TestEachModelServesOneRowPerPort(t *testing.T) {
	counts := map[string]int{}
	for _, r := range Rows {
		counts[r.Product] = r.Ports
	}
	if want := map[string]int{"gantry-poe-8": 8, "gantry-poe-24": 24, "gantry-poe-48": 48}; !maps.Equal(counts, want) {
		t.Fatalf("the model table is %v, want %v", counts, want)
	}
	for _, r := range Rows {
		f := spectest.NewFake(Spec(), r.Product)
		got := oids(f)
		names := 0
		for oid := range got {
			if strings.HasPrefix(oid, ifXColumn(1)+".") {
				names++
			}
		}
		if names != r.Ports {
			t.Errorf("%s serves %d ifName rows, want %d", r.Product, names, r.Ports)
		}
		if v := read(t, got, ifXOID(1, r.Ports)); v != "ge"+strconv.Itoa(r.Ports) {
			t.Errorf("%s port %d ifName = %v, want ge%d", r.Product, r.Ports, v, r.Ports)
		}
		if v := read(t, got, ifOID(8, r.Ports)); v != 1 {
			t.Errorf("%s uplink (port %d) operStatus = %v, want up (1)", r.Product, r.Ports, v)
		}
		if r.Ports > len(Peers)+1 {
			if v := read(t, got, ifOID(8, len(Peers)+1)); v != 2 {
				t.Errorf("%s port %d, past the rack's peers, operStatus = %v, want down (2)", r.Product, len(Peers)+1, v)
			}
		}
		if _, ok := got[ifOID(8, r.Ports+1)]; ok {
			t.Errorf("%s serves a port %d past its count", r.Product, r.Ports+1)
		}
	}
}

// The ports are a table (#2892): read as each request arrives, so a port the
// state loses is gone from the next read.
func TestThePortTableFollowsTheState(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	if _, ok := oids(f)[ifXOID(1, 8)]; !ok {
		t.Fatal("port 8's ifName is not served")
	}
	list, _ := f.Read(pathPorts).([]any)
	if err := f.Write(pathPorts, list[:6]); err != nil {
		t.Fatal(err)
	}
	got := oids(f)
	if _, ok := got[ifXOID(1, 8)]; ok {
		t.Error("port 8 is served after the state lost it")
	}
	if _, ok := got[ifXOID(1, 6)]; !ok {
		t.Error("port 6 is gone though the state still holds it")
	}
}

// Each port serves its ifIndex, its number: the index LLDP's local port and
// the forwarding table's port name a port by, which a driver reads beside
// ifName to join them (#2875).
func TestEachPortServesItsIfIndex(t *testing.T) {
	f := spectest.NewFake(Spec(), "gantry-poe-24")
	got := oids(f)
	for _, port := range []int{1, 7, 24} {
		if v := read(t, got, ifOID(1, port)); v != port {
			t.Errorf("port %d ifIndex = %v (%T), want %d", port, v, v, port)
		}
	}
}

// plug puts a peer on a port the way the engine's identity tokens do: the
// room-peer tokens in the port's defaults become the peer's hostname and MAC.
func plug(f *spectest.Fake, port int, host, mac string) {
	_ = f.Write(portPath(port-1, "neighbor_host"), host)
	_ = f.Write(portPath(port-1, "neighbor_mac"), mac)
}

func read(t *testing.T, got map[string]surface.OID, oid string) any {
	t.Helper()
	o, ok := got[oid]
	if !ok {
		t.Fatalf("the agent does not serve %s", oid)
	}
	return o.Get()
}

// Each port's neighbor is named by a room-peer token for the product the rack
// plugs into it, so the rule is fixed: the bar on 1, the camera on 2, and so on,
// and the uplink on 8 names no one.
func TestEachPortNamesItsPeerByAFixedRule(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	want := []string{"kestrel-vroom", "kestrel-gaze-p2", "kestrel-relay-c1", "newtron-panel-7", "newtron-slate-5", "tessellate-census-c1", "newtron-core-3", ""}
	for i, product := range want {
		host, mac := "", ""
		if product != "" {
			host, mac = "{room-component:"+product+"}", "{room-component:mac:"+product+"}"
		}
		if got := f.Read(portPath(i, "neighbor_host")); got != host {
			t.Errorf("port %d neighbor_host = %v, want %q", i+1, got, host)
		}
		if got := f.Read(portPath(i, "neighbor_mac")); got != mac {
			t.Errorf("port %d neighbor_mac = %v, want %q", i+1, got, mac)
		}
	}
}

// A port is up when something is plugged into it (or it is the uplink), reads
// its negotiated speed, and draws what its peer draws; an empty port is down at
// no speed and no power.
func TestAPortFollowsWhatIsPluggedIn(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	plug(f, 1, "hq-bar", "02:00:00:00:00:01")
	got := oids(f)
	for oid, want := range map[string]any{
		ifOID(8, 1): 1, ifOID(8, 2): 2, ifOID(8, 8): 1,
		ifOID(5, 1): uint(1000000000), ifOID(5, 2): uint(0), ifOID(5, 8): uint(1000000000),
		arc("2.1.1.1"): 25500, arc("2.1.1.2"): 0, arc("2.1.1.8"): 0,
		"1.3.6.1.2.1.105.1.1.1.6.1.1": 3, "1.3.6.1.2.1.105.1.1.1.6.1.2": 2,
	} {
		if v := read(t, got, oid); v != want {
			t.Errorf("%s = %v (%T), want %v", oid, v, v, want)
		}
	}
	plug(f, 4, "hq-touch", "02:00:00:00:00:04")
	got = oids(f)
	if v := read(t, got, arc("1.4.0")); v != 25500+13000 {
		t.Errorf("total PoE = %v mW, want 38500", v)
	}
	if v := read(t, got, arc("1.5.0")); v != 308 { // 38500 of a 125000 mW budget
		t.Errorf("budget used = %v thousandths, want 308", v)
	}
	if v := read(t, got, "1.3.6.1.2.1.105.1.3.1.1.4.1"); v != uint(38) {
		t.Errorf("RFC 3621 consumption = %v W, want 38", v)
	}
}

// Taking the port down administratively drops the link and the power with it.
func TestAnAdminDownPortCarriesNothing(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	plug(f, 1, "hq-bar", "02:00:00:00:00:01")
	_ = f.Write(portPath(0, "admin"), "down")
	got := oids(f)
	if v := read(t, got, ifOID(8, 1)); v != 2 {
		t.Errorf("operStatus = %v, want down (2)", v)
	}
	if v := read(t, got, arc("2.1.1.1")); v != 0 {
		t.Errorf("an admin-down port draws %v mW, want 0", v)
	}
}

// A port whose link is lost (its peer went dark, #2875: the engine pins the
// port's link down while the peer is unplugged or unpowered) is down and
// carries no power, though the port is administratively up.
func TestAPortWhoseLinkIsLostIsDown(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	plug(f, 1, "hq-bar", "02:00:00:00:00:01")
	if v := read(t, oids(f), ifOID(8, 1)); v != 1 {
		t.Fatalf("operStatus with the link = %v, want up (1)", v)
	}
	_ = f.Write(portPath(0, "link"), "down")
	got := oids(f)
	if v := read(t, got, ifOID(8, 1)); v != 2 {
		t.Errorf("operStatus with the link lost = %v, want down (2)", v)
	}
	if v := read(t, got, ifOID(7, 1)); v != 1 {
		t.Errorf("adminStatus with the link lost = %v, want up (1)", v)
	}
	if v := read(t, got, arc("2.1.1.1")); v != 0 {
		t.Errorf("a port with no link draws %v mW, want 0", v)
	}
}

// The error counters only rise, only on a port with a link, and the vendor's
// per-port count is the received and sent frames together.
func TestPortErrorsRiseOnlyOnALiveLink(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	plug(f, 1, "hq-bar", "02:00:00:00:00:01")
	tick := tickNamed(t, "port_errors")
	rng := alwaysErr{}
	for n := 0; n < 3; n++ {
		for _, ch := range tick.Run(f, spec.TickContext{Room: spectest.IdleRoom(), Now: f.Clock, Rand: rng}) {
			_ = f.Write(ch.Path, ch.Value)
		}
	}
	got := oids(f)
	if v := read(t, got, ifOID(14, 1)); v != uint(3) {
		t.Errorf("port 1 in errors = %v, want 3 after three bad ticks", v)
	}
	if v := read(t, got, arc("2.1.2.1")); v != uint(6) {
		t.Errorf("port 1 errors = %v, want in and out together, 6", v)
	}
	if v := read(t, got, ifOID(14, 2)); v != uint(0) {
		t.Errorf("the empty port 2 counts %v errors, want 0", v)
	}
}

type alwaysErr struct{ behave.Source }

func (alwaysErr) Chance(float64) bool            { return true }
func (alwaysErr) IntN(lo, hi int64) int64        { return lo }
func (alwaysErr) Uniform(lo, hi float64) float64 { return lo }

func tickNamed(t *testing.T, name string) spec.Tick {
	t.Helper()
	for _, k := range Spec().Ticks {
		if k.Name == name {
			return k
		}
	}
	t.Fatalf("no tick %s", name)
	return spec.Tick{}
}

// The LLDP neighbor table lists, per port with a peer, the peer's chassis MAC,
// port and system name (its hostname), at lldpRemTable's index time mark 0,
// local port, remote index 1; an empty port has no row.
func TestLLDPListsTheNeighborOfEachPluggedPort(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	if _, ok := oids(f)[lldp(9, 1)]; ok {
		t.Fatal("a port whose room peer is unresolved lists an LLDP neighbor")
	}
	plug(f, 1, "hq-bar", "02:aa:bb:cc:dd:01")
	plug(f, 4, "hq-touch", "02:aa:bb:cc:dd:04")
	got := oids(f)
	for oid, want := range map[string]any{
		lldp(9, 1): "hq-bar", lldp(5, 1): "02:aa:bb:cc:dd:01", lldp(4, 1): 4, lldp(6, 1): 5, lldp(7, 1): "eth0",
		lldp(9, 4): "hq-touch", lldp(5, 4): "02:aa:bb:cc:dd:04",
	} {
		if v := read(t, got, oid); v != want {
			t.Errorf("%s = %v, want %v", oid, v, want)
		}
	}
	if _, ok := got[lldp(9, 2)]; ok {
		t.Error("an empty port lists an LLDP neighbor")
	}
}

// The bridge's forwarding table maps each learned MAC to the port it was seen
// on: dot1qTpFdbPort.<fdb id>.<the six octets of the MAC in decimal>.
func TestForwardingTableMapsEachMACToItsPort(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	plug(f, 1, "hq-bar", "02:aa:bb:cc:dd:01")
	plug(f, 4, "hq-touch", "02:aa:bb:cc:dd:0a")
	got := oids(f)
	if v := read(t, got, fdb(2, "2.170.187.204.221.1")); v != 1 {
		t.Errorf("bar MAC on port %v, want 1", v)
	}
	if v := read(t, got, fdb(2, "2.170.187.204.221.10")); v != 4 {
		t.Errorf("touch MAC on port %v, want 4", v)
	}
	if v := read(t, got, fdb(3, "2.170.187.204.221.10")); v != 3 {
		t.Errorf("entry status %v, want learned (3)", v)
	}
	n := 0
	for oid := range got {
		if strings.HasPrefix(oid, "1.3.6.1.2.1.17.7.1.2.2.1.2.") {
			n++
		}
	}
	if n != 2 {
		t.Errorf("the table holds %d entries, want 2", n)
	}
}

// A MAC that is not one (a peer token the room never resolved) learns nothing.
func TestAnUnresolvedMACIsNotLearned(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	plug(f, 1, "hq-bar", "{room-component:mac:kestrel-vroom}")
	for oid := range oids(f) {
		if strings.HasPrefix(oid, "1.3.6.1.2.1.17.7.1.2.2.1.") {
			t.Errorf("served %s from a MAC that is a token", oid)
		}
	}
}

// The switch reports who it is, as its agent reads it.
func TestIdentityAndUptimeReadBack(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	got := oids(f)
	if v := read(t, got, arc("5.1.0")); v != "2.4.1" {
		t.Errorf("firmware = %v", v)
	}
	if v := read(t, got, "1.3.6.1.2.1.1.1.0"); v != "PoE 8" {
		t.Errorf("sysDescr = %v", v)
	}
}

// Wiring is the rule that plugs the rack's peers into the ports (#3807): it
// matches the ports a model's defaults hold, the same peer on the same port,
// none on the uplink or a port past the rule, and nothing for a product that
// is not a switch of the line.
func TestWiringMatchesThePortsAModelHolds(t *testing.T) {
	for _, r := range Rows {
		wires, ok := Wiring(r.Product)
		if !ok {
			t.Fatalf("%s: no wiring", r.Product)
		}
		want := map[string]string{}
		for _, p := range portsFor(r) {
			m := p.(map[string]any)
			if host, _ := m["neighbor_host"].(string); host != "" {
				want[m["name"].(string)] = strings.TrimSuffix(strings.TrimPrefix(host, "{room-component:"), "}")
			}
		}
		got := map[string]string{}
		for _, w := range wires {
			if _, twice := got[w.Port]; twice {
				t.Errorf("%s: port %s is wired twice", r.Product, w.Port)
			}
			got[w.Port] = w.Product
		}
		if !maps.Equal(got, want) {
			t.Errorf("%s: wiring %v, ports hold %v", r.Product, got, want)
		}
		if _, uplink := got["ge"+strconv.Itoa(r.Ports)]; uplink {
			t.Errorf("%s: the uplink is wired to a peer", r.Product)
		}
	}
	if _, ok := Wiring("kestrel-vroom"); ok {
		t.Error("a product outside the line has wiring")
	}
}

// Every port declares a link, and exactly the ports whose peer draws PoE by
// the rack's rule declare power, the ports the state marks poe_capable (#3831).
func TestEachPortDeclaresItsLinkAndThePoEPortsTheirPower(t *testing.T) {
	for _, r := range Rows {
		ports := portsOf(r)
		if len(ports.List) != r.Ports {
			t.Fatalf("%s declares %d ports, has %d", r.Product, len(ports.List), r.Ports)
		}
		for i, p := range portsFor(r) {
			capable := p.(map[string]any)["poe_capable"].(bool)
			decl := ports.List[i]
			if _, ok := decl.Value("link"); !ok {
				t.Errorf("%s %s declares no link", r.Product, decl.Name)
			}
			if _, ok := decl.Value("power"); ok != capable {
				t.Errorf("%s %s declares power %v, and poe_capable is %v", r.Product, decl.Name, ok, capable)
			}
		}
	}
}
