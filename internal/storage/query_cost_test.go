package storage_test

import (
	"context"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycost"
)

// What the paths that run often cost Postgres as the fleet grows (#3707). Each
// runs at two sizes in every test run, and fails when a statement runs once per
// item with no reason given. make query-cost runs them with thousands of items
// and prints the tables for a PR body. Change a query on a path that is not
// here, and the path joins this file.

// A relationship with a fleet of quiet alarms below it is removed: the rule
// sweep checks them all.
func TestQueryCostOfCheckingAlarmsBelowARemovedRelationship(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "check the quiet alarms below a removed relationship",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select n, (select id from product limit 1) from unnest(array['core', 'access']) n`)
			db.Exec(t, `insert into component (name, product_id) select 'leaf-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into component_dependency (component_id, upstream_id, kind)
				select c.id, u.id, 'path' from component c join component u on u.name = case when c.name = 'access' then 'core' else 'access' end
				where c.name = 'access' or c.name like 'leaf-%'`)
			db.Exec(t, unreachableSQL, `core`)
			db.Exec(t, unreachableSQL, `leaf-%`)
			db.Exec(t, `update alarm set root_alarm_id = (select a.id from alarm a join component c on c.id = a.component_id where c.name = 'core')
				where component_id in (select id from component where name like 'leaf-%')`)
			if err := gw.DeleteComponentDependency(ctx, "", "access", "path", "core", all, all); err != nil {
				t.Fatal(err)
			}
			return func() error { return gw.ExportRecheckRoots(ctx) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var moved int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from alarm where root_gone`).Scan(&moved); err != nil {
				t.Fatal(err)
			}
			if moved != items {
				t.Errorf("the sweep dropped the root of %d alarms, want %d", moved, items)
			}
		},
	})
}

// unreachableSQL opens a Reachability lost alarm, as the shipped rule raises
// it, on every component whose name is like $1.
const unreachableSQL = `insert into alarm (owner_kind, component_id, severity, message, dedup_key, raised_by_rule_id)
	select 'component', c.id, 'high', 'down', 'rule:' || r.id || ':tcp', r.id from component c, component_event_rule r
	where c.name like $1 and r.name = 'reachability-lost'`

// A switch stops answering above a fleet of open alarms, each already grouped
// under the smaller switch between: its one raise moves them all.
func TestQueryCostOfAnOutageMovingTheAlarmsBelowIt(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "an outage moves the open alarms below it",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select n, (select id from product limit 1) from unnest(array['core', 'access']) n`)
			db.Exec(t, `insert into component (name, product_id) select 'leaf-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into component_dependency (component_id, upstream_id, kind)
				select c.id, u.id, 'path' from component c join component u on u.name = case when c.name = 'access' then 'core' else 'access' end
				where c.name = 'access' or c.name like 'leaf-%'`)
			db.Exec(t, unreachableSQL, `access`)
			db.Exec(t, unreachableSQL, `leaf-%`)
			db.Exec(t, `update alarm set root_alarm_id = (select a.id from alarm a join component c on c.id = a.component_id where c.name = 'access')
				where component_id in (select id from component where name like 'leaf-%')`)
			db.Exec(t, unreachableSQL, `core`)
			var core string
			if err := db.Conn.QueryRow(ctx, `select a.id::text from alarm a join component c on c.id = a.component_id where c.name = 'core'`).Scan(&core); err != nil {
				t.Fatal(err)
			}
			return func() error { return gw.ExportRootRound(ctx, core) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var moved int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from alarm a join alarm r on r.id = a.root_alarm_id
				join component c on c.id = r.component_id where c.name = 'core'`).Scan(&moved); err != nil {
				t.Fatal(err)
			}
			if moved != items+1 {
				t.Errorf("the core switch's outage took in %d alarms, want %d", moved, items+1)
			}
		},
	})
}

// Many snoozes run out at the same moment: the sweep ends each in its own
// transaction and names the systems whose pages list the alarm (#3722).
func TestQueryCostOfEndingExpiredSnoozes(t *testing.T) {
	t.Parallel()
	// One transaction per alarm, so a snooze somebody is changing right now
	// holds up only itself.
	const own = "each snooze ends in its own transaction"
	querycost.Check(t, querycost.Path{
		Name: "end the snoozes that ran out",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'leaf-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into system (name) select 'room-' || n from generate_series(1, $1::int) n`, items/10)
			db.Exec(t, `insert into system_member (system_id, component_id)
				select y.id, c.id from component c join system y on y.name = 'room-' || (1 + substr(c.name, 6)::int % $1::int)`, items/10)
			db.Exec(t, `insert into alarm (owner_kind, component_id, severity, message, dedup_key)
				select 'component', id, 'high', 'down', 'hand' from component`)
			db.Exec(t, `insert into alarm_snooze (component_id, dedup_key, snoozed_until)
				select id, 'hand', now() - interval '1 minute' from component`)
			return func() error {
				_, err := gw.EndExpiredSnoozes(ctx, items)
				return err
			}
		},
		PerItem: map[string]string{
			"select $3 from alarm_snooze":           own,
			"with lockable_rule as":                 own,
			"select id::text from alarm where":      own,
			"delete from alarm_snooze where":        own,
			"from system_member where component_id": own,
			"from unnest($1::uuid[]) as t(o) where": own,
			"advisory_xact_lock(hashtextextended(":  own,
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var left int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from alarm_snooze`).Scan(&left); err != nil {
				t.Fatal(err)
			}
			if left != 0 {
				t.Errorf("%d of %d expired snoozes are still there", left, items)
			}
		},
	})
}
