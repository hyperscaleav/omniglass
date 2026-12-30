//go:build linux

package outpost_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// portPoeStack is a simulated Gantry switch read by gantry-poe-snmp's walk
// and switched by gantry-poe-api, both attached to one component, and the
// operator that issues commands to it.
type portPoeStack struct {
	*httpStack
	owner   string
	profile string
}

func newPortPoeStack(t *testing.T, outpost string, everyDriver bool) *portPoeStack {
	t.Helper()
	var profile string
	s := newHTTPStack(t, outpost, nil, func(store *fleetShape) []string {
		profile = driverProfile(t, store, "gantry-poe-snmp")
		return []string{profile}
	})
	s.community("sw-community", "public")
	s.secret("sw-login", "basic-auth", map[string]string{"username": "gantry", "password": "gantry"})
	s.component("switch-1")
	snmp := "gantry-poe-snmp"
	if everyDriver {
		s.fastDriver("gantry-poe-snmp", "sw-snmp-fast")
		snmp = "sw-snmp-fast"
	}
	s.attachHTTP("switch-1", snmp, outpost, map[string]string{
		"host": s.ips[profile], "port": fmt.Sprint(s.facePort(profile, "snmp")), "community": "sw-community"})
	s.attachHTTP("switch-1", "gantry-poe-api", outpost, map[string]string{
		"host": s.ips[profile], "port": fmt.Sprint(s.httpPort(profile)), "login": "sw-login"})
	s.runOutpostReporting(outpost, time.Second)
	return &portPoeStack{httpStack: s, owner: s.ownerToken(), profile: profile}
}

// issue sends set-port-poe to the switch and returns the command once it has
// left its first state, failing the test when the door refuses it.
func (s *portPoeStack) issue(t *testing.T, port, state string) waitedCommand {
	t.Helper()
	var cmd waitedCommand
	if code := s.api(s.owner, http.MethodPost, "/components/switch-1/commands:issue",
		map[string]any{"command_type": "set-port-poe", "params": map[string]any{"port": port, "state": state}}, &cmd); code >= 300 {
		t.Fatalf("issue set-port-poe %s %s = %d", port, state, code)
	}
	return cmd
}

func (s *portPoeStack) poll(t *testing.T, cmd waitedCommand, until string, within time.Duration) waitedCommand {
	t.Helper()
	for deadline := time.Now().Add(patience(within)); cmd.Status != until; {
		if time.Now().After(deadline) || cmd.Status == "failed" || cmd.Status == "timed-out" || cmd.Status == "settled" {
			t.Fatalf("set-port-poe = %+v, want %s", cmd, until)
		}
		time.Sleep(50 * time.Millisecond)
		s.api(s.owner, http.MethodGet, fmt.Sprintf("/components/switch-1/commands/%d", cmd.ID), nil, &cmd)
	}
	return cmd
}

