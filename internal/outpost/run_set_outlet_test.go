//go:build linux

package outpost_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/jackc/pgx/v5"
)

// TestSetOutletSettlesOnTheOutletsWalk drives set-outlet over the real wire
// (#2891): a simulated Ferrite PDU read by ferrite-pdu-snmp's walk and switched
// by ferrite-pdu-api, and a sensor fed from its outlet 2. set-outlet
// {outlet: 2, state: off} switches the simulated outlet, holds the sensor's
// endpoints (state off cuts the outlet), intends off at outlet-state[2], and
// settles when the PDU's next walk reads outlet 2 off, from the snmp endpoint
// though the http one switched it. set-outlet {outlet: 2, state: on} settles
// on the walk reading it on and holds nothing.
func TestSetOutletSettlesOnTheOutletsWalk(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server + the simulator")
	}
	var pduProfile, sensorProfile string
	s := newHTTPStack(t, "edge-set", nil, func(store *fleetShape) []string {
		pduProfile = driverProfile(t, store, "ferrite-pdu-snmp")
		sensorProfile = driverProfile(t, store, "tessellate-census-http")
		return []string{pduProfile, sensorProfile}
	})
	owner := s.ownerToken()
	pdu := s.devices[pduProfile]
	s.fastDriver("ferrite-pdu-snmp", "pdu-snmp-fast")
	s.community("pdu-community", "public")
	s.secret("pdu-login", "basic-auth", map[string]string{"username": "ferrite", "password": "ferrite"})
	s.component("power-1")
	s.attachHTTP("power-1", "pdu-snmp-fast", "edge-set", map[string]string{
		"host": s.ips[pduProfile], "port": fmt.Sprint(s.facePort(pduProfile, "snmp")), "community": "pdu-community"})
	s.attachHTTP("power-1", "ferrite-pdu-api", "edge-set", map[string]string{
		"host": s.ips[pduProfile], "port": fmt.Sprint(s.httpPort(pduProfile)), "login": "pdu-login"})
	s.fastDriver("tessellate-census-http", "sensor-fast")
	s.component("sensor-1")
	s.secret("census-key", "api-key", map[string]string{"key": "census-lab-key"})
	web := s.attachHTTP("sensor-1", "sensor-fast", "edge-set", map[string]string{
		"host": s.ips[sensorProfile], "port": fmt.Sprint(s.httpPort(sensorProfile)), "key": "census-key"})
	if code := s.api(owner, http.MethodPost, "/relationships",
		map[string]any{"type": "connection", "kind": "power-cord", "upstream": "power-1", "upstream_port": "2", "downstream_kind": "component", "downstream": "sensor-1"}, nil); code >= 300 {
		t.Fatalf("plug sensor-1 into power-1 outlet 2 = %d", code)
	}
	s.setDisruption("set-outlet", 60*time.Second, 120*time.Second)
	s.runOutpostReporting("edge-set", time.Second)
	s.waitForAt("power-1", "outlet-state", "2", is("on"), "outlet 2 on, as the PDU starts")

	issue := func(state string) waitedCommand {
		t.Helper()
		var cmd waitedCommand
		if code := s.api(owner, http.MethodPost, "/components/power-1/commands:issue",
			map[string]any{"command_type": "set-outlet", "params": map[string]any{"outlet": 2, "state": state}}, &cmd); code >= 300 {
			t.Fatalf("issue set-outlet %s = %d", state, code)
		}
		for deadline := time.Now().Add(patience(30 * time.Second)); cmd.Status != "settled"; {
			if time.Now().After(deadline) || cmd.Status == "failed" || cmd.Status == "timed-out" {
				t.Fatalf("set-outlet %s = %+v, want settled on the walk", state, cmd)
			}
			time.Sleep(50 * time.Millisecond)
			s.api(owner, http.MethodGet, fmt.Sprintf("/components/power-1/commands/%d", cmd.ID), nil, &cmd)
		}
		return cmd
	}

	off := issue("off")
	if got := fmt.Sprint(pdu.ReadPath("status.outlets.1.state")); got != "off" {
		t.Fatalf("simulated outlet 2 = %q after set-outlet off settled, want off", got)
	}
	if off.SettledBy != "observation" {
		t.Errorf("set-outlet off settled by %q, want the walk's observation", off.SettledBy)
	}
	s.waitFor("sensor-1", web.Name, probekeys.EndpointRejection, func(v string) bool {
		return strings.HasPrefix(v, "disrupted ") && strings.Contains(v, fmt.Sprintf("command-%d", off.ID))
	}, "held by set-outlet off")

	on := issue("on")
	if got := fmt.Sprint(pdu.ReadPath("status.outlets.1.state")); got != "on" {
		t.Fatalf("simulated outlet 2 = %q after set-outlet on settled, want on", got)
	}
	if v := s.latest("sensor-1", web.Name, probekeys.EndpointRejection); strings.Contains(v, fmt.Sprintf("command-%d", on.ID)) {
		t.Errorf("the sensor's rejection = %q, held by set-outlet on, which holds nothing", v)
	}
}

