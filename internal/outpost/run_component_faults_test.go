//go:build linux

package outpost_test

import (
	"fmt"
	"testing"

	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/impair"
)

// plant holds the named faults on simulated components as an operator's
// impairment does (#3175, #3220): the simulator resolves each to pins and its
// arbiter holds them under the operator's source, every component at once
// (the source's wants are replaced whole). The outpost restarts so it polls at
// once rather than at its next interval.
func (s *httpStack) plant(outpostName string, faults map[*sim.Component][]string) {
	s.t.Helper()
	wants := map[string]sim.Want{}
	for dev, names := range faults {
		planted := make([]impair.ComponentFault, len(names))
		for i, n := range names {
			planted[i] = impair.ComponentFault{Name: n}
		}
		pins, err := dev.FaultPins(planted)
		if err != nil {
			s.t.Fatal(err)
		}
		wants[dev.ComponentID] = sim.Want{Pins: pins}
	}
	arb := s.engine.Arbiter()
	arb.Set("operator", wants)
	if _, errs := arb.Settle(s.engine.Components()); len(errs) != 0 {
		s.t.Fatal(errs)
	}
	s.runOutpost(outpostName)
}

// lift clears every fault the operator planted, and the component's own
// behaviors take their paths back.
func (s *httpStack) lift(outpostName string) {
	s.t.Helper()
	arb := s.engine.Arbiter()
	arb.Release("operator")
	if _, errs := arb.Settle(s.engine.Components()); len(errs) != 0 {
		s.t.Fatal(errs)
	}
	s.runOutpost(outpostName)
}

// TestOutpostTeachingGearFaultsReadThroughTheShippedDrivers (#3220): the
// faults a capture appliance, a document camera and a lectern computer suffer
// inside themselves, planted as an operator plants them, read through each
// one's shipped driver over its real wire (https with the appliance key, http
// with the camera's basic login, http with the agent key), and read healthy
// again once lifted.
func TestOutpostTeachingGearFaultsReadThroughTheShippedDrivers(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server + the simulator")
	}
	var capture, folio, lectern string
	s := newHTTPStack(t, "edge-gear", nil, func(store *fleetShape) []string {
		capture = driverProfile(t, store, "shinra-capture-api")
		folio = driverProfile(t, store, "kestrel-folio-api")
		lectern = driverProfile(t, store, "basalt-agent-api")
		return []string{capture, folio, lectern}
	})
	s.secret("capture-key", "api-key", map[string]string{"key": "capture-lab-key"})
	s.secret("folio-login", "basic-auth", map[string]string{"username": "admin", "password": "kestrel"})
	s.secret("agent-key", "api-key", map[string]string{"key": "basalt-agent-key"})
	for _, c := range []string{"recorder-1", "doccam-1", "lectern-1"} {
		s.component(c)
	}
	capEP := s.attachHTTP("recorder-1", "shinra-capture-api", "edge-gear", map[string]string{
		"host": s.ips[capture], "port": fmt.Sprint(s.httpPort(capture)), "key": "capture-key"})
	camEP := s.attachHTTP("doccam-1", "kestrel-folio-api", "edge-gear", map[string]string{
		"host": s.ips[folio], "port": fmt.Sprint(s.httpPort(folio)), "login": "folio-login"})
	pcEP := s.attachHTTP("lectern-1", "basalt-agent-api", "edge-gear", map[string]string{
		"host": s.ips[lectern], "port": fmt.Sprint(s.httpPort(lectern)), "key": "agent-key"})
	s.runOutpost("edge-gear")

	healthy := func() {
		t.Helper()
		s.waitMetric("recorder-1", capEP.Name, "storage-utilization", func(v float64) bool { return v < 0.9 }, "a disk with room")
		s.waitFor("recorder-1", capEP.Name, "recording-state", func(v string) bool { return v == "idle" || v == "recording" || v == "processing" },
			"what the recorder is doing")
		s.waitFor("doccam-1", camEP.Name, "lamp-state", is("on"), "its lamp lit")
		s.waitMetric("lectern-1", pcEP.Name, "heartbeat-age", func(v float64) bool { return v < 60 }, "a heartbeat inside its interval")
	}
	healthy()

	s.plant("edge-gear", map[*sim.Component][]string{
		s.devices[capture]: {"storage-full", "recording-failed"},
		s.devices[folio]:   {"lamp-out"},
		s.devices[lectern]: {"agent-stale"},
	})
	s.waitMetric("recorder-1", capEP.Name, "storage-utilization", func(v float64) bool { return v > 0.95 }, "a disk past 95% full")
	s.waitFor("recorder-1", capEP.Name, "recording-state", is("failed"), "its recorder failed")
	s.waitFor("doccam-1", camEP.Name, "lamp-state", is("failed"), "its lamp failed")
	s.waitMetric("lectern-1", pcEP.Name, "heartbeat-age", func(v float64) bool { return v > 300 }, "a heartbeat five intervals stale")

	s.lift("edge-gear")
	healthy()
}
