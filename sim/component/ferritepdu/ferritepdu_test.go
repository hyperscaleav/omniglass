package ferritepdu

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/sim/behave"
	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/spec/spectest"
	"github.com/hyperscaleav/omniglass/sim/surface"
)

func TestFamilyConforms(t *testing.T) { spectest.Conform(t, Spec()) }

func route(t *testing.T, match string) spec.HTTPRoute {
	t.Helper()
	for _, r := range Spec().HTTP {
		if r.Match == match {
			return r
		}
	}
	t.Fatalf("no route %s", match)
	return spec.HTTPRoute{}
}

func call(t *testing.T, f *spectest.Fake, body string) spec.HTTPResponse {
	t.Helper()
	var parsed map[string]any
	_ = json.Unmarshal([]byte(body), &parsed)
	return route(t, "POST /api/outlets/state").Handle(f, spec.HTTPRequest{Method: "POST", Path: "/api/outlets/state", Body: parsed, Raw: []byte(body)})
}

// The document is the shape a networked PDU publishes: an agent block, the global
// measure, and one output a line, each with the state as a number.
func TestTheDocumentListsTheOutputsAOneLineEach(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	body := string(route(t, "GET /pdu.json").Handle(f, spec.HTTPRequest{}).Body.([]byte))
	for _, want := range []string{
		`"Model": "PDU 4C"`, `"Version": "3.1.0"`, `"VoltageMv": 230100`, `"TotalCurrent": 1140`, `"EnergyMwh": 0`,
		`    {"ID": 1, "Name": "Video switcher", "State": 1, "Current": 310},`,
		`    {"ID": 4, "Name": "Spare", "State": 0, "Current": 0}` + "\n  ]\n}\n",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the document lacks %q:\n%s", want, body)
		}
	}
	if err := json.Unmarshal([]byte(body), new(any)); err != nil {
		t.Errorf("the document is not JSON: %v", err)
	}
}

// An outlet is switched by its id, which may be a number or its text; the state
// lands on the outlet that has the id and the answer names what was asked.
func TestAnOutletIsSwitchedByItsId(t *testing.T) {
	for _, body := range []string{`{"outlet": 4, "state": "on"}`, `{"outlet": "4", "state": "on"}`, `{"outlet": 4.0, "state": "on"}`} {
		f := spectest.NewFake(Spec(), Name)
		res := call(t, f, body)
		if res.Status != 0 || f.Read("status.outlets.3.state") != "on" || f.Read("status.outlets.0.state") != "on" {
			t.Errorf("%s: status %d, outlet 4 %v", body, res.Status, f.Read("status.outlets.3.state"))
		}
	}
	f := spectest.NewFake(Spec(), Name)
	got := string(call(t, f, `{"outlet": 2, "state": "off"}`).Body.([]byte))
	if got != "{\"ok\": true, \"outlet\": 2, \"state\": \"off\"}\n" {
		t.Errorf("answer = %q", got)
	}
}

// A refused switch changes nothing, and says why in the engine's own words: a
// state outside on and off lists the values, an outlet the PDU does not have names
// the write it could not make.
func TestARefusedSwitchChangesNothing(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"a state outside the list", `{"outlet": 1, "state": "cycle"}`, `{"error":"validation failed","fields":[{"path":"status.outlets.0.state","value":"cycle","enum":["on","off","reboot"]}]}`},
		{"no state", `{"outlet": 1}`, `{"error":"validation failed","fields":[{"path":"status.outlets.0.state","value":"\u003cno value\u003e","enum":["on","off","reboot"]}]}`},
		{"an outlet the PDU does not have", `{"outlet": 9, "state": "on"}`, `"error":"mutation failed"`},
		{"no outlet", `{"state": "on"}`, `"error":"mutation failed"`},
		{"an empty object", `{}`, `{"error":"validation failed","fields":[{"path":"status.outlets..state","value":"\u003cno value\u003e","enum":["on","off","reboot"]}]}`},
		{"a body that is not an object", `[1]`, `the request body is not a JSON object`},
	} {
		f := spectest.NewFake(Spec(), Name)
		res := call(t, f, tc.body)
		if res.Status != 400 || len(f.Writes) != 0 || !strings.Contains(string(res.Body.([]byte)), tc.want) {
			t.Errorf("%s: status %d, %d writes, body %s; want a 400 naming %s", tc.name, res.Status, len(f.Writes), res.Body, tc.want)
		}
	}
}