// TestSetOutletOnAMissingOutletFailsNamingIt (#2891, ADR-2877 point 9): an
// outlet the PDU's walk no longer finds is missing, so a set-outlet on it is
// issued and delivered but its last reading settles nothing. The PDU refuses
// it, so it fails (#4253), naming the outlet and since when it is missing.
func TestSetOutletOnAMissingOutletFailsNamingIt(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server + the simulator")
	}
	var pduProfile string
	s := newHTTPStack(t, "edge-gone", nil, func(store *fleetShape) []string {
		pduProfile = driverProfile(t, store, "ferrite-pdu-snmp")
		return []string{pduProfile}
	})
	owner := s.ownerToken()
	pdu := s.devices[pduProfile]
	s.fastDriver("ferrite-pdu-snmp", "pdu-snmp-fast")
	s.community("pdu-community", "public")
	s.secret("pdu-login", "basic-auth", map[string]string{"username": "ferrite", "password": "ferrite"})
	s.component("power-1")
	s.attachHTTP("power-1", "pdu-snmp-fast", "edge-gone", map[string]string{
		"host": s.ips[pduProfile], "port": fmt.Sprint(s.facePort(pduProfile, "snmp")), "community": "pdu-community"})
	s.attachHTTP("power-1", "ferrite-pdu-api", "edge-gone", map[string]string{
		"host": s.ips[pduProfile], "port": fmt.Sprint(s.httpPort(pduProfile)), "login": "pdu-login"})
	conn, err := pgx.Connect(s.ctx, s.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(s.ctx) }()
	if _, err := conn.Exec(s.ctx, `update command_type set settle_window_seconds = 3 where name = 'set-outlet'`); err != nil {
		t.Fatal(err)
	}
	s.runOutpostReporting("edge-gone", time.Second)
	s.waitForAt("power-1", "outlet-state", "4", is("off"), "outlet 4 off, as the PDU starts")

	// The PDU loses outlet 4: the next complete walk leaves it missing.
	state := pdu.State()
	status := state["status"].(map[string]any)
	status["outlets"] = status["outlets"].([]any)[:3]
	pdu.SetState(state, 2)
	s.waitForAt("power-1", "outlet-state", "4", is(""), "outlet 4 missing after a walk without it")

	// An off and a reboot (#2891) on the missing outlet each fail naming it.
	for _, state := range []string{"off", "reboot"} {
		var cmd waitedCommand
		if code := s.api(owner, http.MethodPost, "/components/power-1/commands:issue",
			map[string]any{"command_type": "set-outlet", "params": map[string]any{"outlet": 4, "state": state}}, &cmd); code >= 300 {
			t.Fatalf("issue set-outlet %s on the missing outlet = %d", state, code)
		}
		for deadline := time.Now().Add(patience(30 * time.Second)); cmd.Status != "failed"; {
			if time.Now().After(deadline) || cmd.Status == "settled" || cmd.Status == "timed-out" {
				t.Fatalf("set-outlet %s on the missing outlet = %+v, want failed", state, cmd)
			}
			time.Sleep(100 * time.Millisecond)
			s.api(owner, http.MethodGet, fmt.Sprintf("/components/power-1/commands/%d", cmd.ID), nil, &cmd)
		}
		if !strings.Contains(cmd.Reason, "instance 4 missing since ") || !strings.Contains(cmd.Reason, "the execution failed: http 400") {
			t.Errorf("set-outlet %s failed reason = %q, want it to name outlet 4 missing and the refusal", state, cmd.Reason)
		}
	}
}

