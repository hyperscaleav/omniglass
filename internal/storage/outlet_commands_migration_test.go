package storage_test

import (
	"context"
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// The architect's ruling of 2026-11-29 (#2891): outlet-off and outlet-on are
// dropped outright for set-outlet, by a one-time backfill. Every command an
// install issued of either reads back as set-outlet with the state it switched
// to, its history and its id kept and the rewrite audited; the two types go;
// a re-run changes nothing; and a fresh database takes it as nothing.

const outletCommandsVersion = "20261129164424"

const outletCommandsFile = "migrations/20261129164424_outlet_commands_become_set_outlet.sql"

func TestOutletCommandsBecomeSetOutlet(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	comp, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "power-1"}, all, all, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	if err := migrate.RollbackBelow(dsn, outletCommandsVersion); err != nil {
		t.Fatalf("roll back below the backfill: %v", err)
	}
	conn := connectDSN(t, dsn)
	// The database as the old boot seed left it: outlet-off and outlet-on,
	// no set-outlet.
	mustExec(t, conn, `delete from command_type where namespace = 'og' and name = 'set-outlet'`)
	mustExec(t, conn, `insert into command_type (namespace, name, label, description, params_schema, official,
			disruptive, quiet_seconds, hold_seconds, power_outlet_param, instance_param) values
		('og', 'outlet-off', 'Outlet Off', 'old', '{"type": "object", "required": ["outlet"], "properties": {"outlet": {"type": "integer"}}}', true,
			true, 15, 300, 'outlet', 'outlet'),
		('og', 'outlet-on', 'Outlet On', 'old', '{"type": "object", "required": ["outlet"], "properties": {"outlet": {"type": "integer"}}}', true,
			false, 0, 0, null, 'outlet')`)
	issued := func(typ, params, instance, status string) int64 {
		t.Helper()
		var id int64
		if err := conn.QueryRow(ctx, `with ev as (
				insert into event (owner_kind, component_id, event_type_id, instance, origin, message, attributes, provenance, source)
				values ('component', $1::uuid, (select id from event_type where name = 'command-issued'), $4, 'caused', 'command ' || $2 || ' issued', to_jsonb($3::text), 'observed', 'command')
				returning id)
			insert into command (owner_kind, component_id, command_type_id, instance, params, caused_event_id, status, settled_at, executed_at)
			select 'component', $1::uuid, (select id from command_type where namespace = 'og' and name = $2), $4, $3::jsonb, ev.id, $5,
				case when $5 = 'issued' then null else now() end, case when $5 = 'issued' then null else now() end
			from ev returning command.id`, comp.ID, typ, params, instance, status).Scan(&id); err != nil {
			t.Fatalf("plant %s: %v", typ, err)
		}
		return id
	}
	// An operator's own driver binds outlet-on: that type stays, and so do
	// its commands, one still pending, which still delivers through it.
	mustExec(t, conn, `insert into driver (name, label, version, spec) values ('my-pdu', 'My PDU', '1.0.0',
		'{"version": 1, "transport": "http", "inputs": [{"name": "host", "kind": "string", "required": true},
			{"name": "port", "kind": "number", "default": "80"}],
			"commands": [{"command_type": "outlet-on", "request": {"method": "POST", "path": "/on", "body": {"outlet": "${arg.outlet}"}}}]}')`)
	offID := issued("outlet-off", `{"outlet": 2}`, "2", "settled")
	onID := issued("outlet-on", `{"outlet": 3}`, "3", "settled")
	pendingOn := issued("outlet-on", `{"outlet": 4}`, "4", "issued")
	oldOff := issued("outlet-off", `{"outlet": 1}`, "", "failed") // before #2890 named its instance

	if err := migrate.Run(dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}

	rows := `select c.id || ' ' || t.name || ' ' || c.params::text || ' @' || c.instance || ' ' || c.status
		from command c join command_type t on t.id = c.command_type_id`
	if got, want := sortedCopy(snapshotRows(t, conn, rows, true)), sortedCopy([]string{
		itoa(offID) + ` set-outlet {"state": "off", "outlet": 2} @2 settled`,
		itoa(onID) + ` outlet-on {"outlet": 3} @3 settled`,
		itoa(pendingOn) + ` outlet-on {"outlet": 4} @4 issued`,
		itoa(oldOff) + ` set-outlet {"state": "off", "outlet": 1} @ failed`,
	}); !slices.Equal(got, want) {
		t.Errorf("commands after the backfill:\n got %v\nwant %v", got, want)
	}
	if got := snapshotRows(t, conn, `select namespace || '/' || name || ' official=' || official from command_type where name in ('outlet-off', 'outlet-on')`, true); !slices.Equal(got, []string{"local/outlet-on official=false"}) {
		t.Errorf("the retired types after the backfill: %v, want outlet-on alone, which an operator's driver binds, now the operator's to edit or delete", got)
	}
	var audits int
	if err := conn.QueryRow(ctx, `select count(*) from audit_log where resource = 'command' and verb = 'update' and actor_user_id is null
		and old->>'command_type' in ('outlet-off', 'outlet-on') and new->>'command_type' = 'set-outlet'`).Scan(&audits); err != nil || audits != 2 {
		t.Errorf("audit rows for the rewritten commands: %d (%v), want 2", audits, err)
	}
	// The boot seed takes the backfill's set-outlet as its own, and a command
	// reads back whole through the gateway.
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed after the backfill: %v", err)
	}
	rec, err := gw.GetComponentCommand(ctx, comp.ID, offID, scope.Set{All: true})
	if err != nil || rec.CommandType != "set-outlet" || rec.Status != "settled" {
		t.Fatalf("the rewritten outlet-off read back = %+v (%v), want a settled set-outlet", rec, err)
	}

	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge"}, all, all); err != nil {
		t.Fatal(err)
	}
	drv, outpost, name := "my-pdu", "edge", "power-1"
	if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &drv, Component: &name, Outpost: &outpost, Choice: storage.AnyOutpost,
		Inputs: map[string]string{"host": "10.0.0.9"}}, all); err != nil {
		t.Fatalf("attach the operator's driver: %v", err)
	}
	pending, err := gw.PendingOutpostCommands(ctx, "edge")
	if err != nil || len(pending) != 1 || pending[0].ID != pendingOn || pending[0].CommandType != "outlet-on" {
		t.Fatalf("pending deliveries = %+v (%v), want the kept outlet-on, through the operator's driver", pending, err)
	}

	state := `select 'c' || c.id || c.command_type_id || c.params::text from command c
		union all select 't' || t.id || t.name from command_type t
		union all select 'l' || count(*) from audit_log`
	before := sortedCopy(snapshotRows(t, conn, state, true))
	rerunUp(t, conn, outletCommandsFile)
	if got := sortedCopy(snapshotRows(t, conn, state, true)); !slices.Equal(before, got) {
		t.Errorf("a re-run changed the rows:\nbefore %v\n after %v", before, got)
	}
}

// A fresh database never held the outlet commands, so the backfill writes
// nothing, not even set-outlet, which is the boot seed's to write.
func TestAFreshDatabaseTakesTheOutletCommandBackfillAsNothing(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	conn := connectDSN(t, storagetest.NewDSN(t))
	var n int
	if err := conn.QueryRow(context.Background(), `select count(*) from command_type`).Scan(&n); err != nil || n != 0 {
		t.Errorf("command types on a fresh database after every migration: %d (%v), want none", n, err)
	}
}