// The load follows the room's day: an outlet reads the level its gear is at,
// an outlet that is off draws nothing, the fourth draws nothing in a room with a
// calendar, and the total and the energy follow.
func TestTheLoadFollowsTheRoomsDay(t *testing.T) {
	var tick spec.Tick
	for _, k := range Spec().Ticks {
		if k.Name == "load_drift" {
			tick = k
		}
	}
	run := func(f *spectest.Fake, room calendar.RoomState) {
		for _, ch := range tick.Run(f, spec.TickContext{Room: room, Now: f.Clock, Rand: behave.NewSource(f.ID)}) {
			_ = f.Write(ch.Path, ch.Value)
		}
	}
	idle := calendar.RoomState{Phase: calendar.PhaseIdle, HasCalendar: true}
	call := calendar.RoomState{HasCalendar: true, InUse: true, CallActive: true, Attendees: 3}
	f := spectest.NewFake(Spec(), Name)
	_ = f.Write("status.outlets.3.state", "on")
	run(f, idle)
	if got := []any{f.Read("status.outlets.0.current_ma"), f.Read("status.outlets.1.current_ma"), f.Read("status.outlets.2.current_ma"), f.Read("status.outlets.3.current_ma")}; !equal(got, 150, 180, 120, 0) {
		t.Errorf("idle room: outlets draw %v, want 150 180 120 0", got)
	}
	run(f, call)
	if got := []any{f.Read("status.outlets.0.current_ma"), f.Read("status.outlets.1.current_ma"), f.Read("status.outlets.2.current_ma")}; !equal(got, 950, 300, 800) {
		t.Errorf("a call: outlets draw %v, want 950 300 800", got)
	}
	if f.Read(pathTotal) != int64(2050) {
		t.Errorf("total = %v, want the three outlets' 2050", f.Read(pathTotal))
	}
	// Each tick accrues its total's draw: 450 mA and then 2050 mA at 230.1 V.
	if f.Read(pathEnergy) != int64(863+3931) {
		t.Errorf("energy = %v, want the two ticks' 863 and 3931 mWh", f.Read(pathEnergy))
	}
	_ = f.Write("status.outlets.2.state", "off")
	run(f, call)
	if f.Read("status.outlets.2.current_ma") != int64(0) || f.Read(pathTotal) != int64(1250) {
		t.Errorf("an outlet that is off draws %v, total %v, want 0 and 1250", f.Read("status.outlets.2.current_ma"), f.Read(pathTotal))
	}
}

func equal(got []any, want ...int64) bool {
	for i, w := range want {
		if got[i] != w {
			return false
		}
	}
	return true
}

// SNMP reads every outlet's name, state and current beside the mains, as text,
// the way the agent has always answered them; only the system group is typed.
// The outlets are a table (#2891): a subtree read as each request arrives,
// one row per outlet the state holds, indexed by the outlet's id.
func TestSNMPServesTheOutletTableAsText(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	got := map[string]surface.OID{}
	sf := Spec().Surface(f)
	for _, o := range sf.OIDs {
		got[o.OID] = o
	}
	if len(got) != 2+3+2 {
		t.Fatalf("the agent serves %d scalars, want 7", len(got))
	}
	if len(sf.Subtrees) != 1 {
		t.Fatalf("the agent serves %d subtrees, want the outlet table", len(sf.Subtrees))
	}
	rows := sf.Subtrees[0].OIDs()
	if len(rows) != 3*4 {
		t.Fatalf("the outlet table serves %d cells, want 3 columns of 4 outlets", len(rows))
	}
	for _, o := range rows {
		got[o.OID] = o
	}
	for oid, want := range map[string]any{
		"1.3.6.1.4.1.55560.1.1.0": "230100", "1.3.6.1.4.1.55560.2.1.1.2": "Audio DSP",
		"1.3.6.1.4.1.55560.2.1.2.4": "off", "1.3.6.1.4.1.55560.2.1.3.3": "650", "1.3.6.1.4.1.55560.5.1.0": "3.1.0",
	} {
		if o := got[oid]; o.Get() != want || o.Kind != surface.KindOctetString {
			t.Errorf("OID %s = %v (kind %v), want %v as text", oid, o.Get(), o.Kind, want)
		}
	}
	// A row the state loses is gone from the next read, and a switch reads
	// through on the row's own cell.
	if err := f.Write("status.outlets.3.state", "on"); err != nil {
		t.Fatal(err)
	}
	for _, o := range sf.Subtrees[0].OIDs() {
		if o.OID == "1.3.6.1.4.1.55560.2.1.2.4" && o.Get() != "on" {
			t.Errorf("outlet 4's state after a switch = %v, want on", o.Get())
		}
	}
	list, _ := f.Read("status.outlets").([]any)
	if err := f.Write("status.outlets", list[:2]); err != nil {
		t.Fatal(err)
	}
	if n := len(sf.Subtrees[0].OIDs()); n != 3*2 {
		t.Errorf("the outlet table serves %d cells after the state holds two outlets, want 6", n)
	}
	if got["1.3.6.1.2.1.1.3.0"].Kind != surface.KindTimeTicks {
		t.Error("sysUpTime is not TimeTicks")
	}
}