// TestSetOutletRebootCyclesTheOutletAndSettlesAfterOffThenOn (#2891): a
// reboot of outlet 2 holds what it feeds for the cycle, the simulated PDU
// cuts the outlet and brings it back on after its 5 s reboot delay, and the
// command settles only once the walk has seen it off and a complete walk
// confirms it on after the 10 s settle delay, never on the on from before.
func TestSetOutletRebootCyclesTheOutletAndSettlesAfterOffThenOn(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server + the simulator")
	}
	var pduProfile, sensorProfile string
	s := newHTTPStack(t, "edge-reboot", nil, func(store *fleetShape) []string {
		pduProfile = driverProfile(t, store, "ferrite-pdu-snmp")
		sensorProfile = driverProfile(t, store, "tessellate-census-http")
		return []string{pduProfile, sensorProfile}
	})
	owner := s.ownerToken()
	pdu := s.devices[pduProfile]
	s.fastDriver("ferrite-pdu-snmp", "pdu-snmp-fast")
	s.community("pdu-community", "public")
	s.secret("pdu-login", "basic-auth", map[string]string{"username": "ferrite", "password": "ferrite"})
	s.component("power-1")
	s.attachHTTP("power-1", "pdu-snmp-fast", "edge-reboot", map[string]string{
		"host": s.ips[pduProfile], "port": fmt.Sprint(s.facePort(pduProfile, "snmp")), "community": "pdu-community"})
	s.attachHTTP("power-1", "ferrite-pdu-api", "edge-reboot", map[string]string{
		"host": s.ips[pduProfile], "port": fmt.Sprint(s.httpPort(pduProfile)), "login": "pdu-login"})
	s.fastDriver("tessellate-census-http", "sensor-fast")
	s.component("sensor-1")
	s.secret("census-key", "api-key", map[string]string{"key": "census-lab-key"})
	web := s.attachHTTP("sensor-1", "sensor-fast", "edge-reboot", map[string]string{
		"host": s.ips[sensorProfile], "port": fmt.Sprint(s.httpPort(sensorProfile)), "key": "census-key"})
	if code := s.api(owner, http.MethodPost, "/relationships",
		map[string]any{"type": "connection", "kind": "power-cord", "upstream": "power-1", "upstream_port": "2", "downstream_kind": "component", "downstream": "sensor-1"}, nil); code >= 300 {
		t.Fatalf("plug sensor-1 into power-1 outlet 2 = %d", code)
	}
	s.setDisruption("set-outlet", 60*time.Second, 120*time.Second)
	s.runOutpostReporting("edge-reboot", time.Second)
	s.waitForAt("power-1", "outlet-state", "2", is("on"), "outlet 2 on, as the PDU starts")

	var cmd waitedCommand
	if code := s.api(owner, http.MethodPost, "/components/power-1/commands:issue",
		map[string]any{"command_type": "set-outlet", "params": map[string]any{"outlet": 2, "state": "reboot"}}, &cmd); code >= 300 {
		t.Fatalf("issue set-outlet reboot = %d", code)
	}
	issued := time.Now()
	sawOff := false
	for deadline := time.Now().Add(patience(45 * time.Second)); cmd.Status != "settled"; {
		if time.Now().After(deadline) || cmd.Status == "failed" || cmd.Status == "timed-out" {
			t.Fatalf("set-outlet reboot = %+v, want settled after the cycle", cmd)
		}
		if fmt.Sprint(pdu.ReadPath("status.outlets.1.state")) == "off" {
			sawOff = true
		}
		time.Sleep(50 * time.Millisecond)
		s.api(owner, http.MethodGet, fmt.Sprintf("/components/power-1/commands/%d", cmd.ID), nil, &cmd)
	}
	if !sawOff {
		t.Error("the simulated outlet 2 was never seen off during the reboot")
	}
	if since := time.Since(issued); since < 10*time.Second {
		t.Errorf("the reboot settled %v after issue, before its 10 s settle delay", since)
	}
	if got := fmt.Sprint(pdu.ReadPath("status.outlets.1.state")); got != "on" {
		t.Errorf("simulated outlet 2 = %q after the reboot settled, want on", got)
	}
	s.waitFor("sensor-1", web.Name, probekeys.EndpointRejection, func(v string) bool {
		return strings.HasPrefix(v, "disrupted ") && strings.Contains(v, fmt.Sprintf("command-%d", cmd.ID))
	}, "held by the reboot")
}

