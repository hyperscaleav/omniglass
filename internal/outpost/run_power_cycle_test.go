//go:build linux

package outpost_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
)

// Power cycling a component from its own page over the real wire (#3753): the
// command is the component's, its PDU or switch switches the outlet or port,
// and it settles on that one's next walks, on the shipped 30 s schedule.

// waitForSupply waits until the component's power read names what feeds it
// and would cycle it: a switch port counts once its draw is read.
func waitForSupply(t *testing.T, s *httpStack, owner, component string) {
	t.Helper()
	var power struct {
		CommandType string `json:"command_type"`
		Refusal     string `json:"refusal"`
	}
	for deadline := time.Now().Add(patience(45 * time.Second)); ; time.Sleep(100 * time.Millisecond) {
		power.CommandType, power.Refusal = "", ""
		s.api(owner, http.MethodGet, "/components/"+component+"/power", nil, &power)
		if power.CommandType != "" && power.Refusal == "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("what feeds %s = %+v, want it ready to cycle", component, power)
		}
	}
}

// runCycle issues a cycle on component and waits for it to settle.
func runCycle(t *testing.T, s *httpStack, owner, component, commandType string) waitedCommand {
	t.Helper()
	var cmd waitedCommand
	if code := s.api(owner, http.MethodPost, "/components/"+component+"/commands:issue",
		map[string]any{"command_type": commandType}, &cmd); code >= 300 {
		t.Fatalf("issue %s on %s = %d", commandType, component, code)
	}
	for deadline := time.Now().Add(patience(45 * time.Second)); cmd.Status != "settled"; {
		if time.Now().After(deadline) || cmd.Status == "failed" || cmd.Status == "timed-out" {
			t.Fatalf("%s = %+v, want settled after the cycle", commandType, cmd)
		}
		time.Sleep(100 * time.Millisecond)
		s.api(owner, http.MethodGet, fmt.Sprintf("/components/%s/commands/%d", component, cmd.ID), nil, &cmd)
	}
	return cmd
}

func TestAPowerCycleGoesThroughThePDUsOutlet(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server + the simulator")
	}
	var pduProfile, sensorProfile string
	s := newHTTPStack(t, "edge-cycle", nil, func(store *fleetShape) []string {
		pduProfile = driverProfile(t, store, "ferrite-pdu-snmp")
		sensorProfile = driverProfile(t, store, "tessellate-census-http")
		return []string{pduProfile, sensorProfile}
	})
	owner := s.ownerToken()
	pdu := s.devices[pduProfile]
	s.community("pdu-community", "public")
	s.secret("pdu-login", "basic-auth", map[string]string{"username": "ferrite", "password": "ferrite"})
	s.component("power-1")
	s.attachHTTP("power-1", "ferrite-pdu-snmp", "edge-cycle", map[string]string{
		"host": s.ips[pduProfile], "port": fmt.Sprint(s.facePort(pduProfile, "snmp")), "community": "pdu-community"})
	s.attachHTTP("power-1", "ferrite-pdu-api", "edge-cycle", map[string]string{
		"host": s.ips[pduProfile], "port": fmt.Sprint(s.httpPort(pduProfile)), "login": "pdu-login"})
	s.fastDriver("tessellate-census-http", "sensor-fast")
	s.component("sensor-1")
	s.secret("census-key", "api-key", map[string]string{"key": "census-lab-key"})
	web := s.attachHTTP("sensor-1", "sensor-fast", "edge-cycle", map[string]string{
		"host": s.ips[sensorProfile], "port": fmt.Sprint(s.httpPort(sensorProfile)), "key": "census-key"})
	if code := s.api(owner, http.MethodPost, "/relationships",
		map[string]any{"type": "connection", "kind": "power-cord", "upstream": "power-1", "upstream_port": "2", "downstream_kind": "component", "downstream": "sensor-1"}, nil); code >= 300 {
		t.Fatalf("plug sensor-1 into power-1 outlet 2 = %d", code)
	}
	s.setDisruption("power-cycle", 60*time.Second, 120*time.Second)
	s.runOutpostReporting("edge-cycle", time.Second)
	s.waitForAt("power-1", "outlet-state", "2", is("on"), "outlet 2 on, from the first walk")

	cmd := runCycle(t, s, owner, "sensor-1", "power-cycle")
	if got := fmt.Sprint(pdu.ReadPath("status.outlets.1.state")); got != "on" {
		t.Errorf("simulated outlet 2 = %q once settled, want on", got)
	}
	if after := cmd.settledAfter(t); after < 10*time.Second {
		t.Errorf("settled %v after issue, before the cycle could have run", after)
	}
	s.waitFor("sensor-1", web.Name, probekeys.EndpointRejection, func(v string) bool {
		return strings.HasPrefix(v, "disrupted ") && strings.Contains(v, fmt.Sprintf("command-%d", cmd.ID))
	}, "held by the power cycle")
}

func TestAPoECycleGoesThroughTheSwitchsPort(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server + the simulator")
	}
	s := newPortPoeStack(t, "edge-poe-cycle", false)
	s.component("camera-1")
	if code := s.api(s.owner, http.MethodPost, "/relationships",
		map[string]any{"type": "connection", "kind": "network-link", "upstream": "switch-1", "upstream_port": "ge2", "downstream_kind": "component", "downstream": "camera-1"}, nil); code >= 300 {
		t.Fatalf("plug camera-1 into switch-1 ge2 = %d", code)
	}
	s.waitForAt("switch-1", "poe-state", "ge2", is("on"), "ge2 on, from the first walk")
	// A switch simulated alone has nothing plugged in. Plug a peer into ge2, so
	// it draws power: the draw is what says the port powers the camera.
	dev := s.devices[s.profile]
	state := dev.State()
	ge2 := state["status"].(map[string]any)["ports"].([]any)[1].(map[string]any)
	ge2["neighbor_host"], ge2["poe_mw"] = "camera-1", 12000
	dev.SetState(state, 2)
	waitForSupply(t, s.httpStack, s.owner, "camera-1")
	runCycle(t, s.httpStack, s.owner, "camera-1", "poe-cycle")
}
