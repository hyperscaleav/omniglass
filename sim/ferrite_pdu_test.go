//go:build linux

package sim

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/hyperscaleav/omniglass/sim/simtest"
)

// The Ferrite PDU 4C's faces (#1368): a networked rack power conditioner
// with four switched, metered outlets. It answers over SNMP on the Ferrite arc and over a read-only JSON document,
// each from one state: the mains voltage, the total current, and per outlet
// its name, state and current. Its http-api face switches an outlet (#1653);
// the document and the SNMP face stay read only.

const (
	ferriteOIDVoltage = "1.3.6.1.4.1.55560.1.1.0"
	ferriteOIDCurrent = "1.3.6.1.4.1.55560.1.2.0"
)

// ferriteOutletOID is a cell of the outlet table, .2.1.<column>.<outlet>:
// column 1 the name, 2 the state, 3 the current in mA; outlets number from 1.
func ferriteOutletOID(column, n int) string {
	return fmt.Sprintf("1.3.6.1.4.1.55560.2.1.%d.%d", column, n)
}

func startPDU(t *testing.T) *Component {
	t.Helper()
	ip := simtest.ClaimLoopback(t)
	e := shippedEngine(t)
	e.SetPortMap(EphemeralPorts)
	t.Cleanup(e.StopAll)
	if err := e.Sync([]ComponentSnapshot{{ComponentID: "pdu-1", Hostname: "pdu-1", LoopbackIP: ip, ProfileName: "ferrite-pdu-4c", Version: 1}}); err != nil {
		t.Fatal(err)
	}
	d := componentByProfile(t, e, "ferrite-pdu-4c")
	d.StopBehaviors() // hold the readings still between reads
	return d
}

// pduSNMP gets oids as text; an OID the agent does not serve reads "absent".
func pduSNMP(t *testing.T, d *Component, oids ...string) map[string]string {
	t.Helper()
	g := &gosnmp.GoSNMP{
		Target: d.LoopbackIP.String(), Port: uint16(facePort(t, d, "snmp")), Community: "public",
		Version: gosnmp.Version2c, Timeout: 2 * time.Second, Retries: 1,
	}
	if err := g.Connect(); err != nil {
		t.Fatalf("SNMP connect: %v", err)
	}
	defer g.Conn.Close()
	pkt, err := g.Get(oids)
	if err != nil {
		t.Fatalf("SNMP GET %v: %v", oids, err)
	}
	out := map[string]string{}
	for _, v := range pkt.Variables {
		switch val := v.Value.(type) {
		case []byte:
			out[v.Name[1:]] = string(val)
		case nil:
			out[v.Name[1:]] = "absent"
		default:
			out[v.Name[1:]] = fmt.Sprint(gosnmp.ToBigInt(val))
		}
	}
	return out
}

type pduDocument struct {
	Agent         struct{ Model, Version string }
	GlobalMeasure struct {
		VoltageMv    int
		TotalCurrent int
	}
	Outputs []struct {
		ID      int
		Name    string
		State   int
		Current int
	}
}

// pduRequest is a request to the PDU's JSON face, with its lab login.
func pduRequest(t *testing.T, d *Component, method, path string) (int, []byte) {
	t.Helper()
	req, _ := http.NewRequest(method, "http://"+faceAddr(t, d, "http-api")+path, strings.NewReader("{}"))
	req.SetBasicAuth("ferrite", "ferrite")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, body
}