// TestARebootSettlesOnTheShippedWalk (#2891, the settle watch): with the
// shipped ferrite-pdu-snmp walking every 30 s and the simulated PDU's 5 s
// reboot, the command's settle watch reads the outlet table every second
// while it is unsettled, so the walk sees the outlet off and then on and the
// reboot settles well inside one 30 s slot.
func TestARebootSettlesOnTheShippedWalk(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server + the simulator")
	}
	var pduProfile string
	s := newHTTPStack(t, "edge-shipped", nil, func(store *fleetShape) []string {
		pduProfile = driverProfile(t, store, "ferrite-pdu-snmp")
		return []string{pduProfile}
	})
	owner := s.ownerToken()
	s.community("pdu-community", "public")
	s.secret("pdu-login", "basic-auth", map[string]string{"username": "ferrite", "password": "ferrite"})
	s.component("power-1")
	s.attachHTTP("power-1", "ferrite-pdu-snmp", "edge-shipped", map[string]string{
		"host": s.ips[pduProfile], "port": fmt.Sprint(s.facePort(pduProfile, "snmp")), "community": "pdu-community"})
	s.attachHTTP("power-1", "ferrite-pdu-api", "edge-shipped", map[string]string{
		"host": s.ips[pduProfile], "port": fmt.Sprint(s.httpPort(pduProfile)), "login": "pdu-login"})
	s.runOutpostReporting("edge-shipped", time.Second)
	s.waitForAt("power-1", "outlet-state", "2", is("on"), "outlet 2 on, from the first walk")

	var cmd waitedCommand
	if code := s.api(owner, http.MethodPost, "/components/power-1/commands:issue",
		map[string]any{"command_type": "set-outlet", "params": map[string]any{"outlet": 2, "state": "reboot"}}, &cmd); code >= 300 {
		t.Fatalf("issue set-outlet reboot = %d", code)
	}
	issued := time.Now()
	for deadline := time.Now().Add(patience(28 * time.Second)); cmd.Status != "settled"; {
		if time.Now().After(deadline) || cmd.Status == "failed" || cmd.Status == "timed-out" {
			t.Fatalf("set-outlet reboot on the shipped 30 s walk = %+v after %v, want settled inside one slot", cmd, time.Since(issued))
		}
		time.Sleep(100 * time.Millisecond)
		s.api(owner, http.MethodGet, fmt.Sprintf("/components/power-1/commands/%d", cmd.ID), nil, &cmd)
	}
}