// A reboot cycles an outlet as a real PDU does (#2891): the switch cuts it at
// once, and it comes back on by itself once the PDU's declared reboot delay
// has passed, read on the tick after; before then it stays off.
func TestARebootCutsAnOutletAndRestoresItAfterTheDelay(t *testing.T) {
	var tick spec.Tick
	for _, k := range Spec().Ticks {
		if k.Name == "outlet_reboot" {
			tick = k
		}
	}
	if tick.Run == nil {
		t.Fatal("the PDU has no outlet_reboot tick")
	}
	f := spectest.NewFake(Spec(), Name)
	delay := f.Read(pathRebootDelay)
	if delay != 5 && delay != int64(5) && delay != float64(5) {
		t.Fatalf("declared reboot delay = %v, want 5 s", delay)
	}
	res := call(t, f, `{"outlet": 2, "state": "reboot"}`)
	if res.Status != 0 || f.Read("status.outlets.1.state") != "off" {
		t.Fatalf("reboot: status %d, outlet 2 %v, want it cut at once", res.Status, f.Read("status.outlets.1.state"))
	}
	run := func(at time.Duration) {
		for _, ch := range tick.Run(f, spec.TickContext{Now: f.Clock.Add(at)}) {
			_ = f.Write(ch.Path, ch.Value)
		}
	}
	run(4 * time.Second)
	if got := f.Read("status.outlets.1.state"); got != "off" {
		t.Fatalf("4 s into the reboot outlet 2 = %v, want still off", got)
	}
	run(6 * time.Second)
	if got := f.Read("status.outlets.1.state"); got != "on" {
		t.Fatalf("6 s into the reboot outlet 2 = %v, want on again", got)
	}
	if got := f.Read("status.outlets.0.state"); got != "on" {
		t.Errorf("outlet 1 = %v after outlet 2's reboot, want it untouched", got)
	}
	run(60 * time.Second)
	_ = call(t, f, `{"outlet": 2, "state": "off"}`)
	run(120 * time.Second)
	if got := f.Read("status.outlets.1.state"); got != "off" {
		t.Errorf("an outlet switched off after its reboot = %v, want it to stay off", got)
	}
}

// The PDU is a power source (#2915): its power face reads each outlet by its
// id with when it last switched on and off. A switch stamps the change it
// makes, a request for the state an outlet already holds stamps nothing, and a
// reboot stamps its cut and, on the tick that ends it, its return.
func TestThePowerFaceReadsWhenEachOutletSwitched(t *testing.T) {
	f := spectest.NewFake(Spec(), Name)
	face := Spec().Outlets
	if face == nil {
		t.Fatal("the PDU declares no power face")
	}
	byID := func() map[string]spec.Outlet {
		out := map[string]spec.Outlet{}
		for _, o := range face(f) {
			out[o.ID] = o
		}
		return out
	}
	start := byID()
	if len(start) != 4 || !start["1"].On || start["4"].On || !start["1"].OnAt.IsZero() || !start["1"].OffAt.IsZero() {
		t.Fatalf("as the PDU starts the face reads %+v, want outlets 1 to 3 on and 4 off, none switched", start)
	}
	call(t, f, `{"outlet": 3, "state": "off"}`)
	if o := byID()["3"]; o.On || o.OffAt.Unix() != f.Clock.Unix() || !o.OnAt.IsZero() {
		t.Errorf("outlet 3 after off = %+v, want off since %v", o, f.Clock)
	}
	call(t, f, `{"outlet": 1, "state": "on"}`)
	if o := byID()["1"]; !o.On || !o.OnAt.IsZero() {
		t.Errorf("outlet 1 asked on while on = %+v, want no switch stamped", o)
	}
	call(t, f, `{"outlet": 2, "state": "reboot"}`)
	if o := byID()["2"]; o.On || o.OffAt.Unix() != f.Clock.Unix() {
		t.Errorf("outlet 2 rebooting = %+v, want off since %v", o, f.Clock)
	}
	var tick spec.Tick
	for _, k := range Spec().Ticks {
		if k.Name == "outlet_reboot" {
			tick = k
		}
	}
	back := f.Clock.Add(6 * time.Second)
	for _, ch := range tick.Run(f, spec.TickContext{Now: back}) {
		_ = f.Write(ch.Path, ch.Value)
	}
	if o := byID()["2"]; !o.On || o.OnAt.Unix() != back.Unix() {
		t.Errorf("outlet 2 after its reboot = %+v, want on since %v", o, back)
	}
}

