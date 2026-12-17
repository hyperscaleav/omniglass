package storage_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/accesspath"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycost"
)

// What the server reads of relationships on its busy paths (#3634): the root
// of an alarm, a rule's read of the ports things are plugged into, the
// worklist an outpost pulls, and what a command holds.

// relateAll makes a relationship of a type for each row of a select of the
// downstream's id, the upstream's id and the upstream instance.
func relateAll(t testing.TB, db *querycost.DB, relType, rows string, args ...any) {
	t.Helper()
	db.Exec(t, `insert into `+relType+`_relationship (downstream_component_id, upstream_component_id, upstream_instance, by) select x.down, x.up, x.inst, 'seed' from (`+rows+`) x(down, up, inst)`, args...)
}

// fleet makes the named number of components called prefix-1 and on.
func fleet(t testing.TB, db *querycost.DB, prefix string, n int) {
	t.Helper()
	db.Exec(t, `insert into component (name, product_id) select $1 || '-' || n, (select id from product limit 1) from generate_series(1, $2::int) n`, prefix, n)
}

// bindPortRule has the shipped port rule watch every component fleet makes.
func bindPortRule(t testing.TB, db *querycost.DB) {
	t.Helper()
	db.Exec(t, `insert into component_event_rule_binding (rule_id, product_id) select r.id, (select id from product limit 1) from component_event_rule r where r.name = $1`, storage.PortLinkRule)
}

// The busy reads of relationships find each one by the index on the end they
// start from. With a search of the index priced as the only fair choice, none
// falls back to reading a whole table: a read that can only scan costs every
// alarm and every reboot the whole fleet.
func TestTheBusyReadsOfRelationshipsSearchAnIndex(t *testing.T) {
	t.Parallel()
	r := newPortRig(t)
	mustExec(t, r.conn, `insert into component (name, product_id) select 'many-' || n, (select id from product limit 1) from generate_series(1, 600) n`)
	for _, relType := range []string{"power", "connection", "host", "signal"} {
		carries, value := "", ""
		if relType == "signal" {
			carries, value = ", carries", ", 'media'"
		}
		mustExec(t, r.conn, `insert into `+relType+`_relationship (downstream_component_id, upstream_component_id, upstream_instance, by`+carries+`)
			select d.id, u.id, 'p' || n, 'seed'`+value+` from generate_series(61, 600) n join component d on d.name = 'many-' || n
			join component u on u.name = 'many-' || (n % 60 + 1)`)
		mustExec(t, r.conn, `analyze `+relType+`_relationship`)
	}
	for name, read := range storage.ExportRelationshipReads(r.comps["switch-1"]) {
		plan, err := accesspath.Explain(r.ctx, r.conn, read[0].(string), read[1:]...)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		seen := 0
		for _, s := range plan {
			if !strings.HasSuffix(s.Relation, "_relationship") {
				continue
			}
			seen++
			if !strings.Contains(s.Cond, "stream_component_id = ") || s.Disabled {
				t.Errorf("%s reads all of a table: %s", name, s)
			}
		}
		if seen == 0 {
			t.Errorf("%s reads no relationship table:\n\t%s", name, plan)
		}
	}
}

// One component stops answering in a fleet where every component has power and
// a connection: the read of its root is of what is above it, not of the fleet.
func TestQueryCostOfRootingOneAlarmInALargeFleet(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "root one alarm in a fleet where everything has relationships",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			fleet(t, db, "switch", items/10)
			fleet(t, db, "pdu", items/10)
			fleet(t, db, "leaf", items)
			for relType, up := range map[string]string{"connection": "switch", "power": "pdu"} {
				relateAll(t, db, relType, `select d.id, u.id, 'p' || n from generate_series(1, $1::int) n join component d on d.name = 'leaf-' || n
					join component u on u.name = '`+up+`-' || ((n - 1) / 10 + 1)`, items)
			}
			db.Exec(t, unreachableSQL, `switch-1`)
			db.Exec(t, unreachableSQL, `leaf-1`)
			var leaf string
			if err := db.Conn.QueryRow(ctx, `select a.id::text from alarm a join component c on c.id = a.component_id where c.name = 'leaf-1'`).Scan(&leaf); err != nil {
				t.Fatal(err)
			}
			return func() error { return gw.ExportRootRound(ctx, leaf) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var rooted int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from alarm where root_alarm_id is not null`).Scan(&rooted); err != nil {
				t.Fatal(err)
			}
			if rooted != 1 {
				t.Errorf("%d alarms have a root, want leaf-1's alone", rooted)
			}
		},
	})
}

// A batch of port readings is evaluated, one from each of twenty switches in a
// fleet: half of them have something plugged into the port and half have
// nothing. The cost is the batch's, however large the fleet.
func TestQueryCostOfEvaluatingPortReadings(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "evaluate a port reading from each of twenty switches",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			bindPortRule(t, db)
			fleet(t, db, "switch", items)
			fleet(t, db, "leaf", items)
			relateAll(t, db, "connection", `select d.id, u.id, 'ge1' from generate_series(1, $1::int, 2) n
				join component d on d.name = 'leaf-' || n join component u on u.name = 'switch-' || n`, items)
			switches, err := storage.ExportCollectStrings(ctx, db.Conn, `select c.id::text from component c join generate_series(1, 20) n on c.name = 'switch-' || n`)
			if err != nil {
				t.Fatal(err)
			}
			land := func(v string) error {
				var rows []storage.PropertySampleWrite
				for _, id := range switches {
					rows = append(rows, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: id,
						Key: storage.PortLinkKey, Instance: "ge1", Value: v, TS: time.Now().UTC()})
				}
				return insertProperties(ctx, gw, rows)
			}
			if err := land("up"); err != nil {
				t.Fatal(err)
			}
			return func() error { return land("down") }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var pending int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from component_event_rule_state where pending = 'fire'`).Scan(&pending); err != nil {
				t.Fatal(err)
			}
			if pending != 10 {
				t.Errorf("%d ports are about to raise, want the 10 with something plugged in", pending)
			}
		},
	})
}

