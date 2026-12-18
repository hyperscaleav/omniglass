//go:build linux

package outpost_test

import (
	"fmt"
	"testing"
	"time"
)

// TestOutpostFerritePDUReadsOutletsCurrentAndVoltage (#1368): the shipped
// ferrite-pdu-snmp driver on the simulated power conditioner's SNMP face lands
// the state of each outlet, the total current in amperes and the input voltage
// in volts, beside its identity and uptime. The outlets are a table (#2891):
// each is an instance of outlet-state named by its outlet number, observed by
// the snmp endpoint.
func TestOutpostFerritePDUReadsOutletsCurrentAndVoltage(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server + the simulator")
	}
	var pdu string
	s := newHTTPStack(t, "edge-pdu", nil, func(store *fleetShape) []string {
		pdu = driverProfile(t, store, "ferrite-pdu-snmp")
		return []string{pdu}
	})
	s.community("pdu-community", "public")
	s.component("power-1")
	dev := s.devices[pdu]
	var snmpPort int
	for _, f := range dev.Faces() {
		if f.Protocol == "snmp" {
			snmpPort = int(f.Addr.Port())
		}
	}
	ep := s.attachHTTP("power-1", "ferrite-pdu-snmp", "edge-pdu", map[string]string{
		"host": s.ips[pdu], "port": fmt.Sprint(snmpPort), "community": "pdu-community"})
	s.runOutpost("edge-pdu")

	s.waitFor("power-1", ep.Name, "endpoint-responsive", is("up"), "up: the agent answered")
	s.waitFor("power-1", ep.Name, "model-number", is(fmt.Sprint(dev.ReadPath("configuration.device.model"))), "the model, sysDescr")
	s.waitFor("power-1", ep.Name, "serial-number", is(fmt.Sprint(dev.ReadPath("configuration.device.serial"))), "the serial, off the Ferrite arc")
	s.waitFor("power-1", ep.Name, "firmware-version", is(fmt.Sprint(dev.ReadPath("configuration.firmware.version"))), "the firmware")
	for n := 1; n <= 4; n++ {
		want := fmt.Sprint(dev.ReadPath(fmt.Sprintf("status.outlets.%d.state", n-1)))
		s.waitForAt("power-1", "outlet-state", fmt.Sprint(n), is(want), fmt.Sprintf("outlet %d as the PDU holds it", n))
	}

	metric := func(key string, ok func(float64) bool) float64 {
		t.Helper()
		deadline := time.Now().Add(patience(20 * time.Second))
		for {
			if v, has := s.metric("power-1", ep.Name, key); has && ok(v) {
				return v
			}
			if time.Now().After(deadline) {
				v, has := s.metric("power-1", ep.Name, key)
				t.Fatalf("%s = %v (%v)", key, v, has)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	// The agent reports millivolts and milliamps; the driver lands the canon's
	// volts and amperes.
	metric("voltage", func(v float64) bool { return v >= 226 && v <= 234 })
	metric("current", func(v float64) bool { return v > 0.1 && v < 5 })
	metric("uptime", func(v float64) bool { return v >= 0 })
	// What each outlet draws, in amperes, under the outlet's own number; the
	// spare is off and draws nothing (#3634).
	for n, ok := range map[int]func(float64) bool{
		1: func(v float64) bool { return v > 0.05 && v < 2 },
		4: func(v float64) bool { return v == 0 },
	} {
		deadline := time.Now().Add(patience(20 * time.Second))
		for {
			v, err := s.gw.LatestMetricInstance(s.ctx, "power-1", "outlet-current", fmt.Sprint(n))
			if err == nil && v != nil && ok(v.Value) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("outlet-current[%d] = %+v (%v)", n, v, err)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
}

// latestInstance is the newest live reading of one instance of a key on comp.
func (s *gateStack) latestInstance(comp, key, instance string) string {
	v, err := s.gw.LatestProperty(s.ctx, comp, key, instance)
	if err != nil || v == nil {
		return ""
	}
	return v.Value
}

// waitForAt waits for one instance of a key on comp to read as ok wants.
func (s *gateStack) waitForAt(comp, key, instance string, ok func(string) bool, what string) {
	s.t.Helper()
	deadline := time.Now().Add(patience(20 * time.Second))
	for time.Now().Before(deadline) {
		if ok(s.latestInstance(comp, key, instance)) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	s.t.Fatalf("%s[%s] on %s = %q, want %s", key, instance, comp, s.latestInstance(comp, key, instance), what)
}