// TestSetPortPoeSettlesOnThePortsWalk (#4168): over the real wire, a simulated
// Gantry switch read by gantry-poe-snmp's walk and switched by gantry-poe-api,
// each port shows its power state, set-port-poe {port: ge2, state: off} turns
// the simulated port's power off, and the command settles when the walk reads
// ge2 off, from the snmp endpoint though the http one switched it. State on
// settles on the walk reading it on. Neither touches another port.
func TestSetPortPoeSettlesOnThePortsWalk(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server + the simulator")
	}
	s := newPortPoeStack(t, "edge-poe", true)
	sw := s.devices[s.profile]
	s.waitForAt("switch-1", "poe-state", "ge2", is("on"), "ge2 on, as the switch starts")
	s.waitForAt("switch-1", "poe-state", "ge8", is("on"), "ge8 on, as the switch starts")

	settle := func(state string) waitedCommand {
		t.Helper()
		cmd := s.issue(t, "ge2", state)
		for deadline := time.Now().Add(patience(30 * time.Second)); cmd.Status != "settled"; {
			if time.Now().After(deadline) || cmd.Status == "failed" || cmd.Status == "timed-out" {
				t.Fatalf("set-port-poe %s = %+v, want settled on the walk", state, cmd)
			}
			time.Sleep(50 * time.Millisecond)
			s.api(s.owner, http.MethodGet, fmt.Sprintf("/components/switch-1/commands/%d", cmd.ID), nil, &cmd)
		}
		return cmd
	}
	off := settle("off")
	if got := fmt.Sprint(sw.ReadPath("status.ports.1.poe")); got != "off" {
		t.Fatalf("simulated ge2 = %q after set-port-poe off settled, want off", got)
	}
	if got := fmt.Sprint(sw.ReadPath("status.ports.0.poe")); got != "on" {
		t.Errorf("simulated ge1 = %q after ge2 was turned off, want it left on", got)
	}
	if off.SettledBy != "observation" {
		t.Errorf("set-port-poe off settled by %q, want the walk's observation", off.SettledBy)
	}
	if got := s.latestInstance("switch-1", "poe-state", "ge2"); got != "off" {
		t.Errorf("poe-state[ge2] = %q once the command settled, want off", got)
	}
	settle("on")
	if got := fmt.Sprint(sw.ReadPath("status.ports.1.poe")); got != "on" {
		t.Errorf("simulated ge2 = %q after set-port-poe on settled, want on", got)
	}
}

// TestSetPortPoeCycleSettlesAfterOffThenOn (#4168): a cycle of ge2 cuts the
// port, the simulated switch brings it back on after its 5 s cycle delay,
// and the command settles only once the walk has seen it off and a complete
// walk confirms it on 10 s or more after issue, never on the on from before
// the cycle.
func TestSetPortPoeCycleSettlesAfterOffThenOn(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server + the simulator")
	}
	s := newPortPoeStack(t, "edge-poe-cycle", true)
	sw := s.devices[s.profile]
	s.waitForAt("switch-1", "poe-state", "ge2", is("on"), "ge2 on, as the switch starts")

	cmd := s.issue(t, "ge2", "cycle")
	sawOff := false
	for deadline := time.Now().Add(patience(45 * time.Second)); cmd.Status != "settled"; {
		if time.Now().After(deadline) || cmd.Status == "failed" || cmd.Status == "timed-out" {
			t.Fatalf("set-port-poe cycle = %+v, want settled after the cycle", cmd)
		}
		if fmt.Sprint(sw.ReadPath("status.ports.1.poe")) == "off" {
			sawOff = true
		}
		time.Sleep(50 * time.Millisecond)
		s.api(s.owner, http.MethodGet, fmt.Sprintf("/components/switch-1/commands/%d", cmd.ID), nil, &cmd)
	}
	if !sawOff {
		t.Error("the simulated ge2 was never seen off during the cycle")
	}
	// The command's own times, both the database's: this process's clock starts
	// only once the issue has answered.
	issued, err := time.Parse(time.RFC3339Nano, cmd.IssuedAt)
	if err != nil {
		t.Fatal(err)
	}
	if cmd.SettledAt == nil {
		t.Fatalf("a settled command with no settled_at: %+v", cmd)
	}
	settled, err := time.Parse(time.RFC3339Nano, *cmd.SettledAt)
	if err != nil {
		t.Fatal(err)
	}
	if since := settled.Sub(issued); since < 10*time.Second {
		t.Errorf("the cycle settled %v after issue, before its 10 s settle delay", since)
	}
	if got := fmt.Sprint(sw.ReadPath("status.ports.1.poe")); got != "on" {
		t.Errorf("simulated ge2 = %q after the cycle settled, want on", got)
	}
}