// Switching an outlet changes its current at once (#3771): off reads nothing
// and on reads what its gear draws, without waiting for the 30 s load tick.
// The total follows, and a reboot's return reads the draw too.
func TestSwitchingAnOutletMovesItsCurrentAtOnce(t *testing.T) {
	var load, reboot spec.Tick
	for _, k := range Spec().Ticks {
		switch k.Name {
		case "load_drift":
			load = k
		case "outlet_reboot":
			reboot = k
		}
	}
	apply := func(f *spectest.Fake, tick spec.Tick, room calendar.RoomState, at time.Duration) {
		for _, ch := range tick.Run(f, spec.TickContext{Room: room, Now: f.Clock.Add(at), Rand: behave.NewSource(f.ID)}) {
			_ = f.Write(ch.Path, ch.Value)
		}
	}
	inCall := calendar.RoomState{HasCalendar: true, InUse: true, CallActive: true, Attendees: 3}
	f := spectest.NewFake(Spec(), Name)
	apply(f, load, inCall, 0)
	if got := f.Read("status.outlets.2.current_ma"); got != int64(800) {
		t.Fatalf("amplifier in a call = %v, want 800", got)
	}
	if res := call(t, f, `{"outlet": 3, "state": "off"}`); res.Status != 0 {
		t.Fatalf("switch off: status %d", res.Status)
	}
	if got := f.Read("status.outlets.2.current_ma"); got != int64(0) {
		t.Errorf("amplifier just switched off reads %v, want 0", got)
	}
	if got := f.Read(pathTotal); got != int64(950+300) {
		t.Errorf("total with the amplifier off = %v, want 1250", got)
	}
	// The load tick keeps what the gear would draw while the outlet is off.
	apply(f, load, inCall, 30*time.Second)
	if res := call(t, f, `{"outlet": 3, "state": "on"}`); res.Status != 0 {
		t.Fatalf("switch on: status %d", res.Status)
	}
	if got := f.Read("status.outlets.2.current_ma"); got != int64(800) {
		t.Errorf("amplifier just switched on reads %v before the next tick, want 800", got)
	}
	if got := f.Read(pathTotal); got != int64(950+300+800) {
		t.Errorf("total with the amplifier back on = %v, want 2050", got)
	}
	// Asking for the state it already holds leaves the current alone.
	_ = f.Write("status.outlets.2.current_ma", int64(777))
	_ = call(t, f, `{"outlet": 3, "state": "on"}`)
	if got := f.Read("status.outlets.2.current_ma"); got != int64(777) {
		t.Errorf("a switch on for an outlet already on changed its current to %v", got)
	}
	// A reboot cuts the current at once and returns the draw with the outlet.
	_ = call(t, f, `{"outlet": 2, "state": "reboot"}`)
	if got := f.Read("status.outlets.1.current_ma"); got != int64(0) {
		t.Errorf("a rebooting outlet reads %v, want 0", got)
	}
	apply(f, reboot, inCall, 6*time.Second)
	if got := f.Read("status.outlets.1.current_ma"); got != int64(300) {
		t.Errorf("an outlet back from a reboot reads %v, want 300", got)
	}
	// With no calendar the first switch on reads a walk level, not 0.
	g := spectest.NewFake(Spec(), Name)
	_ = call(t, g, `{"outlet": 4, "state": "on"}`)
	if got := spec.Int64(g, "status.outlets.3.current_ma"); got == 0 {
		t.Errorf("the spare switched on reads 0, want a draw")
	}
}