// TestFerritePDUServesItsStateOverSNMPAndHTTP: the SNMP agent and the JSON
// document answer one state, the outlets in the table as the document lists
// them, and the total is what the outlets draw.
func TestFerritePDUServesItsStateOverSNMPAndHTTP(t *testing.T) {
	d := startPDU(t)
	code, body := pduRequest(t, d, http.MethodGet, "/pdu.json")
	if code != http.StatusOK {
		t.Fatalf("GET /pdu.json: %d %s", code, body)
	}
	var doc pduDocument
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatalf("decode: %v\n%s", err, body)
	}
	if doc.Agent.Model != "PDU 4C" || len(doc.Outputs) != 4 {
		t.Fatalf("document = %+v, want the PDU 4C with four outputs", doc)
	}

	oids := []string{ferriteOIDVoltage, ferriteOIDCurrent}
	for n := 1; n <= 4; n++ {
		oids = append(oids, ferriteOutletOID(1, n), ferriteOutletOID(2, n), ferriteOutletOID(3, n))
	}
	got := pduSNMP(t, d, oids...)

	// Millivolts and milliamps, as an agent reports them; the document carries
	// the same units.
	if want := fmt.Sprint(doc.GlobalMeasure.VoltageMv); got[ferriteOIDVoltage] != want {
		t.Errorf("SNMP voltage = %q mV, document %d mV", got[ferriteOIDVoltage], doc.GlobalMeasure.VoltageMv)
	}
	if got[ferriteOIDCurrent] != fmt.Sprint(doc.GlobalMeasure.TotalCurrent) {
		t.Errorf("SNMP total current = %q mA, document %d", got[ferriteOIDCurrent], doc.GlobalMeasure.TotalCurrent)
	}
	sum, on := 0, 0
	for i, o := range doc.Outputs {
		n := i + 1
		if o.ID != n {
			t.Errorf("output %d is numbered %d", n, o.ID)
		}
		state := map[int]string{0: "off", 1: "on"}[o.State]
		if got[ferriteOutletOID(1, n)] != o.Name || got[ferriteOutletOID(2, n)] != state ||
			got[ferriteOutletOID(3, n)] != fmt.Sprint(o.Current) {
			t.Errorf("outlet %d: SNMP %q/%q/%q, document %q/%s/%d", n,
				got[ferriteOutletOID(1, n)], got[ferriteOutletOID(2, n)], got[ferriteOutletOID(3, n)], o.Name, state, o.Current)
		}
		sum += o.Current
		on += o.State
	}
	if sum != doc.GlobalMeasure.TotalCurrent {
		t.Errorf("the outlets draw %d mA, the total reports %d", sum, doc.GlobalMeasure.TotalCurrent)
	}
	if on == 0 || on == 4 {
		t.Errorf("%d of 4 outlets on at rest: the fleet's PDU should show a mix", on)
	}
}

// TestFerritePDUDocumentIsReadOnly: the status document cannot be written
// (switching is the control route's, not the document's), and a refused login
// reads nothing.
func TestFerritePDUDocumentIsReadOnly(t *testing.T) {
	d := startPDU(t)
	before := pduSNMP(t, d, ferriteOutletOID(2, 4))
	for _, method := range []string{http.MethodPost, http.MethodPut} {
		if code, _ := pduRequest(t, d, method, "/pdu.json"); code < 400 {
			t.Errorf("%s /pdu.json = %d, want a refusal", method, code)
		}
	}
	if after := pduSNMP(t, d, ferriteOutletOID(2, 4)); after[ferriteOutletOID(2, 4)] != before[ferriteOutletOID(2, 4)] {
		t.Errorf("outlet 4 moved from %v to %v", before, after)
	}

	req, _ := http.NewRequest(http.MethodGet, "http://"+faceAddr(t, d, "http-api")+"/pdu.json", nil)
	req.SetBasicAuth("ferrite", "wrong")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("a wrong password read %d, want 401", resp.StatusCode)
	}
}

// pduSwitch posts body to the PDU's outlet control route as user/password.
func pduSwitch(t *testing.T, d *Component, password, body string) (int, []byte) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, "http://"+faceAddr(t, d, "http-api")+"/api/outlets/state", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth("ferrite", password)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /api/outlets/state: %v", err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