// One port of a switch goes down: whether a planned command explains it is
// read for what is plugged into that port, not for the whole switch.
func TestQueryCostOfAPortGoingDownOnALargeSwitch(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "raise the alarm of one port on a large switch",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			bindPortRule(t, db)
			fleet(t, db, "switch", 1)
			fleet(t, db, "leaf", items)
			relateAll(t, db, "connection", `select d.id, u.id, 'ge' || n from generate_series(1, $1::int) n join component d on d.name = 'leaf-' || n
				join component u on u.name = 'switch-1'`, items)
			if err := insertProperties(ctx, gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: "switch-1",
				Key: storage.PortLinkKey, Instance: "ge1", Value: "down", TS: time.Now().UTC()}}); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `update component_event_rule_state set since = since - interval '1 minute'`)
			return func() error { return gw.SweepEventRules(ctx, time.Now()) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var open int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from alarm where cleared_at is null`).Scan(&open); err != nil {
				t.Fatal(err)
			}
			if open != 1 {
				t.Errorf("%d alarms are open, want the port's", open)
			}
		},
	})
}

// An outpost pulls its worklist: everything on it is reached through one of
// its gateways, and every tenth component through nothing.
func TestQueryCostOfPullingAWorklistReachedThroughGateways(t *testing.T) {
	t.Parallel()
	var through int
	querycost.Check(t, querycost.Path{
		Name: "pull a worklist where most components are reached through a gateway",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "site"}, all, all); err != nil {
				t.Fatal(err)
			}
			fleet(t, db, "gw", items/10)
			fleet(t, db, "leaf", items)
			relateAll(t, db, "connection", `select d.id, u.id, 'p' || n from generate_series(1, $1::int) n join component d on d.name = 'leaf-' || n
				join component u on u.name = 'gw-' || ((n - 1) / 10 + 1) where n % 10 <> 0`, items)
			db.Exec(t, `insert into endpoint (name, transport, component, outpost_id, params) select 'icmp', 'icmp', c.id, (select user_id from outpost where name = 'site'), '{"target": "10.0.0.1"}'
				from component c`)
			db.Exec(t, `insert into task (id, mode, endpoint_id, spec, enabled) select 't-' || id, 'poll', id, '{}', true from endpoint`)
			return func() error {
				wl, err := gw.OutpostWorklist(ctx, "site")
				through = 0
				for _, task := range wl.Tasks {
					through += len(task.ConnectionUpstreams)
				}
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			if want := items * 9 / 10; through < want {
				t.Errorf("%d tasks are reached through a gateway, want %d or more", through, want)
			}
		},
	})
}

// An outpost pulls a reboot of a server that a large part of its fleet runs
// on: the gates it closes are read in a set number of statements.
func TestQueryCostOfARebootThatTakesManyDown(t *testing.T) {
	t.Parallel()
	var held int
	querycost.Check(t, querycost.Path{
		Name: "pull a reboot of a host many components run on",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "site"}, all, all); err != nil {
				t.Fatal(err)
			}
			if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "reboot-proto", Label: "Reboot", Version: "1.0.0", Spec: []byte(rebootProtoSpec)}); err != nil {
				t.Fatal(err)
			}
			fleet(t, db, "server", 1)
			fleet(t, db, "leaf", items)
			fleet(t, db, "other", items)
			relateAll(t, db, "host", `select d.id, u.id, null::text from component d join component u on u.name = 'server-1' where d.name like 'leaf-%'`)
			relateAll(t, db, "power", `select d.id, u.id, substr(d.name, 7) from component d join component u on u.name = 'other-1' where d.name like 'other-%' and d.name <> 'other-1'`)
			db.Exec(t, `insert into endpoint (name, transport, component, outpost_id, driver_id, params)
				select 'tcp', 'tcp', c.id, (select user_id from outpost where name = 'site'), case when c.name = 'server-1' then (select id from driver where name = 'reboot-proto') end, '{"target": "10.0.0.1:1"}'
				from component c`)
			db.Exec(t, `insert into command (owner_kind, component_id, command_type_id, instance, status)
				select 'component', c.id, (select id from command_type where name = 'reboot'), '', 'issued' from component c where c.name = 'server-1'`)
			return func() error {
				got, err := gw.PendingOutpostCommands(ctx, "site")
				held = 0
				for _, d := range got {
					held += len(d.HoldEndpoints)
				}
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			if held != items+1 {
				t.Errorf("the reboot holds %d endpoints, want the server's and the %d on it", held, items)
			}
		},
	})
}
