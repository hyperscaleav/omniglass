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
	if code := s.api(owner, http.MethodPost, "/components/sensor-1/dependencies",
		map[string]any{"upstream": "power-1", "kind": "power", "outlet": "2"}, nil); code >= 300 {
		t.Fatalf("depend sensor-1 on power-1 outlet 2 = %d", code)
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

// TestSetOutletOnAMissingOutletTimesOutNamingIt (#2891, ADR-2877 point 9): an
// outlet the PDU's walk no longer finds is missing, so a set-outlet on it is
// issued and delivered but its last reading settles nothing, and past its
// window it times out naming the outlet and since when it is missing.
func TestSetOutletOnAMissingOutletTimesOutNamingIt(t *testing.T) {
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

	var cmd waitedCommand
	if code := s.api(owner, http.MethodPost, "/components/power-1/commands:issue",
		map[string]any{"command_type": "set-outlet", "params": map[string]any{"outlet": 4, "state": "off"}}, &cmd); code >= 300 {
		t.Fatalf("issue set-outlet on the missing outlet = %d", code)
	}
	for deadline := time.Now().Add(patience(30 * time.Second)); cmd.Status != "timed-out"; {
		if time.Now().After(deadline) || cmd.Status == "settled" {
			t.Fatalf("set-outlet on the missing outlet = %+v, want timed out", cmd)
		}
		time.Sleep(100 * time.Millisecond)
		s.api(owner, http.MethodGet, fmt.Sprintf("/components/power-1/commands/%d", cmd.ID), nil, &cmd)
	}
	if !strings.Contains(cmd.Reason, "instance 4 missing since ") {
		t.Errorf("timed-out reason = %q, want it to name outlet 4 missing", cmd.Reason)
	}
}
