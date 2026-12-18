//go:build linux

package outpost_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// powerCycleOverTheWire cycles a component fed by one outlet or port of a
// simulated PDU or switch (#3634), over the real wire: the component is asked,
// the outpost of what feeds it sends the command, the simulated outlet or port
// goes off and comes back on, and the command settles on the walk of its
// state, after the 10 s settle delay and never on the state from before. The
// component's own timeline holds the cycle.
func powerCycleOverTheWire(t *testing.T, outpostName, upstreamDriver, apiDriver, secretType, login string, fields map[string]string,
	upstreamKey, instance, commandType, stateKey string, cut func(read func(path string) any) bool, prepare func(state map[string]any)) {
	t.Helper()
	var profile string
	s := newHTTPStack(t, outpostName, nil, func(store *fleetShape) []string {
		profile = driverProfile(t, store, upstreamDriver)
		return []string{profile}
	})
	owner := s.ownerToken()
	dev := s.devices[profile]
	s.fastDriver(upstreamDriver, "upstream-fast")
	s.community("upstream-community", "public")
	s.secret("upstream-login", secretType, fields)
	s.component("feeder-1")
	s.component("fed-1")
	s.attachHTTP("feeder-1", "upstream-fast", outpostName, map[string]string{
		"host": s.ips[profile], "port": fmt.Sprint(s.facePort(profile, "snmp")), "community": "upstream-community"})
	s.attachHTTP("feeder-1", apiDriver, outpostName, map[string]string{
		"host": s.ips[profile], "port": fmt.Sprint(s.httpPort(profile)), login: "upstream-login"})
	conn, err := pgx.Connect(s.ctx, s.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(s.ctx) }()
	// The power relationship is made by SQL: its create route is slice B's.
	if _, err := conn.Exec(s.ctx, `insert into power_relationship (upstream_component_id, upstream_instance, downstream_component_id, by)
		values ((select id from component where name = 'feeder-1'), $1, (select id from component where name = 'fed-1'), 'hand')`, instance); err != nil {
		t.Fatal(err)
	}
	if prepare != nil {
		state := dev.State()
		prepare(state)
		dev.SetState(state, 2)
	}
	s.runOutpostReporting(outpostName, time.Second)
	s.waitForAt("feeder-1", stateKey, instance, is("on"), instance+" on, as the upstream starts")

	var cmd waitedCommand
	if code := s.api(owner, http.MethodPost, "/components/fed-1/commands:issue", map[string]any{"command_type": commandType}, &cmd); code >= 300 {
		t.Fatalf("issue %s = %d", commandType, code)
	}
	issued := time.Now()
	sawOff := false
	for deadline := time.Now().Add(patience(45 * time.Second)); cmd.Status != "settled"; {
		if time.Now().After(deadline) || cmd.Status == "failed" || cmd.Status == "timed-out" {
			t.Fatalf("%s = %+v, want settled after the cycle", commandType, cmd)
		}
		if cut(dev.ReadPath) {
			sawOff = true
		}
		time.Sleep(50 * time.Millisecond)
		s.api(owner, http.MethodGet, fmt.Sprintf("/components/fed-1/commands/%d", cmd.ID), nil, &cmd)
	}
	if !sawOff {
		t.Errorf("the simulated %s %s was never seen off during the cycle", upstreamKey, instance)
	}
	if since := time.Since(issued); since < 10*time.Second {
		t.Errorf("the cycle settled %v after issue, before its 10 s settle delay", since)
	}
	if cmd.SettledBy != "observation" || cmd.Endpoint == "" {
		t.Errorf("the cycle = %+v, want settled by the walk's observation over the upstream's own endpoint", cmd)
	}
	var onTimeline, onUpstream int
	if err := conn.QueryRow(s.ctx, `select count(*) filter (where component_id = (select id from component where name = 'fed-1')),
			count(*) filter (where component_id = (select id from component where name = 'feeder-1')) from event where source = 'command'`).Scan(&onTimeline, &onUpstream); err != nil {
		t.Fatal(err)
	}
	if onTimeline < 2 || onUpstream != 0 {
		t.Errorf("command events: %d on the fed component's timeline (want its issue and its settle), %d on the upstream's (want none)", onTimeline, onUpstream)
	}
	var held int
	if err := conn.QueryRow(s.ctx, `select count(*) from command_hold where command_id = $1 and component_id = (select id from component where name = 'fed-1')`, cmd.ID).Scan(&held); err != nil {
		t.Fatal(err)
	}
	if held != 1 {
		t.Errorf("the fed component is held %d times for the cycle, want once", held)
	}
}

func TestADisplayIsPowerCycledThroughASimulatedPDU(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server + the simulator")
	}
	powerCycleOverTheWire(t, "edge-pcycle", "ferrite-pdu-snmp", "ferrite-pdu-api", "basic-auth",
		"login", map[string]string{"username": "ferrite", "password": "ferrite"}, "outlet", "2", "power-cycle", "outlet-state",
		func(read func(string) any) bool { return fmt.Sprint(read("status.outlets.1.state")) == "off" }, nil)
}

func TestACameraIsPowerCycledThroughASimulatedSwitchPort(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server + the simulator")
	}
	powerCycleOverTheWire(t, "edge-poecycle", "gantry-poe-snmp", "gantry-poe-api", "basic-auth",
		"login", map[string]string{"username": "gantry", "password": "gantry"}, "port", "ge2", "poe-cycle", "poe-state",
		func(read func(string) any) bool { return fmt.Sprint(read("status.ports.1.poe_until")) != "0" }, func(state map[string]any) {
			// A camera is plugged into ge2 and draws its power from it, as the
			// lab's rack fills the port in.
			port := state["status"].(map[string]any)["ports"].([]any)[1].(map[string]any)
			port["neighbor_host"], port["neighbor_mac"], port["poe_mw"] = "camera-1", "02:00:00:00:00:02", 7000
		})
}
