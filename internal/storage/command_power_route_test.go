package storage_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A component is power cycled through what feeds it (#3634, Epic #3624): the
// PDU outlet or the switch port the power relationship names. The command is
// the component's own (its row, its events); the upstream sends it, and it
// settles on the upstream's outlet or port.

// powerKind is one way a component is fed: its upstream's reader, its
// command driver, and the names the command and its state go by.
type powerKind struct {
	asked, sent, param, state, instance string
	reader, api                         string
}

var (
	pduPower = powerKind{asked: "power-cycle", sent: "set-outlet", param: "outlet", state: "outlet-state", instance: "3",
		reader: `{"version": 1, "transport": "http",
			"inputs": [{"name": "host", "kind": "string", "required": true}],
			"polls": [{"name": "outlets", "schedule": {"every": "30s"}, "request": {"path": "/outlets"},
				"records": "outlets", "row": "outlet", "instance": {"jsonpath": "id"},
				"emits": [{"name": "outlet-state", "extract": {"jsonpath": "state"}}]}]}`,
		api: `{"version": 1, "transport": "https",
			"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "tls-mode", "kind": "string", "default": "pin"}],
			"commands": [{"command_type": "set-outlet", "request": {"method": "POST", "path": "/api/outlets/state", "body": {"outlet": "${arg.outlet}", "state": "${arg.state}"}}}],
			"provides": [{"type": "power", "instances": "outlets", "values": ["outlet-state"], "state": {"key": "outlet-state", "off": ["off"]},
				"operations": {"power-cycle": {"command": "set-outlet", "outlet": "$instance", "state": "reboot"}}}]}`}
	poePower = powerKind{asked: "poe-cycle", sent: "set-poe", param: "port", state: "poe-state", instance: "ge2",
		reader: `{"version": 1, "transport": "http",
			"inputs": [{"name": "host", "kind": "string", "required": true}],
			"polls": [{"name": "ports", "schedule": {"every": "30s"}, "request": {"path": "/ports"},
				"records": "ports", "row": "port", "instance": {"jsonpath": "id"},
				"emits": [{"name": "poe-state", "extract": {"jsonpath": "poe"}}]}]}`,
		api: `{"version": 1, "transport": "https",
			"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "tls-mode", "kind": "string", "default": "pin"}],
			"commands": [{"command_type": "set-poe", "request": {"method": "POST", "path": "/api/ports/poe", "body": {"port": "${arg.port}", "state": "${arg.state}"}}}],
			"provides": [{"type": "power", "instances": "ports", "values": ["poe-state"], "state": {"key": "poe-state", "off": ["off", "disabled"]}, "reboot_drops_power": true,
				"operations": {"poe-cycle": {"command": "set-poe", "port": "$instance", "state": "cycle"}}}]}`}
)

// powerRig is a downstream component fed by an upstream (a PDU or a switch)
// on outpost-a, the downstream read by outpost-b, joined by one power
// relationship at the kind's instance.
type powerRig struct {
	relFixture
	powerKind
	up, down string // the component ids
	readerEP string
	apiEP    string
	rel      string
}

func newPowerRig(t *testing.T, k powerKind, extra ...string) *powerRig {
	t.Helper()
	up, down := "pdu-1", "display-1"
	if k.asked == "poe-cycle" {
		up, down = "switch-1", "camera-1"
	}
	f := managedFixture(t, append([]string{up, down}, extra...)...)
	all := scope.Set{All: true}
	if _, err := f.gw.CreateOutpost(f.ctx, "", storage.OutpostSpec{Name: "outpost-b"}, all, all); err != nil {
		t.Fatal(err)
	}
	r := &powerRig{relFixture: f, powerKind: k, up: f.rooms[up], down: f.rooms[down]}
	r.readerEP = r.attach(t, up, "outpost-a", up+"-reader", k.reader)
	r.apiEP = r.attach(t, up, "outpost-a", up+"-api", k.api)
	r.attach(t, down, "outpost-b", down+"-reader", codecSpec)
	r.rel = r.power(t, up, k.instance, down, "")
	return r
}

func (r *powerRig) attach(t *testing.T, component, outpost, name, spec string) string {
	t.Helper()
	if _, err := r.gw.CreateDriver(r.ctx, "", storage.Driver{Name: name, Label: name, Version: "1.0.0", Spec: []byte(spec)}); err != nil {
		t.Fatalf("create driver %s: %v", name, err)
	}
	e, err := r.gw.CreateEndpoint(r.ctx, "", storage.EndpointSpec{Driver: &name, Component: &component, Outpost: &outpost, Inputs: map[string]string{"host": "10.20.9.70"}}, scope.Set{All: true})
	if err != nil {
		t.Fatalf("attach %s to %s: %v", name, component, err)
	}
	return e.ID
}

// power records a live power relationship by SQL: the create routes are
// slice B's.
func (r *powerRig) power(t *testing.T, up, instance, down, group string) string {
	t.Helper()
	var id string
	if err := r.conn.QueryRow(r.ctx, `insert into power_relationship (upstream_component_id, upstream_instance, downstream_component_id, quorum_group, by)
		values ($1, $2, $3, nullif($4, ''), 'hand') returning id::text`, r.rooms[up], instance, r.rooms[down], group).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// listed records that the upstream's table read saw the instance: a complete
// read of its table, and the row, as the consumer lands them.
func (r *powerRig) listed(t *testing.T, instance string, at time.Time) {
	t.Helper()
	fn := "outlets"
	if r.asked == "poe-cycle" {
		fn = "ports"
	}
	r.exec(t, `insert into table_read (endpoint_id, function_name, read_at) values ($1::uuid, $2, $3)
		on conflict (endpoint_id, function_name) do update set read_at = excluded.read_at, stale_since = null`, r.readerEP, fn, at)
	r.exec(t, `insert into table_instance (endpoint_id, function_name, instance, last_observed_at) values ($1::uuid, $2, $3, $4)
		on conflict (endpoint_id, function_name, instance) do update set last_observed_at = excluded.last_observed_at, missing_since = null`, r.readerEP, fn, instance, at)
}

// observed writes the upstream's reading of the instance.
func (r *powerRig) observed(t *testing.T, instance, value string, at time.Time) {
	t.Helper()
	r.exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
		values ($1, 'component', $2::uuid, (select id from property_type where name = $3), $4, to_jsonb($5::text), 'observed', 'http')`,
		at, r.up, r.state, instance, value)
}

func (r *powerRig) cycle(t *testing.T) *storage.Command {
	t.Helper()
	cmd, err := r.try(allRoute())
	if err != nil {
		t.Fatalf("issue %s: %v", r.asked, err)
	}
	return cmd
}

func (r *powerRig) try(sc storage.CommandRouteScopes) (*storage.Command, error) {
	return r.gw.IssueComponentCommand(r.ctx, r.actor, r.down, r.asked, "", nil, nil, sc)
}

func (r *powerRig) pull(t *testing.T, outpost string) []storage.CommandDelivery {
	t.Helper()
	got, err := r.gw.PendingOutpostCommands(r.ctx, outpost)
	if err != nil {
		t.Fatalf("pull for %s: %v", outpost, err)
	}
	return got
}

func (r *powerRig) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := r.conn.Exec(r.ctx, sql, args...); err != nil {
		t.Fatal(err)
	}
}

func (r *powerRig) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := r.conn.QueryRow(r.ctx, sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (r *powerRig) refused(t *testing.T, sc storage.CommandRouteScopes) *storage.CommandRouteRefusal {
	t.Helper()
	_, err := r.try(sc)
	var refusal *storage.CommandRouteRefusal
	if !errors.As(err, &refusal) {
		t.Fatalf("issue %s = %v, want a route refusal", r.asked, err)
	}
	if strings.Contains(refusal.Reason, "\u2014") || strings.Contains(refusal.Reason, "\n") {
		t.Errorf("the refusal is not one plain sentence: %q", refusal.Reason)
	}
	return refusal
}

func (r *powerRig) now(t *testing.T) time.Time {
	t.Helper()
	var now time.Time
	if err := r.conn.QueryRow(r.ctx, `select clock_timestamp()`).Scan(&now); err != nil {
		t.Fatal(err)
	}
	return now.UTC()
}

// A component fed by an outlet is power cycled through that outlet's PDU: the
// row is the component's, the PDU's outpost alone pulls it as the PDU's own
// set-outlet reboot on that outlet, and its intended value is the outlet's.
func TestADisplayIsCycledThroughTheOutletThatPowersIt(t *testing.T) {
	t.Parallel()
	r := newPowerRig(t, pduPower)
	r.listed(t, "3", r.now(t))
	cmd := r.cycle(t)

	var got string
	if err := r.conn.QueryRow(r.ctx, `select relationship_type || ' ' || (relationship_id = $2::uuid) || ' ' || target_kind || ' ' || (target_id = component_id)
		|| ' ' || (via_component_id = $3::uuid) || ' ' || target_instance || ' ' || (component_id = $4::uuid) from command where id = $1`,
		cmd.ID, r.rel, r.up, r.down).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != "power true component true true 3 true" {
		t.Errorf("the command row = %s", got)
	}
	if d := r.pull(t, "outpost-b"); len(d) != 0 {
		t.Fatalf("the display's own outpost pulled %+v, want nothing", d)
	}
	d := r.pull(t, "outpost-a")
	if len(d) != 1 || d[0].ID != cmd.ID || d[0].CommandType != "set-outlet" || !d[0].Disruptive || d[0].Request == nil {
		t.Fatalf("the PDU's outpost pulled %+v", d)
	}
	var body map[string]any
	if err := json.Unmarshal(d[0].Request.Body, &body); err != nil || body["outlet"] != float64(3) || body["state"] != "reboot" {
		t.Errorf("the request body = %s (%v), want outlet 3 as a number and state reboot", d[0].Request.Body, err)
	}
	if n := r.count(t, `select count(*) from property where component_id = $1 and provenance = 'intended' and instance = '3' and value = '"on"'::jsonb and command_id = $2`, r.up, cmd.ID); n != 1 {
		t.Errorf("the PDU holds %d intended rows for outlet 3, want 1", n)
	}
	if n := r.count(t, `select count(*) from property where component_id = $1 and provenance = 'intended'`, r.down); n != 0 {
		t.Errorf("the display holds %d intended rows, want none", n)
	}
	if n := r.count(t, `select count(*) from event where component_id = $1 and source = 'command'`, r.down); n != 1 {
		t.Errorf("the display's timeline holds %d command events, want the issue", n)
	}
	if n := r.count(t, `select count(*) from event where component_id = $1 and source = 'command'`, r.up); n != 0 {
		t.Errorf("the PDU's timeline holds %d command events, want none", n)
	}
}

// The cycle settles on the outlet: seen off, then confirmed on by a complete
// read after the reboot delay. The outcome lands on the display's timeline.
func TestACycleSettlesOnTheOutletsOwnState(t *testing.T) {
	t.Parallel()
	r := newPowerRig(t, pduPower)
	now := r.now(t)
	r.listed(t, "3", now.Add(-time.Minute))
	cmd := r.cycle(t)
	r.exec(t, `update command set ts = ts - interval '30 seconds' where id = $1`, cmd.ID)
	r.exec(t, `update property set ts = ts - interval '30 seconds' where command_id = $1`, cmd.ID)
	status := func() string {
		t.Helper()
		if _, err := r.gw.CommandSettlement(r.ctx, "component", r.up, r.asked, r.instance); err != nil {
			t.Fatal(err)
		}
		var s string
		if err := r.conn.QueryRow(r.ctx, `select status from command where id = $1`, cmd.ID).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if s := status(); s != "issued" {
		t.Fatalf("before any reading the command is %s, want issued", s)
	}
	r.observed(t, "3", "on", now.Add(-25*time.Second))
	r.listed(t, "3", now.Add(-24*time.Second))
	if s := status(); s != "issued" {
		t.Errorf("an outlet never seen off settled the cycle: %s", s)
	}
	r.observed(t, "3", "off", now.Add(-15*time.Second))
	r.observed(t, "3", "on", now.Add(-5*time.Second))
	r.listed(t, "3", now.Add(-4*time.Second))
	if s := status(); s != "settled" {
		t.Errorf("an outlet seen off and confirmed on again: the command is %s, want settled", s)
	}
	if n := r.count(t, `select count(*) from event where component_id = $1 and source = 'command'`, r.down); n != 2 {
		t.Errorf("the display's timeline holds %d command events, want issued and settled", n)
	}
	if n := r.count(t, `select count(*) from event where component_id = $1 and source = 'command'`, r.up); n != 0 {
		t.Errorf("the PDU's timeline holds %d command events, want none", n)
	}
}

// A camera fed by a switch port is cycled through the switch's PoE command,
// on its port, and settles on the port's PoE state.
func TestACameraIsCycledThroughThePortThatPowersIt(t *testing.T) {
	t.Parallel()
	r := newPowerRig(t, poePower)
	now := r.now(t)
	r.listed(t, "ge2", now.Add(-time.Minute))
	cmd := r.cycle(t)
	d := r.pull(t, "outpost-a")
	if len(d) != 1 || d[0].ID != cmd.ID || d[0].CommandType != "set-poe" || !d[0].Disruptive || d[0].Request == nil {
		t.Fatalf("the switch's outpost pulled %+v", d)
	}
	var body map[string]any
	if err := json.Unmarshal(d[0].Request.Body, &body); err != nil || body["port"] != "ge2" || body["state"] != "cycle" {
		t.Errorf("the request body = %s (%v), want port ge2 and state cycle", d[0].Request.Body, err)
	}
	r.exec(t, `update command set ts = ts - interval '30 seconds' where id = $1`, cmd.ID)
	r.exec(t, `update property set ts = ts - interval '30 seconds' where command_id = $1`, cmd.ID)
	r.observed(t, "ge2", "off", now.Add(-15*time.Second))
	r.observed(t, "ge2", "on", now.Add(-5*time.Second))
	r.listed(t, "ge2", now.Add(-4*time.Second))
	if _, err := r.gw.CommandSettlement(r.ctx, "component", r.up, r.asked, r.instance); err != nil {
		t.Fatal(err)
	}
	if n := r.count(t, `select count(*) from command where id = $1 and status = 'settled'`, cmd.ID); n != 1 {
		t.Error("a port seen off and on again did not settle the cycle")
	}
}

// Each refusal is one plain sentence, and the upstream is named only to a
// caller who may read it.
func TestACycleIsRefusedWhenItCannotGoThrough(t *testing.T) {
	t.Parallel()
	r := newPowerRig(t, pduPower, "pdu-2")
	r.listed(t, "3", r.now(t))
	all := scope.Set{All: true}

	// The caller may not send commands to the PDU.
	readOnly := storage.CommandRouteScopes{ComponentRead: all}
	if f := r.refused(t, readOnly); !f.Forbidden || !strings.Contains(f.Reason, "pdu-1") {
		t.Errorf("without command:issue on the PDU = %+v, want forbidden naming it", f)
	}
	if f := r.refused(t, storage.CommandRouteScopes{}); !f.Forbidden || strings.Contains(f.Reason, "pdu-1") {
		t.Errorf("a caller who cannot read the PDU = %+v, want forbidden without its name", f)
	}

	// More than one live power relationship: which supply is not ours to guess.
	second := r.power(t, "pdu-2", "1", "display-1", "")
	if f := r.refused(t, allRoute()); f.Forbidden || !strings.Contains(f.Reason, "more than one") {
		t.Errorf("a display on two supplies = %+v, want a conflict", f)
	}
	r.exec(t, `update power_relationship set ended_at = now() where id = $1`, second)

	// An upstream that is down cannot send.
	r.exec(t, `insert into alarm (component_id, severity, message, dedup_key) values ($1, (select name from severity_level where health_effect = 'outage' order by rank limit 1), 'off', 'test')`, r.up)
	if f := r.refused(t, allRoute()); f.Forbidden || !strings.Contains(strings.ToLower(f.Reason), "pdu-1") {
		t.Errorf("a PDU with an outage alarm = %+v, want a refusal naming it", f)
	}
	r.exec(t, `update alarm set cleared_at = now() where component_id = $1`, r.up)
	r.exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
		select now(), 'component', $1::uuid, (select id from property_type where name = 'endpoint-reachable'), e.name, '"down"', 'observed', 'probe'
		from endpoint e where e.id = $2::uuid`, r.up, r.apiEP)
	if f := r.refused(t, allRoute()); f.Forbidden || !strings.Contains(f.Reason, "not answering") {
		t.Errorf("a PDU not answering = %+v, want a refusal that says so", f)
	}
}

// The outlet must have been reported by the PDU: one it never listed refuses,
// whether or not its table has been read completely yet; one it listed and
// now leaves out is still sent.
func TestACycleNeedsAnOutletThePDUHasReported(t *testing.T) {
	t.Parallel()
	r := newPowerRig(t, pduPower)
	if f := r.refused(t, allRoute()); f.Forbidden || !strings.Contains(f.Reason, "never reported") {
		t.Errorf("before the PDU's first complete read = %+v, want never reported", f)
	}
	now := r.now(t)
	r.listed(t, "7", now.Add(-time.Minute))
	if f := r.refused(t, allRoute()); !strings.Contains(f.Reason, "never reported") {
		t.Errorf("after a read that listed other outlets = %+v, want never reported", f)
	}
	r.listed(t, "3", now.Add(-time.Minute))
	r.exec(t, `update table_instance set missing_since = now() where endpoint_id = $1::uuid and instance = '3'`, r.readerEP)
	if _, err := r.try(allRoute()); err != nil {
		t.Errorf("an outlet the PDU reported and now leaves out = %v, want sent", err)
	}
	r.exec(t, `update table_instance set ended_at = now(), end_reason = 'operator' where endpoint_id = $1::uuid and instance = '3'`, r.readerEP)
	if f := r.refused(t, allRoute()); !strings.Contains(f.Reason, "ended") {
		t.Errorf("an outlet that has ended = %+v, want ended", f)
	}
}

// The hold while a cycle runs: the display, what it hosts, and what its loss
// of power takes down; never the PDU. A component another supply keeps up in
// the same quorum is not held.
func TestACycleHoldsEverythingThatLosesPower(t *testing.T) {
	t.Parallel()
	r := newPowerRig(t, pduPower, "hosted-1", "sub-1", "kept-1", "pdu-2", "ctl-1")
	r.listed(t, "3", r.now(t))
	// hosted-1 runs on the display; sub-1 is fed by the display; kept-1 is
	// fed by the display and by pdu-2 in one quorum; ctl-1 only talks to it.
	r.exec(t, `insert into host_relationship (upstream_component_id, upstream_instance, downstream_component_id, by) values ($1, 'slot', $2, 'hand')`, r.down, r.rooms["hosted-1"])
	r.power(t, "display-1", "1", "sub-1", "")
	r.power(t, "display-1", "2", "kept-1", "dual")
	r.power(t, "pdu-2", "1", "kept-1", "dual")
	cmd := r.cycle(t)
	if d := r.pull(t, "outpost-a"); len(d) != 1 {
		t.Fatalf("pulled %+v", d)
	}
	rows, err := r.conn.Query(r.ctx, `select c.name from command_hold h join component c on c.id = h.component_id where h.command_id = $1 and h.ended_at is null order by c.name`, cmd.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var held []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		held = append(held, n)
	}
	if got, want := fmt.Sprint(held), "[display-1 hosted-1 sub-1]"; got != want {
		t.Errorf("held = %s, want %s (not the PDU, not kept-1, not ctl-1)", got, want)
	}
}

// A camera cycled through its switch port loses power, and so does whatever
// it feeds: the hold reaches that too, and never the switch.
func TestACycleOfACameraHoldsWhatItFeeds(t *testing.T) {
	t.Parallel()
	r := newPowerRig(t, poePower, "lamp-1")
	r.listed(t, "ge2", r.now(t))
	r.power(t, "camera-1", "1", "lamp-1", "")
	cmd := r.cycle(t)
	if d := r.pull(t, "outpost-a"); len(d) != 1 {
		t.Fatalf("pulled %+v", d)
	}
	if n := r.count(t, `select count(*) from command_hold where command_id = $1 and component_id = any($2::uuid[])`, cmd.ID, []string{r.down, r.rooms["lamp-1"]}); n != 2 {
		t.Errorf("held %d of the camera and what it feeds, want 2", n)
	}
	if n := r.count(t, `select count(*) from command_hold where command_id = $1 and component_id = $2`, cmd.ID, r.up); n != 0 {
		t.Error("the switch itself is held")
	}
}

// A cycle the PDU refuses took nothing down, so its hold ends with the refusal
// rather than lasting its whole hold time. The end of a hold on an execution
// error is phase 1's fix in command_hold.go (#3633); this waits for it.
func TestACycleThePDURefusesEndsItsHold(t *testing.T) {
	t.Parallel()
	r := newPowerRig(t, pduPower, "hosted-1")
	r.listed(t, "3", r.now(t))
	r.exec(t, `insert into host_relationship (upstream_component_id, upstream_instance, downstream_component_id, by) values ($1, 'slot', $2, 'hand')`, r.down, r.rooms["hosted-1"])
	cmd := r.cycle(t)
	if d := r.pull(t, "outpost-a"); len(d) != 1 {
		t.Fatalf("pulled %+v", d)
	}
	if n := r.count(t, `select count(*) from command_hold where command_id = $1 and ended_at is null`, cmd.ID); n != 2 {
		t.Fatalf("%d holds before the refusal, want the display and what it hosts", n)
	}
	if err := r.gw.RecordCommandExecution(r.ctx, "outpost-a", cmd.ID, "the PDU answered 403", "403 forbidden"); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.ExportEndCommandHolds(r.ctx); err != nil {
		t.Fatal(err)
	}
	if n := r.count(t, `select count(*) from command_hold where command_id = $1 and ended_at is null`, cmd.ID); n != 0 {
		t.Errorf("%d holds still open after the PDU refused the cycle, want none", n)
	}
}

// A component nothing is known to power cannot be power cycled, and is told
// so in one plain sentence naming what is missing; one whose own driver binds
// the command is sent it directly, as before.
func TestACycleWithNoPowerRelationshipIsRefused(t *testing.T) {
	t.Parallel()
	for _, k := range []powerKind{pduPower, poePower} {
		r := newPowerRig(t, k)
		r.exec(t, `update power_relationship set ended_at = now() where id = $1::uuid`, r.rel)
		f := r.refused(t, allRoute())
		want := "what powers this component"
		if k.asked == "poe-cycle" {
			want = "which network port powers this"
		}
		if f.Forbidden || !strings.Contains(f.Reason, want) || !strings.Contains(f.Reason, "Add its power relationship first") {
			t.Errorf("%s with no relationship = %+v, want a conflict saying %q", k.asked, f, want)
		}
	}
}

func TestACycleTheComponentBindsItselfIsSentDirectly(t *testing.T) {
	t.Parallel()
	r := newPowerRig(t, pduPower)
	r.exec(t, `update power_relationship set ended_at = now() where id = $1::uuid`, r.rel)
	own := `{"version": 1, "transport": "https", "inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "tls-mode", "kind": "string", "default": "pin"}],
		"commands": [{"command_type": "power-cycle", "request": {"method": "POST", "path": "/api/cycle"}}]}`
	r.attach(t, "display-1", "outpost-b", "display-own", own)
	cmd, err := r.try(allRoute())
	if err != nil {
		t.Fatalf("a display that binds the cycle itself = %v, want it sent", err)
	}
	if n := r.count(t, `select count(*) from command where id = $1 and relationship_id is null`, cmd.ID); n != 1 {
		t.Error("the display's own cycle went through a relationship")
	}
}