// pduTickLoad runs one load_drift step, the behavior that zeroes an off
// outlet's current and sums the total.
func pduTickLoad(t *testing.T, d *Component) {
	t.Helper()
	if !d.TickBehavior("load_drift") {
		t.Fatalf("no load_drift behavior; have %v", d.Behaviors())
	}
}

// pduOutput reads outlet n (numbered from 1) from the status document.
func pduOutput(t *testing.T, d *Component, n int) (state, current int) {
	t.Helper()
	code, body := pduRequest(t, d, http.MethodGet, "/pdu.json")
	if code != http.StatusOK {
		t.Fatalf("GET /pdu.json: %d %s", code, body)
	}
	var doc pduDocument
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatalf("decode: %v\n%s", err, body)
	}
	o := doc.Outputs[n-1]
	return o.State, o.Current
}

// TestFerritePDUSwitchesAnOutlet (#1653): the http-api face's control route
// switches one outlet by its id; SNMP and the document both read the cut, the
// outlet's current drops to 0 at once and rises again the moment it is
// switched on (#3771), and the total follows. Only the named outlet moves.
func TestFerritePDUSwitchesAnOutlet(t *testing.T) {
	d := startPDU(t)
	stateOID := ferriteOutletOID(2, 2)

	code, body := pduSwitch(t, d, "ferrite", `{"outlet": 2, "state": "off"}`)
	if code != http.StatusOK {
		t.Fatalf("switch outlet 2 off: %d %s", code, body)
	}
	var ack struct {
		OK     bool   `json:"ok"`
		Outlet int    `json:"outlet"`
		State  string `json:"state"`
	}
	if err := json.Unmarshal(body, &ack); err != nil || !ack.OK || ack.Outlet != 2 || ack.State != "off" {
		t.Fatalf("ack = %s (%v), want ok for outlet 2 off", body, err)
	}
	if got := pduSNMP(t, d, stateOID)[stateOID]; got != "off" {
		t.Errorf("SNMP outlet 2 state = %q, want off", got)
	}
	if state, _ := pduOutput(t, d, 2); state != 0 {
		t.Errorf("document outlet 2 state = %d, want 0 (off)", state)
	}
	for _, n := range []int{1, 3} {
		if got := pduSNMP(t, d, ferriteOutletOID(2, n))[ferriteOutletOID(2, n)]; got != "on" {
			t.Errorf("outlet %d reads %q after outlet 2 was switched, want on", n, got)
		}
	}

	if _, current := pduOutput(t, d, 2); current != 0 {
		t.Errorf("outlet 2 draws %d mA the moment it is switched off, want 0", current)
	}
	pduTickLoad(t, d)
	if _, current := pduOutput(t, d, 2); current != 0 {
		t.Errorf("outlet 2 draws %d mA after a drift step while off, want 0", current)
	}
	sum := 0
	for n := 1; n <= 4; n++ {
		_, c := pduOutput(t, d, n)
		sum += c
	}
	if got := pduSNMP(t, d, ferriteOIDCurrent)[ferriteOIDCurrent]; got != fmt.Sprint(sum) {
		t.Errorf("total = %s mA, the outlets draw %d", got, sum)
	}

	if code, body := pduSwitch(t, d, "ferrite", `{"outlet": 2, "state": "on"}`); code != http.StatusOK {
		t.Fatalf("switch outlet 2 on: %d %s", code, body)
	}
	// Back on, it draws at once (#3771), before the next load tick.
	if state, current := pduOutput(t, d, 2); state != 1 || current < 100 {
		t.Errorf("outlet 2 the moment it is switched on: state %d, %d mA; want on and drawing", state, current)
	}
	pduTickLoad(t, d)
	if got := pduSNMP(t, d, stateOID)[stateOID]; got != "on" {
		t.Errorf("SNMP outlet 2 state = %q after on, want on", got)
	}
	if state, current := pduOutput(t, d, 2); state != 1 || current < 100 {
		t.Errorf("outlet 2 after on and a drift step: state %d, %d mA; want on and drawing", state, current)
	}
}

