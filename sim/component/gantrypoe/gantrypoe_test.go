package gantrypoe

import (
	"encoding/json"
	"maps"
	"strconv"
	"strings"
	"testing"
	"time"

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

// poeRoute is the switch's PoE command, as the outpost sends it.
func poeCall(t *testing.T, f *spectest.Fake, body string) spec.HTTPResponse {
	t.Helper()
	var parsed map[string]any
	_ = json.Unmarshal([]byte(body), &parsed)
	for _, r := range Spec().HTTP {
		if r.Match == "POST /api/ports/poe" {
			return r.Handle(f, spec.HTTPRequest{Method: "POST", Path: "/api/ports/poe", Body: parsed, Raw: []byte(body)})
		}
	}
	t.Fatal("the switch has no POST /api/ports/poe")
	return spec.HTTPResponse{}
}

func runTick(t *testing.T, f *spectest.Fake, name string, after time.Duration) {
	t.Helper()
	for _, k := range Spec().Ticks {
		if k.Name == name {
			for _, ch := range k.Run(f, spec.TickContext{Now: f.Clock.Add(after)}) {
				_ = f.Write(ch.Path, ch.Value)
			}
			return
		}
	}
	t.Fatalf("the switch has no %s tick", name)
}

// The port table reports each port's PoE state, as the switch's own column
// (#3634): on for a port that delivers power, off for one that delivers none.
func TestThePortTableReportsThePoEState(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	plug(f, 2, "hq-camera", "02:00:00:00:00:02")
	plug(f, 3, "hq-codec", "02:00:00:00:00:03") // powers itself: no draw
	got := oids(f)
	for port, want := range map[int]string{2: "on", 3: "off", 5: "off", 8: "off"} {
		if v := read(t, got, arcColumn(3)+"."+strconv.Itoa(port)); v != want {
			t.Errorf("port %d poe state = %v, want %s", port, v, want)
		}
	}
}

// A cycle cuts a port at once and gives it back after the switch's delay, as
// a real switch's PoE restart does: the port reads off, its link drops with
// the powered peer, and the next tick past the delay brings it back.
func TestACycleCutsAPortAndRestoresItAfterTheDelay(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	plug(f, 2, "hq-camera", "02:00:00:00:00:02")
	if res := poeCall(t, f, `{"port": "ge2", "state": "cycle"}`); res.Status != 0 {
		t.Fatalf("cycle: status %d %s", res.Status, res.Body)
	}
	got := oids(f)
	if v := read(t, got, arcColumn(3)+".2"); v != "off" {
		t.Fatalf("a port in its cycle reads %v, want off", v)
	}
	if v := read(t, got, ifOID(8, 2)); v != 2 {
		t.Errorf("a port in its cycle has operStatus %v, want down (2): its powered peer lost power", v)
	}
	if v := read(t, got, arcColumn(3)+".1"); v != "off" {
		t.Errorf("port 1 (nothing plugged in) = %v, want it untouched", v)
	}
	runTick(t, f, "poe_cycle", 4*time.Second)
	if v := read(t, oids(f), arcColumn(3)+".2"); v != "off" {
		t.Fatalf("4 s into the cycle port 2 = %v, want still off", v)
	}
	runTick(t, f, "poe_cycle", 6*time.Second)
	got = oids(f)
	if v := read(t, got, arcColumn(3)+".2"); v != "on" {
		t.Fatalf("6 s into the cycle port 2 = %v, want on again", v)
	}
	if v := read(t, got, ifOID(8, 2)); v != 1 {
		t.Errorf("after the cycle operStatus = %v, want up (1)", v)
	}
}

// Off keeps a port cut until it is switched on, and says so: disabled. A
// cycle never undoes it.
func TestAPortSwitchedOffStaysDisabledUntilSwitchedOn(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	plug(f, 2, "hq-camera", "02:00:00:00:00:02")
	poeCall(t, f, `{"port": 2, "state": "off"}`)
	runTick(t, f, "poe_cycle", time.Hour)
	if v := read(t, oids(f), arcColumn(3)+".2"); v != "disabled" {
		t.Fatalf("a port switched off reads %v, want disabled", v)
	}
	poeCall(t, f, `{"port": "ge2", "state": "on"}`)
	if v := read(t, oids(f), arcColumn(3)+".2"); v != "on" {
		t.Errorf("a port switched on reads %v, want on", v)
	}
}

// A request that names no port the switch has, or a state it does not take,
// changes nothing.
func TestAPoERequestForNoPortOrStateIsRefused(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	plug(f, 2, "hq-camera", "02:00:00:00:00:02")
	for _, body := range []string{`{"port": "ge99", "state": "cycle"}`, `{"state": "cycle"}`, `{"port": "ge2", "state": "reboot"}`, `{"port": "ge2"}`} {
		if res := poeCall(t, f, body); res.Status == 0 || res.Status < 400 {
			t.Errorf("%s: status %d, want a refusal", body, res.Status)
		}
	}
	if v := read(t, oids(f), arcColumn(3)+".2"); v != "on" {
		t.Errorf("port 2 = %v after refused requests, want it untouched", v)
	}
}

// The switch is a power source: its power face reads each port by its name
// with when its power last switched on and off.
func TestThePowerFaceReadsEachPort(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	face := Spec().Outlets
	if face == nil {
		t.Fatal("the switch declares no power face")
	}
	byID := func() map[string]spec.Outlet {
		out := map[string]spec.Outlet{}
		for _, o := range face(f) {
			out[o.ID] = o
		}
		return out
	}
	if start := byID(); len(start) != 8 || !start["ge2"].On || !start["ge2"].OnAt.IsZero() {
		t.Fatalf("as the switch starts the face reads %+v, want eight ports on, none switched", start)
	}
	poeCall(t, f, `{"port": "ge2", "state": "cycle"}`)
	if o := byID()["ge2"]; o.On || o.OffAt.Unix() != f.Clock.Unix() {
		t.Errorf("ge2 in its cycle = %+v, want off since %v", o, f.Clock)
	}
	back := f.Clock.Add(6 * time.Second)
	runTick(t, f, "poe_cycle", 6*time.Second)
	if o := byID()["ge2"]; !o.On || o.OnAt.Unix() != back.Unix() {
		t.Errorf("ge2 after its cycle = %+v, want on since %v", o, back)
	}
}

// The identity document is what the control face reads to carry its login.
func TestTheIdentityDocumentNamesTheSwitch(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	for _, r := range Spec().HTTP {
		if r.Match == "GET /switch.json" {
			body := string(r.Handle(f, spec.HTTPRequest{}).Body.([]byte))
			for _, want := range []string{`"Model": "PoE 8"`, `"Version": "2.4.1"`} {
				if !strings.Contains(body, want) {
					t.Errorf("the document lacks %q:\n%s", want, body)
				}
			}
			return
		}
	}
	t.Fatal("the switch has no GET /switch.json")
}
