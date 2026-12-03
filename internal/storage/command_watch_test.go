package storage_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A delivered command with a target carries a settle watch (#2891, the
// architect's ruling of 2026-11-29): the poll that emits its target on the
// component's endpoints on the delivering outpost, read every second, never
// faster than the poll's min_interval, until the command's window closes. A
// command with no target watches nothing.
func TestADeliveredCommandCarriesASettleWatchOnThePollThatEmitsItsTarget(t *testing.T) {
	t.Parallel()
	r := newGateRig(t)
	ctx := context.Background()
	attachFerritePDUAPI(t, r.depFixture, "pdu-g")
	conn := connectDSN(t, r.dsn)
	var outlets string
	if err := conn.QueryRow(ctx, `select id::text from task where endpoint_id = $1::uuid and spec->>'function' = 'outlets'`, r.endpoint).Scan(&outlets); err != nil {
		t.Fatalf("the outlets walk's task: %v", err)
	}
	cmd, err := r.gw.IssueCommand(ctx, r.actor, "component", "pdu-g", "set-outlet", "", nil, json.RawMessage(`{"outlet": 2, "state": "reboot"}`))
	if err != nil {
		t.Fatal(err)
	}
	d := r.deliveryOf(t, cmd.ID)
	// The window is delivered as the time left (#2912), never a timestamp: a
	// fresh command has nearly all of its 90 s.
	if len(d.Watch) != 1 || d.Watch[0].TaskID != outlets || d.Watch[0].EveryMs != 1000 ||
		d.Watch[0].ForMs > 90_000 || d.Watch[0].ForMs < 60_000 {
		t.Fatalf("set-outlet's watch = %+v, want the outlets walk %s every 1000 ms for what is left of its 90 s window", d.Watch, outlets)
	}

	// Delivered as a duration, the watch is what is left on the server's clock
	// at each pull: a command issued 60 s ago has about 30 s of its 90 s, and
	// one whose window has closed has no watch.
	mustExec(t, conn, `update command set ts = ts - interval '60 seconds', dispatched_at = null where id = $1`, cmd.ID)
	if d := r.deliveryOf(t, cmd.ID); len(d.Watch) != 1 || d.Watch[0].ForMs > 30_000 || d.Watch[0].ForMs < 1_000 {
		t.Fatalf("the watch of a command issued 60 s ago = %+v, want what is left of its 90 s window (under 30 s)", d.Watch)
	}
	mustExec(t, conn, `update command set ts = ts - interval '60 seconds', dispatched_at = null where id = $1`, cmd.ID)
	if d := r.deliveryOf(t, cmd.ID); len(d.Watch) != 0 {
		t.Fatalf("the watch of a command whose window closed = %+v, want none", d.Watch)
	}

	// A poll declaring a min_interval floors the watch.
	var spec string
	if err := conn.QueryRow(ctx, `select spec::text from driver where name = 'ferrite-pdu-snmp'`).Scan(&spec); err != nil {
		t.Fatal(err)
	}
	slow := strings.Replace(spec, `"name": "outlets"`, `"name": "outlets", "min_interval": "3s"`, 1)
	if slow == spec {
		t.Fatalf("the shipped spec has no outlets poll to floor: %s", spec)
	}
	mustExec(t, conn, `update driver set spec = $1::jsonb where name = 'ferrite-pdu-snmp'`, slow)
	cmd, err = r.gw.IssueCommand(ctx, r.actor, "component", "pdu-g", "set-outlet", "", nil, json.RawMessage(`{"outlet": 3, "state": "on"}`))
	if err != nil {
		t.Fatal(err)
	}
	if d := r.deliveryOf(t, cmd.ID); len(d.Watch) != 1 || d.Watch[0].EveryMs != 3000 {
		t.Fatalf("the watch under a 3s min_interval = %+v, want every 3000 ms", d.Watch)
	}

	// An emit with a static instance suffix lands under its bare key, so it
	// is watched as the key.
	mustExec(t, conn, `update task set spec = jsonb_set(spec, '{emits}', '[{"name": "outlet-state[2]", "lane": "property", "extract": {"oid": "1.3.6.1.4.1.55560.2.1.2.2"}}]')
		where id::text = $1`, outlets)
	cmd, err = r.gw.IssueCommand(ctx, r.actor, "component", "pdu-g", "set-outlet", "", nil, json.RawMessage(`{"outlet": 2, "state": "on"}`))
	if err != nil {
		t.Fatal(err)
	}
	if d := r.deliveryOf(t, cmd.ID); len(d.Watch) != 1 || d.Watch[0].TaskID != outlets {
		t.Fatalf("the watch over a suffixed emit = %+v, want the task", d.Watch)
	}

	if _, err := r.gw.CreateCommandType(ctx, "", storage.CommandTypeSpec{Name: "pdu-beep"}); err != nil {
		t.Fatal(err)
	}
	mustExec(t, conn, `update driver set spec = jsonb_set(spec, '{commands}', spec->'commands' || '[{"command_type": "pdu-beep", "request": {"method": "POST", "path": "/beep"}}]')
		where name = 'ferrite-pdu-api'`)
	cmd, err = r.gw.IssueCommand(ctx, r.actor, "component", "pdu-g", "pdu-beep", "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := r.deliveryOf(t, cmd.ID); len(d.Watch) != 0 {
		t.Fatalf("a command with no target watches %+v, want nothing", d.Watch)
	}
}