// TestFerritePDURefusesABadSwitch (#1653): an outlet the PDU does not have,
// a state that is neither on nor off, and a wrong password are each refused,
// and none of them moves any outlet.
func TestFerritePDURefusesABadSwitch(t *testing.T) {
	d := startPDU(t)
	var oids []string
	for n := 1; n <= 4; n++ {
		oids = append(oids, ferriteOutletOID(2, n))
	}
	before := pduSNMP(t, d, oids...)
	for _, tc := range []struct {
		name, password, body string
		want                 int
	}{
		{"outlet 0", "ferrite", `{"outlet": 0, "state": "off"}`, http.StatusBadRequest},
		{"outlet 5", "ferrite", `{"outlet": 5, "state": "off"}`, http.StatusBadRequest},
		{"no outlet", "ferrite", `{"state": "off"}`, http.StatusBadRequest},
		{"unknown state", "ferrite", `{"outlet": 2, "state": "cycle"}`, http.StatusBadRequest},
		{"wrong password", "wrong", `{"outlet": 2, "state": "off"}`, http.StatusUnauthorized},
	} {
		if code, body := pduSwitch(t, d, tc.password, tc.body); code != tc.want {
			t.Errorf("%s: %d %s, want %d", tc.name, code, body, tc.want)
		}
	}
	after := pduSNMP(t, d, oids...)
	for _, oid := range oids {
		if after[oid] != before[oid] {
			t.Errorf("%s moved from %q to %q on a refused switch", oid, before[oid], after[oid])
		}
	}
}

// TestFerritePDUDrifts: the mains wobbles in its band, an outlet that is on
// draws within its range and one that is off draws nothing, and the total is
// always the sum of the outlets.
func TestFerritePDUDrifts(t *testing.T) {
	d := startPDU(t)
	tick := func(name string) {
		t.Helper()
		if !d.TickBehavior(name) {
			t.Fatalf("no %s behavior; have %v", name, d.Behaviors())
		}
	}
	read := func(path string) float64 {
		f, _, err := toFloat(d.ReadPath(path))
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		return f
	}
	for i := 0; i < 30; i++ {
		tick("mains_drift")
		if v := read("status.mains.voltage_mv"); v < 226000 || v > 234000 {
			t.Fatalf("voltage after %d ticks = %v mV, outside 226000 to 234000", i+1, v)
		}
		tick("load_drift")
		total := 0.0
		for n := 0; n < 4; n++ {
			c := read(fmt.Sprintf("status.outlets.%d.current_ma", n))
			if d.ReadPath(fmt.Sprintf("status.outlets.%d.state", n)) == "on" {
				if c < 100 || c > 1200 {
					t.Fatalf("outlet %d draws %v mA after %d ticks, outside 100 to 1200", n+1, c, i+1)
				}
			} else if c != 0 {
				t.Fatalf("outlet %d is off and draws %v mA", n+1, c)
			}
			total += c
		}
		if got := read("status.load.total_current_ma"); got != total {
			t.Fatalf("total after %d ticks = %v mA, the outlets draw %v", i+1, got, total)
		}
	}
}

// The console's fire reads a cell of the outlet table the way the agent
// does (#3855): the table is a subtree, and the fire used to know only the
// single OIDs, so every cell read "noSuchObject".
func TestFerritePDUConsoleFireReadsAnOutletCell(t *testing.T) {
	d := startPDU(t)
	res := d.Operate(Operation{Kind: "snmp", OID: ferriteOutletOID(3, 3)})
	if res.Error != "" || res.Body != "650" {
		t.Fatalf("fire of outlet 3's current = %+v, want 650", res)
	}
	if res := d.Operate(Operation{Kind: "snmp", OID: ferriteOutletOID(3, 9)}); res.Error == "" {
		t.Fatalf("fire of a row the table lacks answered %+v, want noSuchObject", res)
	}
}