// TestACycleSettlesOnTheShippedWalk (#4168): with the shipped gantry-poe-snmp
// walking every 30 s and the simulated switch's 5 s cycle, the settle watch
// reads the port table every second while the command is unsettled, so the
// walk sees the port off and then on and the cycle settles well inside one
// 30 s slot.
func TestACycleSettlesOnTheShippedWalk(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server + the simulator")
	}
	s := newPortPoeStack(t, "edge-poe-shipped", false)
	s.waitForAt("switch-1", "poe-state", "ge2", is("on"), "ge2 on, from the first walk")
	cmd := s.issue(t, "ge2", "cycle")
	issued := time.Now()
	for deadline := time.Now().Add(patience(28 * time.Second)); cmd.Status != "settled"; {
		if time.Now().After(deadline) || cmd.Status == "failed" || cmd.Status == "timed-out" {
			t.Fatalf("set-port-poe cycle on the shipped 30 s walk = %+v after %v, want settled inside one slot", cmd, time.Since(issued))
		}
		time.Sleep(100 * time.Millisecond)
		s.api(s.owner, http.MethodGet, fmt.Sprintf("/components/switch-1/commands/%d", cmd.ID), nil, &cmd)
	}
}

// TestSetPortPoeOnAPortTheSwitchHasNotReportedIsRefused (#4168): once the
// switch's port table has been read, a command naming a port it did not
// report is refused at the door, as an outlet is, and says which ports the
// table holds.
func TestSetPortPoeOnAPortTheSwitchHasNotReportedIsRefused(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server + the simulator")
	}
	s := newPortPoeStack(t, "edge-poe-refuse", true)
	s.waitForAt("switch-1", "poe-state", "ge8", is("on"), "ge8 on, from the first walk")
	body, _ := json.Marshal(map[string]any{"command_type": "set-port-poe", "params": map[string]any{"port": "ge99", "state": "off"}})
	req, err := http.NewRequestWithContext(s.ctx, http.MethodPost, s.apiURL+"/api/v1/components/switch-1/commands:issue", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+s.owner)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var refusal struct {
		Detail string `json:"detail"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&refusal); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("set-port-poe on ge99 = %d %q, want 422", resp.StatusCode, refusal.Detail)
	}
	if !strings.Contains(refusal.Detail, "ge99") || !strings.Contains(refusal.Detail, "ge8") {
		t.Errorf("the refusal = %q, want it to name ge99 and the ports the table holds", refusal.Detail)
	}
}

// TestEachOutletOfThePowerStripShowsItsCurrent (#4168): the PDU's walk reads
// each outlet's current beside its state, in amperes: outlet 1 draws about
// 0.3 A as the simulated strip starts, and outlet 4, the dead spare, draws none.
func TestEachOutletOfThePowerStripShowsItsCurrent(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server + the simulator")
	}
	var profile string
	s := newHTTPStack(t, "edge-outlet-current", nil, func(store *fleetShape) []string {
		profile = driverProfile(t, store, "ferrite-pdu-snmp")
		return []string{profile}
	})
	s.community("pdu-community", "public")
	s.component("power-1")
	s.fastDriver("ferrite-pdu-snmp", "pdu-snmp-fast")
	s.attachHTTP("power-1", "pdu-snmp-fast", "edge-outlet-current", map[string]string{
		"host": s.ips[profile], "port": fmt.Sprint(s.facePort(profile, "snmp")), "community": "pdu-community"})
	s.runOutpostReporting("edge-outlet-current", time.Second)
	amps := func(outlet string) float64 {
		m, err := s.gw.LatestMetricInstance(s.ctx, "power-1", "outlet-current", outlet)
		if err != nil || m == nil {
			return -1
		}
		return m.Value
	}
	for deadline := time.Now().Add(patience(20 * time.Second)); amps("4") < 0; {
		if time.Now().After(deadline) {
			t.Fatal("outlet-current[4] on power-1 never landed")
		}
		time.Sleep(25 * time.Millisecond)
	}
	// The simulated strip starts at 310, 180, 650 and 0 mA; a load step moves
	// each by a small walk, so a reading is held to the order of the outlets.
	if a1, a3, a4 := amps("1"), amps("3"), amps("4"); a1 < 0.1 || a1 > 1.5 || a3 < 0.1 || a3 > 1.5 || a4 != 0 {
		t.Errorf("outlet-current = %v A, %v A and %v A on outlets 1, 3 and 4, want amperes of the order of 0.3, 0.65 and 0", a1, a3, a4)
	}
}
