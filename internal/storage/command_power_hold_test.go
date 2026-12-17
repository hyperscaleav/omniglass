package storage_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A component whose power was cut loses all of it: its out-of-band endpoint (a
// BMC) goes down with its other ones, so none of their reachability alarms is
// a surprise while the cycle runs (#3634).

func (r *powerRig) endpointOn(t *testing.T, component, outpost, transport string, outOfBand bool) *storage.Endpoint {
	t.Helper()
	e, err := r.gw.CreateEndpoint(r.ctx, "", storage.EndpointSpec{Transport: transport, Component: &component, Outpost: &outpost, OutOfBand: outOfBand, Params: bareTarget(transport)}, scope.Set{All: true})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func (r *powerRig) holds(t *testing.T, command int64) map[string]bool {
	t.Helper()
	rows, err := r.conn.Query(r.ctx, `select c.name, h.power_lost from command_hold h join component c on c.id = h.component_id where h.command_id = $1 and h.ended_at is null`, command)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var name string
		var lost bool
		if err := rows.Scan(&name, &lost); err != nil {
			t.Fatal(err)
		}
		out[name] = lost
	}
	return out
}

// The gates one outpost closes, and the alarms the rules would raise, both
// leave out nothing of a component whose power a cycle cut, its BMC included.
func TestACycleHoldsTheBMCOfWhatLosesPower(t *testing.T) {
	t.Parallel()
	r := newPowerRig(t, pduPower)
	bindOfficialRules(t, r.gw, "generic-device")
	bmc := r.endpointOn(t, "display-1", "outpost-a", "http", true)
	band := r.endpointOn(t, "display-1", "outpost-a", "icmp", false)
	r.listed(t, "3", r.now(t))
	cmd := r.cycle(t)
	d := r.pull(t, "outpost-a")
	if len(d) != 1 {
		t.Fatalf("pulled %+v", d)
	}
	for _, e := range []*storage.Endpoint{bmc, band} {
		if !slices.Contains(d[0].HoldEndpoints, e.ID) {
			t.Errorf("the gates closed are %v, want %s (%s, out of band %v) among them", d[0].HoldEndpoints, e.Name, e.Transport, e.OutOfBand)
		}
	}
	if h := r.holds(t, cmd.ID); !h["display-1"] {
		t.Errorf("holds %v, want display-1 held as having lost its power", h)
	}

	var outpost string
	if err := r.conn.QueryRow(r.ctx, `select user_id::text from outpost where name = 'outpost-a'`).Scan(&outpost); err != nil {
		t.Fatal(err)
	}
	for _, e := range []string{bmc.Name, band.Name} {
		w := storage.OutpostWriter(r.down, e)
		w.Outpost = outpost
		if err := r.gw.InsertPropertySamples(r.ctx, w, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.down, Key: "endpoint-reachable", Instance: e, Value: "down", Source: e, TS: time.Now().UTC()}}); err != nil {
			t.Fatal(err)
		}
	}
	r.exec(t, `update component_event_rule_state set since = since - interval '100 seconds'`)
	if err := r.gw.SweepEventRules(r.ctx, time.Now().Add(100*time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := snapshotRows(t, r.conn, `select dedup_key from alarm where component_id = '`+r.down+`' and cleared_at is null`, true); len(got) != 0 {
		t.Errorf("alarms during the cycle: %v, want none: the BMC and the other endpoint lost power with the display", got)
	}
}

// A card that runs on a frame that lost its power lost its own too, so what
// the card feeds is held; a plain reboot of the frame holds the card alone.
func TestACycleHoldsWhatAHostedCardPowers(t *testing.T) {
	t.Parallel()
	r := newPowerRig(t, pduPower, "card-1", "lamp-1")
	r.listed(t, "3", r.now(t))
	r.exec(t, `insert into host_relationship (upstream_component_id, upstream_instance, downstream_component_id, by) values ($1, 'slot', $2, 'hand')`, r.down, r.rooms["card-1"])
	r.power(t, "card-1", "1", "lamp-1", "")
	cmd := r.cycle(t)
	if d := r.pull(t, "outpost-a"); len(d) != 1 {
		t.Fatalf("pulled %+v", d)
	}
	h := r.holds(t, cmd.ID)
	for _, name := range []string{"display-1", "card-1", "lamp-1"} {
		if lost, ok := h[name]; !ok || !lost {
			t.Errorf("holds %v, want %s held as having lost its power", h, name)
		}
	}
}

// Rebooting a PoE switch itself takes the power of the cameras it feeds, and
// the server holds them, so a slow camera does not alarm. The gates close too.
func TestRebootingAPoESwitchHoldsWhatItFeeds(t *testing.T) {
	t.Parallel()
	// The switch's driver has a reboot of the whole switch beside its port command.
	k := poePower
	k.api = strings.Replace(poePower.api, `"commands": [`, `"commands": [{"command_type": "reboot", "request": {"method": "POST", "path": "/api/reboot"}}, `, 1)
	r := newPowerRig(t, k, "module-1")
	cam := r.endpointOn(t, "camera-1", "outpost-a", "icmp", false)
	r.exec(t, `insert into host_relationship (upstream_component_id, upstream_instance, downstream_component_id, by) values ($1, 'slot', $2, 'hand')`, r.up, r.rooms["module-1"])
	cmd, err := r.gw.IssueComponentCommand(r.ctx, r.actor, r.up, "reboot", "", nil, nil, allRoute())
	if err != nil {
		t.Fatalf("reboot the switch: %v", err)
	}
	var sent *storage.CommandDelivery
	for _, d := range r.pull(t, "outpost-a") {
		if d.ID == cmd.ID {
			sent = &d
		}
	}
	if sent == nil {
		t.Fatal("the switch's outpost was not given the reboot")
	}
	if !slices.Contains(sent.HoldEndpoints, cam.ID) {
		t.Errorf("the gates closed are %v, want the camera's %s", sent.HoldEndpoints, cam.ID)
	}
	h := r.holds(t, cmd.ID)
	if lost, ok := h["camera-1"]; !ok || !lost {
		t.Errorf("holds %v, want camera-1 held as having lost its power", h)
	}
	if lost, ok := h["module-1"]; !ok || lost {
		t.Errorf("holds %v, want module-1 (it runs on the switch) held but not as having lost power", h)
	}
	if lost, ok := h["switch-1"]; !ok || lost {
		t.Errorf("holds %v, want the switch held, rebooting, not as having lost power", h)
	}
}

// Setting one port of the switch holds what that port feeds and nothing else:
// it is not a reboot of the switch.
func TestSettingOnePoEPortDoesNotHoldTheWholeSwitch(t *testing.T) {
	t.Parallel()
	r := newPowerRig(t, poePower, "camera-2")
	r.power(t, "switch-1", "ge9", "camera-2", "")
	r.listed(t, "ge2", r.now(t))
	cmd, err := r.gw.IssueComponentCommand(r.ctx, r.actor, r.up, "set-poe", "", nil, []byte(`{"port": "ge2", "state": "off"}`), allRoute())
	if err != nil {
		t.Fatalf("set the port: %v", err)
	}
	r.pull(t, "outpost-a")
	if h := r.holds(t, cmd.ID); len(h) != 0 {
		t.Errorf("a direct set of one port wrote holds %v, want none: it is no reboot of the switch", h)
	}
}
