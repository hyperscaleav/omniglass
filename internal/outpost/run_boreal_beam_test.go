//go:build linux

package outpost_test

import (
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/impair"
)

// TestOutpostBorealBeamReadsItsProjectorState (#899): the shipped
// boreal-beam-snmp driver on the simulated projector's SNMP face lands the
// projector's own state beside its identity: power, light-source hours, the
// shutter and the input. A shutter closed and an input switched on the
// projector read back on the next poll.
func TestOutpostBorealBeamReadsItsProjectorState(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server + the simulator")
	}
	var beam string
	s := newHTTPStack(t, "edge-beam", nil, func(store *fleetShape) []string {
		beam = driverProfile(t, store, "boreal-beam-snmp")
		return []string{beam}
	})
	s.community("beam-community", "public")
	s.component("projector-1")
	dev := s.devices[beam]
	var snmpPort int
	for _, f := range dev.Faces() {
		if f.Protocol == "snmp" {
			snmpPort = int(f.Addr.Port())
		}
	}
	ep := s.attachHTTP("projector-1", "boreal-beam-snmp", "edge-beam", map[string]string{
		"host": s.ips[beam], "port": fmt.Sprint(snmpPort), "community": "beam-community"})
	s.runOutpost("edge-beam")

	s.waitFor("projector-1", ep.Name, "endpoint-responsive", is("up"), "up: the agent answered")
	s.waitFor("projector-1", ep.Name, "model-number", is(fmt.Sprint(dev.ReadPath("configuration.device.model"))), "the model, sysDescr")
	s.waitFor("projector-1", ep.Name, "serial-number", is(fmt.Sprint(dev.ReadPath("configuration.device.serial"))), "the serial, off the Boreal arc")
	s.waitFor("projector-1", ep.Name, "firmware-version", is(fmt.Sprint(dev.ReadPath("configuration.firmware.version"))), "the firmware")
	s.waitFor("projector-1", ep.Name, "power-state", is("on"), "on at rest")
	s.waitFor("projector-1", ep.Name, "shutter-state", is("open"), "open at rest")
	s.waitFor("projector-1", ep.Name, "video-input", is("hdmi1"), "hdmi1 at rest")
	// The light source ages only by the minute, so the first poll reads the
	// profile's starting hours, give or take a tick.
	start, _ := strconv.ParseFloat(fmt.Sprint(dev.ReadPath("status.projector.light_source_hours")), 64)
	deadline := time.Now().Add(patience(20 * time.Second))
	for {
		if h, ok := s.metric("projector-1", ep.Name, "light-source-hours"); ok && h >= start-0.1 && h <= start+0.1 {
			break
		}
		if time.Now().After(deadline) {
			h, ok := s.metric("projector-1", ep.Name, "light-source-hours")
			t.Fatalf("light-source-hours = %v (%v), want about %v", h, ok, start)
		}
		time.Sleep(50 * time.Millisecond)
	}

	// What an AV team services it for (#3175): the rated life and the life
	// left, the filter and the signal on the selected input, healthy at rest.
	s.waitFor("projector-1", ep.Name, "signal-state", is("present"), "present: the room's source on hdmi1 sends")
	s.waitFor("projector-1", ep.Name, "filter-state", is("clean"), "clean: inside its interval")
	metricNear := func(key string, ok func(float64) bool, what string) {
		t.Helper()
		deadline := time.Now().Add(patience(20 * time.Second))
		for {
			if v, got := s.metric("projector-1", ep.Name, key); got && ok(v) {
				return
			}
			if time.Now().After(deadline) {
				v, got := s.metric("projector-1", ep.Name, key)
				t.Fatalf("%s = %v (%v), want %s", key, v, got, what)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	metricNear("light-source-rated-hours", func(v float64) bool { return v == 20000 }, "20,000")
	metricNear("light-source-life", func(v float64) bool { return v > 0.3 && v < 0.4 }, "about 0.38")

	// The faults planted inside it, as an operator's impairment plants them:
	// the simulator holds their state through its arbiter, the shipped driver
	// reads them off the SNMP face, and clearing them reads healthy again.
	arb := s.engine.Arbiter()
	pins, err := dev.FaultPins([]impair.ComponentFault{{Name: "lamp-near-end"}, {Name: "filter-due"}, {Name: "no-sync"}})
	if err != nil {
		t.Fatal(err)
	}
	arb.Set("operator", map[string]sim.Want{dev.ComponentID: {Pins: pins}})
	if _, errs := arb.Settle(s.engine.Components()); len(errs) != 0 {
		t.Fatal(errs)
	}
	s.runOutpost("edge-beam")
	s.waitFor("projector-1", ep.Name, "signal-state", is("absent"), "absent: no-sync on the selected input")
	s.waitFor("projector-1", ep.Name, "filter-state", is("due"), "due: past its clean interval")
	metricNear("light-source-life", func(v float64) bool { return v <= 0.03 }, "at most 0.03, near its end")
	arb.Release("operator")
	if _, errs := arb.Settle(s.engine.Components()); len(errs) != 0 {
		t.Fatal(errs)
	}
	s.runOutpost("edge-beam")
	s.waitFor("projector-1", ep.Name, "signal-state", is("present"), "present again, cleared")
	s.waitFor("projector-1", ep.Name, "filter-state", is("clean"), "clean again, cleared")
	metricNear("light-source-life", func(v float64) bool { return v > 0.3 }, "its life back, cleared")

	// The shutter closed and the input switched on the projector's web admin.
	for _, op := range []sim.Operation{
		{Kind: "http", Method: "POST", Path: "/api/projector/shutter", Body: `{"shutter": "closed"}`},
		{Kind: "http", Method: "POST", Path: "/api/projector/input", Body: `{"input": "hdmi2"}`},
	} {
		if res := dev.Operate(op); res.Status != 200 {
			t.Fatalf("%s: %+v", op.Path, res)
		}
	}
	s.runOutpost("edge-beam") // a restarted outpost polls at once, rather than in 30s
	s.waitFor("projector-1", ep.Name, "shutter-state", is("closed"), "closed, set over HTTP")
	s.waitFor("projector-1", ep.Name, "video-input", is("hdmi2"), "hdmi2, set over HTTP")
}
