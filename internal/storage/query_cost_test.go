package storage_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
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
			db.Exec(t, networkLinksSQL(`from component c join component u on u.name = case when c.name = 'access' then 'core' else 'access' end where c.name = 'access' or c.name like 'leaf-%'`))
			db.Exec(t, unreachableSQL, `core`)
			db.Exec(t, unreachableSQL, `leaf-%`)
			db.Exec(t, `update alarm set root_alarm_id = (select a.id from alarm a join component c on c.id = a.component_id where c.name = 'core')
				where component_id in (select id from component where name like 'leaf-%')`)
			if err := storagetest.Disconnect(ctx, gw, "", "access", connection.KindNetworkLink, "core", all); err != nil {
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

// One connection goes in a fleet with many open alarms elsewhere: the sweep reads
// what is below it, and none of the others (#4166).
func TestQueryCostOfCheckingOneMarkAmongManyAlarms(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name:  "check one marked component among many open alarms",
		Items: 2000, // fewer, and Postgres scans the few pages there are
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select n, (select id from product limit 1) from unnest(array['core', 'panel']) n`)
			db.Exec(t, `insert into component (name, product_id) select 'far-' || n, (select id from product limit 1) from generate_series(1, 10 * $1::int) n`, items)
			db.Exec(t, networkLinksSQL(`from component c join component u on u.name = 'core' where c.name = 'panel'`))
			for _, name := range []string{"core", "panel", "far-%"} {
				db.Exec(t, unreachableSQL, name)
			}
			db.Exec(t, `update alarm set root_alarm_id = (select a.id from alarm a join component c on c.id = a.component_id where c.name = 'core')
				where component_id = (select id from component where name = 'panel')`)
			db.Exec(t, `insert into alarm_root_recheck_due (component_id) select id from component where name = 'core'`)
			db.Exec(t, `analyze`)
			return func() error { return gw.ExportRecheckRoots(ctx) }
		},
	})
	for sql, large := range r.Large.Costs {
		if small := r.Small.Costs[sql]; strings.HasPrefix(sql, "with recursive") && large.Pages > 2*small.Pages+20 {
			t.Errorf("it read %d pages among %d alarms and %d among %d, want no growth: %s", small.Pages, 10*r.Small.Items, large.Pages, 10*r.Large.Items, sql)
		}
	}
}

// networkLinksSQL connects component c to the network through component u, for
// each pair ends (a FROM clause) gives, as the write rule stores such a link.
func networkLinksSQL(ends string) string {
	return `with made as (
		insert into connection_relationship (from_component_id, to_component_id, kind, medium, reached_through, by)
		select u.id, c.id, 'network-link', 'cat6', true, 'hand' ` + ends + ` returning id, from_component_id, to_component_id
	), carried as (
		insert into connection_relationship_protocol (connection_id, protocol, direction, provider) select id, 'network', 'both', 'from' from made
	), claimed as (
		insert into connection_claim (connection_id, source) select id, 'hand' from made
	)
	insert into connection_edge (connection_id, protocol, provider_component_id, dependent_component_id, reached_through)
	select id, 'network', from_component_id, to_component_id, true from made`
}

// unreachableSQL opens a Reachability lost alarm, as the shipped rule raises
// it, on every component whose name is like $1.
const unreachableSQL = `insert into alarm (owner_kind, component_id, severity, message, dedup_key, raised_by_rule_id)
	select 'component', c.id, 'high', 'down', 'rule:' || r.id || ':tcp', r.id from component c, component_event_rule r
	where c.name like $1 and r.name = 'reachability-lost'`

// darkPortsSQL opens a Port link down alarm for every component whose name is
// like $1, on its switch, about the port of its own name.
const darkPortsSQL = `insert into alarm (owner_kind, component_id, severity, message, dedup_key, raised_by_rule_id)
	select 'component', s.id, 'average', 'dark', 'rule:' || r.id || ':' || c.name, r.id
	from component c join connection_edge e on e.dependent_component_id = c.id and e.provider_port = c.name
	join component s on s.id = e.provider_component_id, component_event_rule r
	where c.name like $1 and r.name = 'port-link-down'`

// portFleet is items displays, each fed by one power strip and plugged into a
// port of a switch, 20 to a switch, their outages and their dark ports open, and the alarm of
// the component root opened last. It returns that alarm.
func portFleet(t testing.TB, db *querycost.DB, items int, root string) (*storage.PG, string) {
	ctx := context.Background()
	gw := db.Gateway(t)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	db.Exec(t, `insert into component (name, product_id) select 'strip', (select id from product limit 1)`)
	db.Exec(t, `insert into component (name, product_id) select 'switch-' || n, (select id from product limit 1) from generate_series(0, $1::int / 20) n`, items)
	db.Exec(t, `insert into component (name, product_id) select 'leaf-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
	db.Exec(t, networkLinksSQL(`from component c join component u on u.name = 'switch-' || (substr(c.name, 6)::int / 20) where c.name like 'leaf-%'`))
	db.Exec(t, `update connection_edge e set provider_port = c.name from component c where c.id = e.dependent_component_id`)
	db.Exec(t, strings.ReplaceAll(strings.ReplaceAll(networkLinksSQL(`from component c join component u on u.name = 'strip' where c.name like 'leaf-%'`),
		"'network-link', 'cat6', true", "'power-cord', 'power-cord', false"), "'network'", "'ac_power'"))
	for _, name := range []string{"leaf-%", "strip"} {
		if name != root {
			db.Exec(t, unreachableSQL, name)
		}
	}
	db.Exec(t, darkPortsSQL, "leaf-%")
	// The rest of the fleet, the same at both sizes: without it the tables are a
	// few pages long, and Postgres scans them whole as the cheaper read.
	db.Exec(t, `insert into component (name, product_id) select 'far-switch-' || n, (select id from product limit 1) from generate_series(0, 100) n`)
	db.Exec(t, `insert into component (name, product_id) select 'far-leaf-' || n, (select id from product limit 1) from generate_series(1, 2000) n`)
	db.Exec(t, networkLinksSQL(`from component c join component u on u.name = 'far-switch-' || (substr(c.name, 10)::int / 20) where c.name like 'far-leaf-%'`))
	db.Exec(t, unreachableSQL, "far-leaf-%")
	if root == "strip" {
		db.Exec(t, unreachableSQL, root)
	} else {
		db.Exec(t, `update alarm set root_alarm_id = (select a.id from alarm a join component c on c.id = a.component_id where c.name = 'strip')
			where component_id in (select id from component where name like 'leaf-%')`)
	}
	db.Exec(t, `analyze`)
	var alarm string
	if err := db.Conn.QueryRow(ctx, `select a.id::text from alarm a join component c on c.id = a.component_id where c.name = $1 and $1 = 'strip' or c.name = 'switch-0' and a.dedup_key like '%:' || $1`, root).Scan(&alarm); err != nil {
		t.Fatal(err)
	}
	return gw, alarm
}

// A power strip dies under everything it feeds, and each switch port facing one
// is dark: its one raise takes them all in (#4166).
func TestQueryCostOfAStripTakingInDarkPorts(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "a power strip takes in its loads and their dark ports",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw, strip := portFleet(t, db, items, "strip")
			return func() error { return gw.ExportRootRound(context.Background(), strip) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var moved int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from alarm a join alarm r on r.id = a.root_alarm_id
				join component c on c.id = r.component_id where c.name = 'strip'`).Scan(&moved); err != nil {
				t.Fatal(err)
			}
			if moved != 2*items {
				t.Errorf("the strip took in %d alarms, want %d and their %d ports", moved, items, items)
			}
		},
	})
}

// One port goes dark on a switch with many other dark ports. What finding its
// cause reads does not grow with them.
func TestQueryCostOfOneDarkPortAmongMany(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name: "find the cause of one dark port among many",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw, port := portFleet(t, db, items, "leaf-1")
			return func() error { return gw.ExportRootRound(context.Background(), port) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var root string
			if err := db.Conn.QueryRow(context.Background(), `select c.name from alarm a join alarm r on r.id = a.root_alarm_id
				join component c on c.id = r.component_id where a.dedup_key like '%:leaf-1'`).Scan(&root); err != nil || root != "strip" {
				t.Errorf("the port is under %q (%v), want the strip", root, err)
			}
		},
	})
	for sql, large := range r.Large.Costs {
		if small := r.Small.Costs[sql]; large.Pages > 2*small.Pages+20 {
			t.Errorf("it read %d pages among %d ports and %d among %d, want no growth: %s", small.Pages, r.Small.Items, large.Pages, r.Large.Items, sql)
		}
	}
}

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
			db.Exec(t, networkLinksSQL(`from component c join component u on u.name = case when c.name = 'access' then 'core' else 'access' end where c.name = 'access' or c.name like 'leaf-%'`))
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

// A power strip dies under everything it feeds, with a rule of an operator's own
// on that reads each one's battery (#4197). Every open alarm below is asked,
// and all of them are grouped.
func TestQueryCostOfAnOutageAskingARuleOfYourOwn(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "an outage asks a rule of your own about the open alarms below it",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `update correlation_rule set enabled = false`)
			db.Exec(t, `insert into correlation_rule (namespace, name, events, related_events, side, protocols, time_limit, type, enabled, "when")
				values ('local', 'battery-ran-out', '[{"sample_key": "endpoint-reachable"}]', '[{"sample_key": "endpoint-reachable", "alarm_effect": "outage"}]', 'upstream', '{ac_power}', interval '1 day', 'caused_by', true, 'event.value["battery-charge"] < 0.1')`)
			db.Exec(t, `insert into component (name, product_id) values ('strip', (select id from product limit 1))`)
			db.Exec(t, `insert into component (name, product_id) select 'leaf-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
			db.Exec(t, strings.ReplaceAll(strings.ReplaceAll(networkLinksSQL(`from component c join component u on u.name = 'strip' where c.name like 'leaf-%'`),
				"'network-link', 'cat6', true", "'power-cord', 'power-cord', false"), "'network'", "'ac_power'"))
			db.Exec(t, unreachableSQL, `leaf-%`)
			db.Exec(t, `update alarm set correlation_facts = '{"values": {"battery-charge": "0.04"}}'`)
			db.Exec(t, unreachableSQL, `strip`)
			db.Exec(t, `analyze`)
			var strip string
			if err := db.Conn.QueryRow(ctx, `select a.id::text from alarm a join component c on c.id = a.component_id where c.name = 'strip'`).Scan(&strip); err != nil {
				t.Fatal(err)
			}
			return func() error { return gw.ExportRootRound(ctx, strip) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var under int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from alarm where root_alarm_id is not null`).Scan(&under); err != nil {
				t.Fatal(err)
			}
			if under != items {
				t.Errorf("the strip took in %d alarms, want %d", under, items)
			}
		},
	})
}

// A strip that powers a fleet of quiet components is the reason for them all, and
// the sweep checks those reasons again by what the others it powers show (#4578).
// It reads them together, not one component at a time.
func TestQueryCostOfCheckingReasonsAgain(t *testing.T) {
	t.Parallel()
	// Each leaf has stopped and answered again many times: what it shows now is
	// one row, read by a probe, not its whole history sorted (queries.md Q5).
	const history = 40
	// old is how many alarms, for each item, have been open for a day.
	const old = 5
	r := querycost.Check(t, querycost.Path{
		Name:         "check again the reasons of the alarms under one strip",
		LogEveryPlan: true,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'strip', (select id from product limit 1)`)
			db.Exec(t, `insert into component (name, product_id) select 'leaf-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
			db.Exec(t, `with made as (
					insert into connection_relationship (from_component_id, to_component_id, kind, medium, reached_through, by)
					select s.id, c.id, 'power-cord', 'power-cord', false, 'hand' from component c join component s on s.name = 'strip' where c.name like 'leaf-%'
					returning id, from_component_id, to_component_id
				), carried as (
					insert into connection_relationship_protocol (connection_id, protocol, direction, provider) select id, 'ac_power', 'forward', 'from' from made
				)
				insert into connection_edge (connection_id, protocol, provider_component_id, dependent_component_id, reached_through)
				select id, 'ac_power', from_component_id, to_component_id, false from made`)
			db.Exec(t, unreachableSQL, `strip`)
			db.Exec(t, unreachableSQL, `leaf-%`)
			db.Exec(t, `update alarm set correlation_rule_id = r.id, cause_protocol = 'ac_power',
					root_alarm_id = s.id, cause_alarm_id = s.id
				from correlation_rule r, alarm s join component sc on sc.id = s.component_id and sc.name = 'strip'
				where r.name = 'upstream-down' and alarm.id <> s.id`)
			// Many more alarms have been open for a day, past every rule's time
			// limit: the sweep finds the recent few without reading those.
			db.Exec(t, `insert into component (name, product_id) select 'old-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, old*items)
			db.Exec(t, unreachableSQL, `old-%`)
			db.Exec(t, `update alarm set raised_at = now() - interval '1 day' from component c where c.id = alarm.component_id and c.name like 'old-%'`)
			// Newest last, and down: none of them answers now.
			db.Exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, value, provenance, source)
				select now() - n * interval '1 minute', 'component', c.id, t.id, to_jsonb(case when n % 2 = 0 then 'up' else 'down' end), 'observed', ''
				from component c, property_type t, generate_series(1, $1::int) n
				where c.name like 'leaf-%' and t.name = $2`, history, correlate.ReachableKey)
			db.Exec(t, `insert into property_observed (component_id, property_type_id, instance, provenance, observer, observed_at)
				select c.id, t.id, '', 'observed', '', now() from component c, property_type t
				where c.name like 'leaf-%' and t.name = $1`, correlate.ReachableKey)
			db.Exec(t, `vacuum analyze`)
			return func() error { return gw.ExportSharpenReasons(ctx) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var under int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from alarm where root_alarm_id is not null`).Scan(&under); err != nil {
				t.Fatal(err)
			}
			if under != items {
				t.Errorf("%d alarms are under the strip, want all %d: none of the others is shown to answer", under, items)
			}
		},
	})
	for sql, c := range r.Large.Costs {
		if strings.Contains(sql, "with recent as materialized") {
			if read := querycost.RowsRead(c.Plan); read > 3*int64(r.Large.Items) {
				t.Errorf("finding the alarms to ask again read %d rows for %d recent alarms among %d open: it reads every open alarm\n%s", read, r.Large.Items, (old+1)*r.Large.Items, c.Plan)
			}
			continue
		}
		if !strings.Contains(sql, "path as materialized (") {
			continue
		}
		if read := querycost.RowsRead(c.Plan); read > history*int64(r.Large.Items)/4 {
			t.Errorf("the read of what is around the strip read %d rows for %d leaves of %d readings each: it reads their history, not what they show now\n%s", read, r.Large.Items, history, c.Plan)
		}
	}
}

// A scoped reader's alarm list asks which reasons were read off components they
// may not open, over every form of the rules behind them (#4578). The type
// catalog those forms compile against is read once, however many forms there are.
func TestQueryCostOfCheckingWhichReasonsAReaderMaySee(t *testing.T) {
	t.Parallel()
	var alarm string
	querycost.Check(t, querycost.Path{
		Name: "a scoped reader's alarm list checks which reasons they may see",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'strip', (select id from product limit 1)`)
			db.Exec(t, `insert into component (name, product_id) select 'leaf', (select id from product limit 1)`)
			db.Exec(t, unreachableSQL, `strip`)
			db.Exec(t, unreachableSQL, `leaf`)
			db.Exec(t, `update alarm set correlation_rule_id = r.id, cause_protocol = 'ac_power',
					root_alarm_id = s.id, cause_alarm_id = s.id, cause_component_id = s.component_id
				from correlation_rule r, alarm s join component sc on sc.id = s.component_id and sc.name = 'strip'
				where r.name = 'upstream-power-lost' and alarm.id <> s.id`)
			// Each past form says something of its own, so none is the same text.
			db.Exec(t, `insert into past_correlation_rule (rule_id, rule_name, events, related_events, side, protocols, time_limit, "when", rule_official, since, until, replaced_at)
				select r.id, r.name, r.events, r.related_events, r.side, r.protocols, r.time_limit, r."when" || ' && ' || n || ' > 0', r.official, n, n + 1, now() - interval '1 day'
				from correlation_rule r, generate_series(1, $1::int) n where r.name = 'upstream-power-lost'`, items)
			if err := db.Conn.QueryRow(ctx, `select a.id::text from alarm a join component c on c.id = a.component_id where c.name = 'leaf'`).Scan(&alarm); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `vacuum analyze`)
			return func() error {
				_, err := gw.ReasonReads(ctx, []string{alarm}, scope.Set{})
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var forms int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from past_correlation_rule`).Scan(&forms); err != nil {
				t.Fatal(err)
			}
			if forms != items {
				t.Errorf("%d earlier forms, want %d: the path had nothing to compile", forms, items)
			}
		},
	})
}

// The sweep looks after fifty earlier forms of rules, each kept for one open alarm of
// thousands (#4197). It reads the open alarms once, not once for each form.
func TestQueryCostOfKeepingEarlierFormsOfRules(t *testing.T) {
	t.Parallel()
	const forms = 50
	r := querycost.Check(t, querycost.Path{
		Name:         "a sweep keeps the earlier forms of rules that open alarms need",
		LogEveryPlan: true,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'leaf-' || lpad(n::text, 6, '0'), (select id from product limit 1) from generate_series(1, $1::int) n`, items+forms)
			db.Exec(t, unreachableSQL, `leaf-%`)
			db.Exec(t, `update alarm set correlation_version = 1000000`)
			db.Exec(t, `update alarm a set correlation_version = o.n from (select id, row_number() over (order by component_id desc) as n from alarm) o where o.id = a.id and o.n <= $1`, forms)
			db.Exec(t, `insert into past_correlation_rule (rule_id, rule_name, events, related_events, side, protocols, time_limit, "when", rule_official, since, until, replaced_at)
				select r.id, r.name, r.events, r.related_events, r.side, r.protocols, r.time_limit, r."when", r.official, n, n + 1, now() - interval '1 day'
				from correlation_rule r, generate_series(1, $1::int) n where r.name = 'upstream-power-lost'`, forms)
			db.Exec(t, `vacuum analyze`)
			return func() error { return gw.ExportTendPastCorrelationRules(ctx) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var kept int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from past_correlation_rule`).Scan(&kept); err != nil {
				t.Fatal(err)
			}
			if kept != forms {
				t.Errorf("%d earlier forms are kept, want all %d: an open alarm needs each", kept, forms)
			}
		},
	})
	open, read := int64(r.Large.Items+forms), int64(0)
	for _, c := range r.Large.Costs {
		read = max(read, querycost.RowsRead(c.Plan, "past_correlation_rule"))
	}
	if read < open || read > 2*open {
		t.Errorf("the sweep read %d rows of alarms, want about the %d open ones, once", read, open)
	}
}

// One more port goes dark below a switch that already explains thousands, with a rule
// of an operator's own on (#4197). Counting that rule's group reads none of the rest.
func TestQueryCostOfOneMoreAlarmUnderALargeGroup(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "one more alarm goes under a root that already explains many",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into correlation_rule (namespace, name, events, related_events, side, protocols, time_limit, type, enabled, "when")
				values ('local', 'battery-ran-out', '[{"sample_key": "endpoint-reachable"}]', '[{"sample_key": "endpoint-reachable", "alarm_effect": "outage"}]', 'upstream', '{ac_power}', interval '1 day', 'caused_by', true, 'event.value["battery-charge"] < 0.1')`)
			db.Exec(t, `insert into component (name, product_id) select n, (select id from product limit 1) from unnest('{core,last}'::text[]) n`)
			db.Exec(t, `insert into component (name, product_id) select 'leaf-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
			db.Exec(t, networkLinksSQL(`from component c join component u on u.name = 'core' where c.name like 'leaf-%' or c.name = 'last'`))
			db.Exec(t, unreachableSQL, `core`)
			db.Exec(t, unreachableSQL, `leaf-%`)
			db.Exec(t, `update alarm a set root_alarm_id = r.id, cause_alarm_id = r.id from alarm r join component c on c.id = r.component_id where c.name = 'core' and a.id <> r.id`)
			db.Exec(t, unreachableSQL, `last`)
			db.Exec(t, `analyze`)
			var last string
			if err := db.Conn.QueryRow(ctx, `select a.id::text from alarm a join component c on c.id = a.component_id where c.name = 'last'`).Scan(&last); err != nil {
				t.Fatal(err)
			}
			return func() error { return gw.ExportRootRound(ctx, last) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var under int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from alarm where root_alarm_id is not null`).Scan(&under); err != nil {
				t.Fatal(err)
			}
			if under != items+1 {
				t.Errorf("%d alarms are under the switch, want %d", under, items+1)
			}
		},
	})
}

// The sweep after that outage checks what it marked: the smaller switch alone,
// not the alarms behind it (#4132).
func TestQueryCostOfTheSweepAfterAnOutageMovesAlarms(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "check what an outage marked",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := queuedAboveFleet(t, db, items)
			var core string
			if err := db.Conn.QueryRow(ctx, `select a.id::text from alarm a join component c on c.id = a.component_id where c.name = 'core'`).Scan(&core); err != nil {
				t.Fatal(err)
			}
			if err := gw.ExportRootRound(ctx, core); err != nil {
				t.Fatal(err)
			}
			var marks int
			if err := db.Conn.QueryRow(ctx, `select count(*) from alarm_root_recheck_due`).Scan(&marks); err != nil {
				t.Fatal(err)
			}
			if marks != 1 {
				t.Errorf("an outage that moved %d alarms wrote %d marks, want one", items+1, marks)
			}
			return func() error { return gw.ExportRecheckRoots(ctx) }
		},
	})
}

// A core switch goes down after everything it serves, each alarm a root of its
// own with nothing behind it (#4132): the outage takes them all in, and marks
// none of them for the sweep.
func TestQueryCostOfAnOutageTakingInAlarmsThatWereRoots(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "an outage takes in alarms that were roots",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'core', (select id from product limit 1)`)
			db.Exec(t, `insert into component (name, product_id) select 'leaf-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
			db.Exec(t, networkLinksSQL(`from component c join component u on u.name = 'core' where c.name like 'leaf-%'`))
			db.Exec(t, unreachableSQL, `leaf-%`)
			db.Exec(t, unreachableSQL, `core`)
			var core string
			if err := db.Conn.QueryRow(ctx, `select a.id::text from alarm a join component c on c.id = a.component_id where c.name = 'core'`).Scan(&core); err != nil {
				t.Fatal(err)
			}
			return func() error { return gw.ExportRootRound(ctx, core) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var moved, marks int
			if err := db.Conn.QueryRow(context.Background(), `select (select count(*) from alarm where root_alarm_id is not null), (select count(*) from alarm_root_recheck_due)`).Scan(&moved, &marks); err != nil {
				t.Fatal(err)
			}
			if moved != items || marks != 0 {
				t.Errorf("the outage took in %d alarms and wrote %d marks, want %d and none", moved, marks, items)
			}
		},
	})
}

// failedCheckFleet is items alarms open under a core switch's, grouped with
// nothing, and a mark for each component name like marked, as a check for a
// cause that failed leaves it (#4413).
func failedCheckFleet(t testing.TB, db *querycost.DB, items int, marked string) *storage.PG {
	t.Helper()
	gw := db.Gateway(t)
	if err := seed.Run(context.Background(), gw); err != nil {
		t.Fatal(err)
	}
	db.Exec(t, `insert into component (name, product_id) select 'core', (select id from product limit 1)`)
	db.Exec(t, `insert into component (name, product_id) select 'leaf-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
	db.Exec(t, networkLinksSQL(`from component c join component u on u.name = 'core' where c.name like 'leaf-%'`))
	db.Exec(t, unreachableSQL, `leaf-%`)
	db.Exec(t, unreachableSQL, `core`)
	db.Exec(t, `insert into alarm_root_recheck_due (component_id, failed_alarm_id, next_try_at)
		select a.component_id, a.id, now() - interval '1 second' from alarm a join component c on c.id = a.component_id where c.name like $1`, marked)
	return gw
}

func groupedUnderCore(t testing.TB, db *querycost.DB, want int) {
	t.Helper()
	var moved int
	if err := db.Conn.QueryRow(context.Background(), `select count(*) from alarm a join alarm r on r.id = a.root_alarm_id
		join component c on c.id = r.component_id where c.name = 'core'`).Scan(&moved); err != nil {
		t.Fatal(err)
	}
	if moved != want {
		t.Errorf("%d alarms are grouped under the core switch's, want %d", moved, want)
	}
}

// A core switch's check for what it explains failed: the sweep runs it again.
func TestQueryCostOfRunningAFailedCheckAgain(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "run a switch's failed check again",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := failedCheckFleet(t, db, items, "core")
			return func() error { return gw.ExportRetryCauseChecks(context.Background(), time.Now()) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) { groupedUnderCore(t, db, items) },
	})
}

// Every alarm behind the switch failed its check: one sweep takes a batch.
func TestQueryCostOfRunningManyFailedChecksAgain(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "run many failed checks again",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := failedCheckFleet(t, db, items, "leaf-%")
			return func() error { return gw.ExportRetryCauseChecks(context.Background(), time.Now()) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) { groupedUnderCore(t, db, min(items, 1000)) },
	})
}

// One component behind a switch stops answering. What finding its cause reads
// does not grow with the connections of everything else on the switch.
func TestQueryCostOfOneAlarmAmongManyConnections(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name: "find the cause of one alarm among many connections",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'core', (select id from product limit 1)`)
			db.Exec(t, `insert into component (name, product_id) select 'leaf-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
			db.Exec(t, networkLinksSQL(`from component c join component u on u.name = 'core' where c.name like 'leaf-%'`))
			db.Exec(t, unreachableSQL, `core`)
			db.Exec(t, unreachableSQL, `leaf-1`)
			db.Exec(t, `analyze`)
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
				t.Errorf("%d alarms have a cause, want one", rooted)
			}
		},
	})
	for sql, large := range r.Large.Costs {
		if small := r.Small.Costs[sql]; large.Pages > 2*small.Pages+20 {
			t.Errorf("it read %d pages among %d connections and %d among %d, want no growth: %s", small.Pages, r.Small.Items, large.Pages, r.Large.Items, sql)
		}
	}
}

// A switch's Relationships tab, open on a screen, is read again every few
// seconds. It reads that switch's own connections and how their ports stand, and
// nothing of the rest of the fleet's (#4165).
func TestQueryCostOfListingOneSwitchsConnections(t *testing.T) {
	t.Parallel()
	const plugged = 48
	r := querycost.Check(t, querycost.Path{
		Name: "list what one switch connects, among a fleet's connections",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select n, (select id from product limit 1) from unnest(array['core', 'access']) n`)
			db.Exec(t, `insert into component (name, product_id) select 'near-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, plugged)
			db.Exec(t, `insert into component (name, product_id) select 'leaf-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
			db.Exec(t, networkLinksSQL(`from component c join component u on u.name = 'access' where c.name like 'near-%'`))
			db.Exec(t, networkLinksSQL(`from component c join component u on u.name = 'core' where c.name like 'leaf-%'`))
			db.Exec(t, `update connection_edge e set provider_port = 'ge' || n from (select ctid, row_number() over (partition by provider_component_id) n from connection_edge) x where x.ctid = e.ctid`)
			db.Exec(t, `analyze`)
			all := scope.Set{All: true}
			sc := storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all, ComponentCommand: all}
			return func() error {
				l, err := gw.ListRelationships(ctx, storage.RelationshipFilter{Type: "connection", Upstream: "access", UpstreamKind: "component"}, sc)
				if err != nil {
					return err
				}
				if len(l.Relationships) != plugged {
					return fmt.Errorf("listed %d connections, want %d", len(l.Relationships), plugged)
				}
				return nil
			}
		},
	})
	// Looking each one up by index reads up to 4 pages. Postgres may read the
	// whole component table instead while that is cheaper, never when it is not.
	for sql, large := range r.Large.Costs {
		if limit := int64(4*plugged + 20); int64(large.Pages) > limit {
			t.Errorf("it read %d pages among %d connections, want at most %d however many there are: %s", int64(large.Pages), r.Large.Items, limit, sql)
		}
	}
}

// An access switch's alarm waits to be sent, with a fleet of quiet alarms under
// it, while the core switch above it is out (#3741): its delivery puts it under
// the core's, and marks the ones under it for the sweep. They are not locked.
func TestQueryCostOfDeliveringAnAlarmWithAlarmsUnderIt(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "deliver an alarm that gets a new root, with alarms under it",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := queuedAboveFleet(t, db, items)
			return func() error { return deliverUnsent(gw) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var marks, under int
			if err := db.Conn.QueryRow(context.Background(), `select (select count(*) from alarm_root_recheck_due), (select count(*) from alarm a join alarm r on r.id = a.root_alarm_id
				join component c on c.id = r.component_id where c.name = 'access')`).Scan(&marks, &under); err != nil {
				t.Fatal(err)
			}
			// One for each alarm under it, and its own, which was a root (#4132).
			if marks != items+1 || under != items {
				t.Errorf("delivery marked %d components and left %d alarms where they were, want %d and %d", marks, under, items+1, items)
			}
		},
	})
}

// The sweep after that delivery moves the alarms it marked.
func TestQueryCostOfMovingTheAlarmsADeliveryMarked(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "check the alarms a delivery marked",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := queuedAboveFleet(t, db, items)
			if err := deliverUnsent(gw); err != nil {
				t.Fatal(err)
			}
			return func() error { return gw.ExportRecheckRoots(context.Background()) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var under int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from alarm a join alarm r on r.id = a.root_alarm_id
				join component c on c.id = r.component_id where c.name = 'core'`).Scan(&under); err != nil {
				t.Fatal(err)
			}
			if under != items+1 {
				t.Errorf("%d alarms are under the core switch's, want %d", under, items+1)
			}
		},
	})
}

// queuedAboveFleet is a core switch and an access switch below it, both out,
// and items components behind the access switch, their alarms quiet under its
// alarm. That one names no root yet and its raise is queued.
func queuedAboveFleet(t testing.TB, db *querycost.DB, items int) *storage.PG {
	t.Helper()
	gw := db.Gateway(t)
	if err := seed.Run(context.Background(), gw); err != nil {
		t.Fatal(err)
	}
	db.Exec(t, `insert into component (name, product_id) select n, (select id from product limit 1) from unnest(array['core', 'access']) n`)
	db.Exec(t, `insert into component (name, product_id) select 'leaf-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
	db.Exec(t, networkLinksSQL(`from component c join component u on u.name = case when c.name = 'access' then 'core' else 'access' end where c.name = 'access' or c.name like 'leaf-%'`))
	for _, name := range []string{"core", "access", "leaf-%"} {
		db.Exec(t, unreachableSQL, name)
	}
	db.Exec(t, `update alarm set root_alarm_id = (select a.id from alarm a join component c on c.id = a.component_id where c.name = 'access')
		where component_id in (select id from component where name like 'leaf-%')`)
	db.Exec(t, `insert into notification (alarm_id, component_id, rule_name, type_name, transition, subject, text, target_name, channel, status)
		select a.id, a.component_id, 'r', 'alarm-raised', 'raised', 'down', 'down', 'ops-chat', 'webhook', 'queued'
		from alarm a join component c on c.id = a.component_id where c.name = 'access'`)
	return gw
}

// deliverUnsent takes the one queued notification, which must not be sent.
func deliverUnsent(gw *storage.PG) error {
	took, err := gw.DeliverNext(context.Background(), func(context.Context, storage.NotificationSend) storage.SendResult {
		return storage.SendResult{Reason: "a caused alarm's raise was sent"}
	})
	if err == nil && !took {
		err = fmt.Errorf("nothing was queued")
	}
	return err
}

// landRecordsPath lands one batch of a service's records, one value of each
// lane per record: the ingest path every UCC platform poll and webhook takes
// (#3633). Half the records are about components and half about systems. With
// matched false no record has a relationship, so all of them are kept as
// unmatched records. With compared the service's driver matches records
// (#3760), so each brings its compared fields, the same in both batches.
func landRecordsPath(name string, matched, compared bool) querycost.Path {
	const service, key = "ucc", "ucc-room-id"
	return querycost.Path{
		Name:      name,
		LocksUpTo: landingLocks,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) values ($1, (select id from product limit 1))`, service)
			db.Exec(t, `insert into component (name, product_id) select 'codec-' || n, (select id from product limit 1) from generate_series(1, $1::int, 2) n`, items)
			db.Exec(t, `insert into system (name) select 'room-' || n from generate_series(2, $1::int, 2) n`, items)
			if matched {
				db.Exec(t, `insert into manages_relationship (upstream_component_id, key_id, value, upstream_instance, downstream_component_id, downstream_system_id, by)
					select u.id, (select id from property_type where name = $2), 'R-' || n, 'R-' || n, c.id, s.id, 'seed'
					from generate_series(1, $1::int) n cross join (select id from component where name = $3) u
					left join component c on c.name = 'codec-' || n left join system s on s.name = 'room-' || n`, items, key, service)
			}
			if compared {
				matchingService(t, db, gw, service)
			}
			var id string
			if err := db.Conn.QueryRow(ctx, `select id::text from component where name = $1`, service).Scan(&id); err != nil {
				t.Fatal(err)
			}
			keys := make([]storage.IdentityKey, items)
			for n := range keys {
				keys[n] = storage.IdentityKey{Key: key, Value: fmt.Sprintf("R-%d", n+1)}
			}
			land := func(batch string, v float64) error {
				res, err := gw.ResolveRecordOwners(ctx, map[string][]storage.IdentityKey{id: keys})
				if err != nil {
					return err
				}
				b := storage.IngestBatch{BatchID: batch, Writer: storage.PushWriter()}
				f := &storage.FannedRows{Writer: storage.FanoutWriter(id)}
				now := time.Now().UTC()
				for _, k := range keys {
					if compared {
						b.Records = append(b.Records, storage.ServiceRecordWrite{ServiceID: id, Key: k.Key, Value: k.Value,
							Fields: map[string]string{"ucc-room-id": k.Value, "serial-number": "SN-" + k.Value}})
					}
					o, ok := res[id].Owners[k]
					ref := recordOf(res[id], k)
					if ok {
						f.Relationships = append(f.Relationships, o.RelationshipID)
					} else {
						// Kept under the record, and listed (#3820).
						o = storage.IdentityOwner{Kind: "record", ID: ref.ID}
						b.Unmatched = append(b.Unmatched, storage.UnmatchedRecordWrite{ManagedByID: id, Key: k.Key, Value: k.Value, Count: 2, FirstAt: now, LastAt: now, Keys: []string{"participant-count"}})
					}
					f.Metrics = append(f.Metrics, storage.MetricSampleWrite{OwnerKind: o.Kind, OwnerID: o.ID, Key: "participant-count", Value: v, Source: service + "/http", Record: ref})
					f.Properties = append(f.Properties, storage.PropertySampleWrite{OwnerKind: o.Kind, OwnerID: o.ID, Key: "call-state", Value: fmt.Sprintf("s%v", v), Source: service + "/http", Record: ref})
				}
				if len(f.Metrics) > 0 {
					b.Fanned = f
				}
				_, err = gw.LandBatch(ctx, b)
				return err
			}
			// The first batch makes the series, so the one measured is an
			// ordinary later one. Its stamps are put back a minute, as they are
			// between two polls.
			if err := land("first", 1); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `update manages_relationship_live set last_reported_at = now() - interval '1 minute'`)
			db.Exec(t, `delete from match_due`)
			return func() error { return land("second", 2) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			ctx := context.Background()
			var landed, unmatched int
			if err := db.Conn.QueryRow(ctx, `select count(*) from property where value = '"s2"'`).Scan(&landed); err != nil {
				t.Fatal(err)
			}
			if err := db.Conn.QueryRow(ctx, `select count(*) from unmatched_record`).Scan(&unmatched); err != nil {
				t.Fatal(err)
			}
			wantLanded, wantUnmatched := items, 0
			if !matched {
				wantUnmatched = min(items, storage.UnmatchedBound)
			}
			if compared {
				var kept, due int
				if err := db.Conn.QueryRow(ctx, `select (select count(*) from service_record_field), (select count(*) from match_due)`).Scan(&kept, &due); err != nil {
					t.Fatal(err)
				}
				// Every record keeps what it says, past the unmatched list's
				// bound too.
				if kept != 2*items || due != 0 {
					t.Errorf("%d fields kept and %d records due a match again, want %d and none", kept, due, 2*items)
				}
			}
			if landed != wantLanded || unmatched != wantUnmatched {
				t.Errorf("%d values landed and %d records are unmatched, want %d and %d", landed, unmatched, wantLanded, wantUnmatched)
			}
		},
	}
}

// The timed pass over the records of a service gone quiet (#3773): items on the
// unmatched list with a value kept to read, and items more that keep nothing.
// One part of each takes them in the same few statements at any number.
func TestQueryCostOfExpiringUnmatchedRecords(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "expire a quiet service's unmatched records",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw, id := serviceOfRecords(t, db, items, 0)
			db.Exec(t, `update service_record set heard_at = now() - interval '8 days', has_values = true`)
			db.Exec(t, `insert into unmatched_record (upstream_component_id, key_id, value, heard_count, first_heard_at, last_heard_at)
				select service_id, key_id, value, 1, heard_at, heard_at from service_record`)
			db.Exec(t, `insert into service_record_field (service_id, key_id, value, property_type_id, compared, said_value)
				select service_id, key_id, value, (select id from property_type where name = 'software-version'), false, '1.0' from service_record`)
			db.Exec(t, `insert into service_record (service_id, key_id, value, heard_at)
				select $1::uuid, (select id from property_type where name = 'ucc-room-id'), 'quiet-' || n, now() - interval '8 days'
				from generate_series(1, $2::int) n`, id, items)
			db.Exec(t, `analyze`)
			return func() error {
				_, err := gw.PruneUnmatchedRecords(context.Background(), time.Now().Add(-7*24*time.Hour), 10000)
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var listed, kept, records int
			if err := db.Conn.QueryRow(context.Background(), `select (select count(*) from unmatched_record),
				(select count(*) from service_record_field), (select count(*) from service_record)`).Scan(&listed, &kept, &records); err != nil {
				t.Fatal(err)
			}
			if listed != 0 || kept != 0 || records != items {
				t.Errorf("%d listed, %d values kept and %d records, want none, none and %d", listed, kept, records, items)
			}
		},
	})
}

// A service's poll lands on what its records are about, half of them
// components.
func TestQueryCostOfLandingMatchedRecords(t *testing.T) {
	t.Parallel()
	querycost.Check(t, landRecordsPath("land a service's batch, every record with a relationship", true, false))
}

// A service's batch of records no relationship names.
func TestQueryCostOfLandingUnmatchedRecords(t *testing.T) {
	t.Parallel()
	querycost.Check(t, landRecordsPath("land a service's batch, every record unmatched", false, false))
}

// The same two batches from a service whose driver matches records: what a
// poll pays to find that no compared field changed.
func TestQueryCostOfLandingComparedRecords(t *testing.T) {
	t.Parallel()
	querycost.Check(t, landRecordsPath("land a service's batch, every record with a relationship and unchanged compared fields", true, true))
	querycost.Check(t, landRecordsPath("land a service's batch, every record unmatched with unchanged compared fields", false, true))
}

// matchingService makes a component an instance of a product whose driver
// matches records.
func matchingService(t testing.TB, db *querycost.DB, gw *storage.PG, service string) {
	t.Helper()
	name := "platform"
	if _, err := gw.CreateDriver(context.Background(), "", storage.Driver{Name: name, Label: name, Version: "1.0.0", Spec: []byte(matchingSpec)}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateProduct(context.Background(), "", storage.Product{Name: name, Label: name, Kind: string(storage.ProductService), DriverID: &name, ComponentType: "display"}); err != nil {
		t.Fatal(err)
	}
	db.Exec(t, `update component set product_id = (select id from product where name = $1) where name = $2`, name, service)
}

// A new platform's whole list is matched at once, in a fleet of 5,000 other
// components with serial numbers: the pass looks each value up and never walks
// the fleet. When every record and as many components all say one value, such
// as N/A, the pass still reads in step with the items: a record looked up
// against every component (a cross product) would read a hundred times more
// at ten times the items, which no count of calls can see.
func TestQueryCostOfMatchingRecords(t *testing.T) {
	t.Parallel()
	querycost.Check(t, matchCostPath("match a service's records to components and propose each", false))
	shared := querycost.Check(t, matchCostPath("match a service's records that all say one value many components say too", true))
	pages := func(r querycost.Run) (n int64) {
		for _, c := range r.Costs {
			n += c.Pages
		}
		return n
	}
	// In step is about ten times the pages at ten times the items; a cross
	// product is about a hundred times. Three times in step is the line.
	small, large, grew := pages(shared.Small), pages(shared.Large), int64(shared.Large.Items/max(shared.Small.Items, 1))
	t.Logf("one shared value: %d pages for %d items, %d for %d", small, shared.Small.Items, large, shared.Large.Items)
	if large > 3*grew*small {
		t.Errorf("one shared value: the pass read %d pages for %d items and %d for %d, more than in step with the items",
			small, shared.Small.Items, large, shared.Large.Items)
	}
}

// matchCostPath is a service's records waiting to be matched against a fleet
// of 5,000 components. Shared, every record says N/A, and so do as many
// components as there are records, so none is proposed.
func matchCostPath(name string, shared bool) querycost.Path {
	return querycost.Path{
		Name: name,
		// A round is up to matchMarksAtOnce records, so its locks are taken once
		// a round, not once a record: more items are more rounds.
		PerItem: map[string]string{
			"select pg_advisory_xact_lock": "each round takes the pass's lock; a round is up to a thousand records",
		},
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into location (name, location_type) values ('north', (select id from location_type where name = 'campus'))`)
			db.Exec(t, `insert into component (name, product_id, location_id) select n, (select id from product where name = 'generic-device'), (select id from location) from unnest(array['ucc']) n`)
			db.Exec(t, `insert into component (name, product_id, location_id) select 'codec-' || n, (select id from product where name = 'generic-device'), (select id from location) from generate_series(1, 5000) n`)
			matchingService(t, db, gw, "ucc")
			db.Exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, value, provenance, source)
				select now(), 'component', id, (select id from property_type where name = 'serial-number'),
					to_jsonb(case when $1 and substr(name, 7)::int <= $2 then 'N/A' else 'SN-' || substr(name, 7) end), 'observed', 'snmp'
				from component where name like 'codec-%'`, shared, items)
			db.Exec(t, `insert into unmatched_record (upstream_component_id, key_id, value, heard_count, first_heard_at, last_heard_at)
				select (select id from component where name = 'ucc'), (select id from property_type where name = 'ucc-device-id'), 'd' || n, 1, now(), now() from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into service_record (service_id, key_id, value) select upstream_component_id, key_id, value from unmatched_record`)
			db.Exec(t, `delete from match_due`)
			db.Exec(t, `insert into service_record_field (service_id, key_id, value, property_type_id, compared, said_value)
				select upstream_component_id, key_id, value, (select id from property_type where name = 'serial-number'), true,
					case when $1 then 'N/A' else 'SN-' || substr(value, 2) end from unmatched_record`, shared)
			db.Exec(t, `update match_key set refilled = true`)
			for _, table := range []string{"component", "match_value", "service_record", "service_record_field", "unmatched_record", "match_due", "manages_relationship"} {
				db.Exec(t, `analyze `+table)
			}
			return func() error { _, err := gw.MatchRecords(ctx); return err }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var linked, proposed, several, due int
			if err := db.Conn.QueryRow(context.Background(), `select (select count(*) from manages_relationship), (select count(*) from service_record where first_match),
				(select count(*) from service_record where outcome = 'several'), (select count(*) from match_due)`).Scan(&linked, &proposed, &several, &due); err != nil {
				t.Fatal(err)
			}
			want, wantSeveral := items, 0
			if shared {
				want, wantSeveral = 0, items
			}
			if linked != 0 || proposed != want || several != wantSeveral || due != 0 {
				t.Errorf("linked %d records, proposed %d, found several for %d and left %d marks, want none, %d, %d and none", linked, proposed, several, due, want, wantSeveral)
			}
		},
	}
}

// managedReboots fills db with items codecs, each managed by one platform as
// its own record and read by another outpost, and a reboot of each sent
// through the platform, its first delivery gone silent.
func managedReboots(t testing.TB, db *querycost.DB, items int) *storage.PG {
	ctx, all := context.Background(), scope.Set{All: true}
	gw := db.Gateway(t)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	for _, o := range []string{"cloud", "site"} {
		if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: o}, all, all); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"rig-reboot", "rig-set-volume", "set-device-mute"} {
		spec := storage.CommandTypeSpec{Name: name}
		switch name {
		case "rig-set-volume":
			spec.TargetMetricType, spec.SettleWindowSeconds, spec.ValueParam = "volume", 15, "level"
			spec.ParamsSchema = []byte(`{"type":"object","required":["level"],"properties":{"level":{"type":"number"}}}`)
		case "set-device-mute":
			spec.TargetPropertyType, spec.SettleWindowSeconds = "mute", 15
		}
		if _, err := gw.CreateCommandType(ctx, "", spec); err != nil {
			t.Fatal(err)
		}
	}
	for name, spec := range map[string]string{"ucc-proto": uccSpec, "codec-proto": codecSpec} {
		if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: name, Label: name, Version: "1.0.0", Spec: []byte(spec)}); err != nil {
			t.Fatal(err)
		}
	}
	db.Exec(t, `insert into component (name, product_id) select 'ucc', (select id from product limit 1)`)
	db.Exec(t, `insert into component (name, product_id) select 'codec-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
	db.Exec(t, `insert into endpoint (name, transport, component, outpost_id, driver_id, params)
		select 'tcp', 'tcp', c.id, (select user_id from outpost where name = case when c.name = 'ucc' then 'cloud' else 'site' end),
			(select id from driver where name = case when c.name = 'ucc' then 'ucc-proto' else 'codec-proto' end), '{"target": "10.0.0.1:1"}'
		from component c where c.name = 'ucc' or c.name like 'codec-%'`)
	db.Exec(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_component_id, key_id, value, by)
		select (select id from component where name = 'ucc'), 'D-' || name, id, (select id from property_type where name = 'ucc-room-id'), 'D-' || name, 'seed'
		from component where name like 'codec-%'`)
	db.Exec(t, `insert into command (owner_kind, component_id, command_type_id, instance, status, dispatched_at, first_dispatched_at, delivery_count,
			relationship_type, relationship_id, target_kind, target_id, via_component_id)
		select 'component', r.downstream_component_id, (select id from command_type where name = 'reboot'), '', 'issued', now() - interval '1 minute', now() - interval '1 minute', 1,
			'management', r.id, 'component', r.downstream_component_id, r.upstream_component_id
		from manages_relationship r`)
	return gw
}

// A platform's outpost pulls a reboot of every codec the platform manages
// (#3633), each held by the server as it goes.
func TestQueryCostOfPullingManagedReboots(t *testing.T) {
	t.Parallel()
	var pulled int
	querycost.Check(t, querycost.Path{
		Name: "pull a reboot of every component a platform manages",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := managedReboots(t, db, items)
			return func() error {
				got, err := gw.PendingOutpostCommands(context.Background(), "cloud")
				pulled = len(got)
				return err
			}
		},
		LocksPerItem: "each command delivered is claimed by a row lock, so no second pull delivers it",
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var held int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from command_hold`).Scan(&held); err != nil {
				t.Fatal(err)
			}
			if pulled != items || held != items {
				t.Errorf("pulled %d and held %d, want %d of each", pulled, held, items)
			}
		},
	})
}

// The settlement sweep ends the hold of every codec that is back.
func TestQueryCostOfEndingCommandHolds(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "end the holds of every component that is back up",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := managedReboots(t, db, items)
			db.Exec(t, `insert into command_hold (command_id, component_id) select id, component_id from command`)
			db.Exec(t, `update command set executed_at = now() - interval '30 seconds'`)
			db.Exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
				select now() - s.ago, 'component', c.id, (select id from property_type where name = 'endpoint-reachable'), 'tcp', to_jsonb(s.v), 'observed', 'tcp'
				from component c cross join (values ('down', interval '20 seconds'), ('up', interval '5 seconds')) s(v, ago) where c.name like 'codec-%'`)
			return func() error { return gw.ExportEndCommandHolds(context.Background()) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var ended int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from command_hold where ended_at is not null`).Scan(&ended); err != nil {
				t.Fatal(err)
			}
			if ended != items {
				t.Errorf("ended %d holds, want %d", ended, items)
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
			db.Exec(t, `insert into membership_relationship (downstream_system_id, upstream_component_id, by)
				select y.id, c.id, 'hand' from component c join system y on y.name = 'room-' || (1 + substr(c.name, 6)::int % $1::int)`, items/10)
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
			"select $3 from alarm_snooze":                              own,
			"with lockable_rule as":                                    own,
			"select id::text from alarm where":                         own,
			"delete from alarm_snooze where":                           own,
			"from membership_relationship where upstream_component_id": own,
			"from unnest($1::uuid[]) as t(o) where":                    own,
			"advisory_xact_lock(hashtextextended(":                     own,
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

// A service pushes a record for each system of a large fleet (#3633), each
// landing through the manages relationship for its record key, as the bus
// lands it: one read places them all, one transaction lands them.
func TestQueryCostOfLandingAServicesRecords(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name:      "land a push of one record per system",
		LocksUpTo: presenceLocks,
		Each:      storage.RecordPresenceWrite,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'bookings', id from product where name = 'generic-service'`)
			db.Exec(t, `insert into system (name) select 'sys-' || n from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_system_id, key_id, value, by)
				select c.id, s.name, s.id, k.id, s.name, 'seed' from component c, system s, property_type k
				where c.name = 'bookings' and s.name like 'sys-%' and k.name = 'ucc-room-id'`)
			db.Exec(t, `analyze`)
			var service string
			if err := db.Conn.QueryRow(ctx, `select id::text from component where name = 'bookings'`).Scan(&service); err != nil {
				t.Fatal(err)
			}
			keys := make([]storage.IdentityKey, items)
			for i := range keys {
				keys[i] = storage.IdentityKey{Key: "ucc-room-id", Value: fmt.Sprintf("sys-%d", i+1)}
			}
			at := time.Now().UTC()
			return func() error {
				found, err := gw.ResolveRecordOwners(ctx, map[string][]storage.IdentityKey{service: keys})
				if err != nil {
					return err
				}
				fanned := storage.FannedRows{Writer: storage.FanoutWriter(service)}
				for i, k := range keys {
					o, ok := found[service].Owners[k]
					if !ok {
						return fmt.Errorf("record %s matched no relationship", k.Value)
					}
					fanned.Relationships = append(fanned.Relationships, o.RelationshipID)
					fanned.Metrics = append(fanned.Metrics, storage.MetricSampleWrite{OwnerKind: o.Kind, OwnerID: o.ID,
						Key: "booking-count", Value: float64(i % 7), TS: at, Source: "bookings/push", Record: recordOf(found[service], k)})
				}
				_, err = gw.LandBatch(ctx, storage.IngestBatch{BatchID: "og.push.records.1", Writer: storage.PushWriter(),
					Fanned: &fanned, PushedBy: service})
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var landed, heard int
			if err := db.Conn.QueryRow(context.Background(), `select (select count(*) from `+storagetest.MetricRows+` m where m.system_id is not null),
				(select count(*) from component_push_live)`).Scan(&landed, &heard); err != nil {
				t.Fatal(err)
			}
			if landed != items || heard != 1 {
				t.Errorf("landed %d values and stamped %d services heard, want %d and 1", landed, heard, items)
			}
		},
	})
}

// landingLocks is the most locks a landing may hold, however many owners it
// writes: the locks every property series shares (ADR-3765), and room for those
// on the tables, their days and their indexes, which do not grow with the batch.
const landingLocks = storage.PropertyLocks + 400

// presenceLocks is the most locks a write of what a service lists may hold: 100
// property locks, and room for those on the tables, their days and their indexes.
// Landings wait for the property locks it holds, so it must hold few of them
// (#3765). It is a number of its own: a larger recordPresenceWrite must fail it.
const presenceLocks = 100 + 200

// A batch that reports one property on each of thousands of components holds
// the same fixed number of locks as one ten times smaller (#3765). With a lock
// for each series, a few such batches at once filled the table of locks that
// all of Postgres shares.
func TestQueryCostOfLandingAPropertyOnEachOfManyComponents(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name:      "land a property on each of many components",
		Items:     5000,
		LocksUpTo: landingLocks,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'codec-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
			rows, err := db.Conn.Query(ctx, `select id::text from component where name like 'codec-%'`)
			if err != nil {
				t.Fatal(err)
			}
			ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				t.Fatal(err)
			}
			b := storage.IngestBatch{BatchID: "wide", Writer: storage.PushWriter()}
			for _, id := range ids {
				b.Properties = append(b.Properties, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: id,
					Key: "power-state", Value: "on", Source: "push", TS: time.Now().UTC()})
			}
			return func() error { _, err := gw.LandBatch(ctx, b); return err }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var n int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from property where provenance = 'observed'`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != items {
				t.Errorf("%d properties landed, want %d", n, items)
			}
		},
	})
}

// A service lists its records of a large fleet, and half of them are gone from
// the list (#3633). One complete read marks every record it left out, and
// writes the presence of each, in sets and not one record at a time.
func TestQueryCostOfACompleteReadOfAServicesList(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name:      "land a complete read that leaves half the records out",
		LocksUpTo: presenceLocks,
		Each:      storage.RecordPresenceWrite,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'bookings', id from product where name = 'generic-service'`)
			db.Exec(t, `insert into system (name) select 'sys-' || n from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_system_id, key_id, value, by)
				select c.id, s.name, s.id, k.id, s.name, 'seed' from component c, system s, property_type k
				where c.name = 'bookings' and s.name like 'sys-%' and k.name = 'ucc-room-id'`)
			db.Exec(t, `insert into manages_relationship_live (relationship_id, last_reported_at) select id, now() from manages_relationship`)
			db.Exec(t, `analyze`)
			var service string
			if err := db.Conn.QueryRow(ctx, `select id::text from component where name = 'bookings'`).Scan(&service); err != nil {
				t.Fatal(err)
			}
			listed := make([]string, 0, items/2)
			for i := 1; i <= items; i += 2 {
				listed = append(listed, fmt.Sprintf("sys-%d", i))
			}
			return func() error {
				_, err := gw.LandBatch(ctx, storage.IngestBatch{BatchID: "og.read.records.1",
					Groups: []storage.IngestGroup{{Writer: storage.OutpostWriter(service, "ep"),
						RecordRead: &storage.RecordReadWrite{Key: "ucc-room-id", Values: listed}}}})
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var missing, written int
			if err := db.Conn.QueryRow(context.Background(), `select
				(select count(*) from manages_relationship_live where missing_since is not null),
				(select count(*) from manages_relationship_live where presence_written = 'missing')`).Scan(&missing, &written); err != nil {
				t.Fatal(err)
			}
			if want := items / 2; missing != want || written != want {
				t.Errorf("%d records marked missing and %d written, want %d of %d", missing, written, want, items)
			}
		},
	})
}

// The server clock's pass finds the records not reported for their record_every
// across a large fleet (#3633): one set of statements, however many records.
func TestQueryCostOfThePassOverRecordsNotReportedInTime(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name:      "mark the records not reported in time",
		Items:     1000,
		LocksUpTo: presenceLocks,
		Each:      storage.RecordPresenceWrite,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			spec := `{"version": 1, "provides": [{"type": "manages", "instances": "records", "for": "system",
				"values": ["booking-count"], "record_key": {"key": "ucc-room-id", "unique": true}, "record_every": "10m"}]}`
			if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "listing", Label: "Listing", Version: "1.0.0", Spec: []byte(spec)}); err != nil {
				t.Fatal(err)
			}
			driver := "listing"
			if _, err := gw.CreateProduct(ctx, "", storage.Product{Name: "listing", Label: "Listing", Kind: string(storage.ProductService),
				DriverID: &driver, ComponentType: "display"}); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'bookings', id from product where name = 'listing'`)
			db.Exec(t, `insert into system (name) select 'sys-' || n from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_system_id, key_id, value, by)
				select c.id, s.name, s.id, k.id, s.name, 'seed' from component c, system s, property_type k
				where c.name = 'bookings' and s.name like 'sys-%' and k.name = 'ucc-room-id'`)
			db.Exec(t, `insert into manages_relationship_live (relationship_id, last_reported_at)
				select id, now() - interval '1 hour' from manages_relationship`)
			// Not the first pass, which marks nothing: it gives each record a whole record_every.
			db.Exec(t, `insert into record_presence_pass (checked_at) values (now())`)
			db.Exec(t, `analyze`)
			return func() error {
				_, err := gw.RecordPresencePass(ctx)
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var missing, written int
			if err := db.Conn.QueryRow(context.Background(), `select
				(select count(*) from manages_relationship_live where missing_since is not null),
				(select count(*) from manages_relationship_live where presence_written = 'missing')`).Scan(&missing, &written); err != nil {
				t.Fatal(err)
			}
			if missing != items || written != items {
				t.Errorf("%d records marked missing and %d written, want %d", missing, written, items)
			}
		},
	})
}

// A pass over what a large service lists writes it in many short transactions, so
// each one may read only the pairs it writes. If it read the service's whole list,
// ten times the records would cost a pass a hundred times the rows (#3765).
func TestQueryCostOfEachWriteOfALargeServicesPresenceReadsOnlyItsPairs(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name:         "write the presence of a large service that went quiet",
		Items:        5000,
		LogEveryPlan: true,
		LocksUpTo:    presenceLocks,
		Each:         storage.RecordPresenceWrite,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'bookings', id from product where name = 'generic-service'`)
			db.Exec(t, `insert into system (name) select 'sys-' || n from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_system_id, key_id, value, by)
				select c.id, s.name, s.id, k.id, s.name, 'seed' from component c, system s, property_type k
				where c.name = 'bookings' and s.name like 'sys-%' and k.name = 'ucc-room-id'`)
			db.Exec(t, `insert into manages_relationship_live (relationship_id, last_reported_at, missing_since, presence_written)
				select id, now(), now(), 'live' from manages_relationship`)
			db.Exec(t, `insert into record_presence_state (service_id, owner_id, owner_kind, instance, presence)
				select upstream_component_id, downstream_system_id, 'system', 'bookings', 'live' from manages_relationship`)
			db.Exec(t, `analyze`)
			return func() error {
				_, err := gw.RecordPresencePass(ctx)
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var written int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from record_presence_state where presence = 'missing'`).Scan(&written); err != nil {
				t.Fatal(err)
			}
			if written != items {
				t.Errorf("%d written, want %d", written, items)
			}
		},
	})
	// Each pair has one relationship and one live row, and Postgres may count an
	// index entry beside its row. Five rows for each pair is room to spare, and far
	// below the service's whole list.
	most := int64(5 * storage.RecordPresenceWrite)
	// What was last written is one small row for each pair. Up to some tens of
	// thousands of them, Postgres finds one scan of the whole table about as cheap
	// as a lookup for each pair, and picks either as its statistics fall. Past that
	// it uses the index. So a write may scan it once, and never once for each pair.
	const lastWritten = "record_presence_state"
	checked := 0
	for _, c := range r.Large.Costs {
		if c.Plan == "" || (!strings.Contains(c.SQL, "for update of l") && !strings.Contains(c.SQL, "as rel_presences")) {
			continue
		}
		checked++
		list := querycost.RowsRead(c.Plan, lastWritten)
		noted := c.Read - list
		t.Logf("rows read in the slowest run at %d records: %d of the list, %d of what was last written", r.Large.Items, list, noted)
		if list > most {
			t.Errorf("one write of %d pairs reads %d rows of a list of %d, want at most %d\n%s", storage.RecordPresenceWrite, list, r.Large.Items, most, c.Plan)
		}
		if noted > int64(r.Large.Items) {
			t.Errorf("one write reads %d rows of %s, more than one scan of its %d\n%s", noted, lastWritten, r.Large.Items, c.Plan)
		}
	}
	if checked != 2 {
		t.Fatalf("found the plans of %d statements, want 2: the lock of the pairs and the read of their presence", checked)
	}
}

// reportedFixture fills db with a managing component that manages items records, half
// components and half systems, and lands a metric, a property and an event on
// each, and a log line on each component, all through the managing component (#3739).
// It returns the managing component's id.
func reportedFixture(t testing.TB, db *querycost.DB, items int) (*storage.PG, string) {
	t.Helper()
	ctx := context.Background()
	gw := db.Gateway(t)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	const manager = "ucc"
	db.Exec(t, `insert into component (name, product_id) values ($1, (select id from product limit 1))`, manager)
	db.Exec(t, `insert into component (name, product_id) select 'codec-' || n, (select id from product limit 1) from generate_series(1, $1::int, 2) n`, items)
	db.Exec(t, `insert into system (name) select 'room-' || n from generate_series(2, $1::int, 2) n`, items)
	db.Exec(t, `insert into manages_relationship (upstream_component_id, key_id, value, upstream_instance, downstream_component_id, downstream_system_id, by)
		select u.id, (select id from property_type where name = 'ucc-room-id'), 'R-' || n, 'R-' || n, c.id, s.id, 'seed'
		from generate_series(1, $1::int) n cross join (select id from component where name = $2) u
		left join component c on c.name = 'codec-' || n left join system s on s.name = 'room-' || n`, items, manager)
	var id string
	if err := db.Conn.QueryRow(ctx, `select id::text from component where name = $1`, manager).Scan(&id); err != nil {
		t.Fatal(err)
	}
	keys := make([]storage.IdentityKey, items)
	for n := range keys {
		keys[n] = storage.IdentityKey{Key: "ucc-room-id", Value: fmt.Sprintf("R-%d", n+1)}
	}
	res, err := gw.ResolveRecordOwners(ctx, map[string][]storage.IdentityKey{id: keys})
	if err != nil {
		t.Fatal(err)
	}
	f := &storage.FannedRows{Writer: storage.FanoutWriter(id)}
	at := time.Now().UTC().Add(-time.Minute)
	for _, k := range keys {
		o := res[id].Owners[k]
		f.Relationships = append(f.Relationships, o.RelationshipID)
		f.Metrics = append(f.Metrics, storage.MetricSampleWrite{OwnerKind: o.Kind, OwnerID: o.ID, Key: "participant-count", Value: 3, TS: at, Source: manager + "/http", Record: recordOf(res[id], k)})
		f.Properties = append(f.Properties, storage.PropertySampleWrite{OwnerKind: o.Kind, OwnerID: o.ID, Key: "call-state", Value: "active", TS: at, Source: manager + "/http", Record: recordOf(res[id], k)})
		f.Events = append(f.Events, storage.EventWrite{OwnerKind: o.Kind, OwnerID: o.ID, Key: "call-started", Message: "started", TS: at, Source: manager + "/http", Record: recordOf(res[id], k)})
		if o.Kind == "component" {
			f.LogLines = append(f.LogLines, storage.LogLineWrite{OwnerKind: "component", OwnerID: o.ID, UpstreamID: id, Source: "rooms", Message: "joined", TS: at, Record: recordOf(res[id], k)})
		}
	}
	if _, err := gw.LandBatch(ctx, storage.IngestBatch{BatchID: "reported-fixture", Writer: storage.PushWriter(), Fanned: f}); err != nil {
		t.Fatal(err)
	}
	db.Exec(t, `analyze`)
	return gw, id
}

// The managing component's page reads what it reported on its records (#3739): its
// current values, then its events, then its log lines, for a reader who may
// view the components and none of the systems, so half of each is counted and
// half is read. Each read is a fixed number of statements, whatever the
// number of records.
func TestQueryCostOfReadingWhatAManagerReported(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "read the values, events and log lines a managing component reported",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw, id := reportedFixture(t, db, items)
			return func() error {
				v, err := gw.ReportedValues(ctx, id, 200, all, scope.Set{})
				if err != nil {
					return err
				}
				if v.Total != items {
					return fmt.Errorf("%d values viewable, want %d", v.Total, items)
				}
				e, err := gw.ReportedEvents(ctx, id, storage.Trailing(24*time.Hour), 200, all, scope.Set{})
				if err != nil {
					return err
				}
				if len(e.Rows) != min(200, (items+1)/2) {
					return fmt.Errorf("%d events read, want %d", len(e.Rows), min(200, (items+1)/2))
				}
				l, err := gw.ReportedLogs(ctx, id, storage.Trailing(24*time.Hour), 200, storage.LogFilter{}, all, all)
				if err != nil {
					return err
				}
				if len(l.Rows) != min(200, (items+1)/2) {
					return fmt.Errorf("%d lines read, want %d", len(l.Rows), min(200, (items+1)/2))
				}
				return nil
			}
		},
	})
}

// The side panel reads what a managing component reported on one thing (#3739): its
// values, events and log lines for one component, and its values and events
// for one system. The filter goes into the SQL, so the read costs one thing's
// rows and never the managing component's records: the same statements, and the rows read
// do not grow with them.
func TestQueryCostOfReadingWhatAManagerReportedOnOneThing(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name:         "read what a managing component reported on one component and on one system",
		LogEveryPlan: true,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			// At a few hundred rows a scan is cheaper than any index, so the planner
			// takes it whatever indexes there are. With scans off, the read is cheap
			// only when an index can serve it, which is what this proves; the
			// setting is for connections opened after it, which are the gateway's.
			var database string
			if err := db.Conn.QueryRow(context.Background(), `select current_database()`).Scan(&database); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `alter database `+pgx.Identifier{database}.Sanitize()+` set enable_seqscan = off`)
			ctx, all := context.Background(), scope.Set{All: true}
			gw, id := reportedFixture(t, db, items)
			var codec, room string
			if err := db.Conn.QueryRow(ctx, `select id::text from component where name = 'codec-1'`).Scan(&codec); err != nil {
				t.Fatal(err)
			}
			if err := db.Conn.QueryRow(ctx, `select id::text from system where name = 'room-2'`).Scan(&room); err != nil {
				t.Fatal(err)
			}
			return func() error {
				for _, one := range []storage.ReportedOwner{{Kind: "component", ID: codec}, {Kind: "system", ID: room}} {
					v, err := gw.ReportedValues(ctx, id, 200, all, all, one)
					if err != nil {
						return err
					}
					if len(v.Rows) != 2 || v.Total != 2 {
						return fmt.Errorf("%s: %d values, total %d, want 2, 2", one.Kind, len(v.Rows), v.Total)
					}
					e, err := gw.ReportedEvents(ctx, id, storage.Trailing(24*time.Hour), 200, all, all, one)
					if err != nil {
						return err
					}
					if len(e.Rows) != 1 {
						return fmt.Errorf("%s: %d events, want 1", one.Kind, len(e.Rows))
					}
					l, err := gw.ReportedLogs(ctx, id, storage.Trailing(24*time.Hour), 200, storage.LogFilter{}, all, all, one)
					if err != nil {
						return err
					}
					if want := map[string]int{"component": 1, "system": 0}[one.Kind]; len(l.Rows) != want {
						return fmt.Errorf("%s: %d log lines, want %d", one.Kind, len(l.Rows), want)
					}
				}
				return nil
			}
		},
	})
	// The filter is in the SQL, but a filter is only as cheap as the index that
	// answers it: without one, the read walks every row the managing component sent in the
	// range to return one thing's. So each statement's rows read must stay put as the
	// managing component's records grow ten times over. Rows read counts the rows a
	// filter throws away too, so a walk shows there. Pages per call is logged but not
	// checked: at 200 items each table here is at most 7 pages, so the count is index
	// and name-lookup overhead, and it moved between 10 and 20 pages on the same code,
	// which failed a merge with nothing wrong. Every plan is logged so a statement that
	// was never planned cannot pass.
	checked := 0
	for sql, large := range r.Large.Costs {
		small := r.Small.Costs[sql]
		if large.Plan == "" || large.Read < 0 {
			continue
		}
		checked++
		short := strings.Join(strings.Fields(sql), " ")
		if len(short) > 120 {
			short = short[:120]
		}
		t.Logf("%s\n  rows read %d -> %d, pages per call %d -> %d\n%s", short, small.Read, large.Read, small.Pages/max(small.Calls, 1), large.Pages/max(large.Calls, 1), large.Plan)
		if grew := large.Read > 2*small.Read && large.Read-small.Read >= 10; grew {
			t.Errorf("a statement reads %d rows at %d items and %d at %d: it reads what the managing component reported on others to return one thing's\n%s\n%s", small.Read, r.Small.Items, large.Read, r.Large.Items, short, large.Plan)
		}
	}
	if checked == 0 {
		t.Error("no statement had a plan logged, so nothing was checked")
	}
}

// A system's property keeps its past values, and a long-lived series has many.
// The values read picks each series' newest one by an index, so its cost is the
// number of series and never how much history each holds (#3739). The history
// here is older than the value in force and landed after it, so a read that
// took the highest id would also give the wrong value; this checks both.
func TestQueryCostOfReadingWhatAManagerReportedDoesNotReadHistory(t *testing.T) {
	t.Parallel()
	const deep = 3 // the series given a history, the first the read picks
	r := querycost.Check(t, querycost.Path{
		Name:         "read the values a managing component reported on systems that keep a long history",
		LogEveryPlan: true,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw, id := reportedFixture(t, db, items)
			db.Exec(t, `insert into property (ts, owner_kind, system_id, property_type_id, instance, value, provenance, source, upstream_component_id)
				select now() - interval '1 hour' - n * interval '1 second', 'system', y.id, (select id from property_type where name = 'call-state'), '',
					to_jsonb(case when n % 2 = 0 then 'idle' else 'ringing' end), 'observed', 'ucc/http', $2::uuid
				from (select id from system order by name limit $1) y cross join generate_series(1, $3::int) n`, deep, id, items*10)
			db.Exec(t, `analyze property`)
			return func() error {
				v, err := gw.ReportedValues(ctx, id, 200, all, all)
				if err != nil {
					return err
				}
				for _, row := range v.Rows {
					if row.Kind == "property" && row.OwnerKind == "system" && string(row.Value) != `"active"` {
						return fmt.Errorf("%s %s reads %s, want the value in force, active", row.Owner, row.Key, row.Value)
					}
				}
				return nil
			}
		},
	})
	// The rows the read takes from the property table itself: one per series it
	// returns when each series' newest row is an index probe, and a series'
	// whole history when it is not. The plan also reads the small owner tables
	// for names, which this leaves out.
	propertyScan := regexp.MustCompile(`on public\.property pr .*\(actual rows=([0-9.]+) loops=(\d+)\)`)
	checked := false
	for _, c := range r.Large.Costs {
		if !strings.Contains(c.SQL, "from property pr") || !strings.Contains(c.SQL, "pr.system_id") || c.Plan == "" {
			continue
		}
		checked = true
		var read float64
		for _, line := range strings.Split(c.Plan, "\n") {
			if m := propertyScan.FindStringSubmatch(line); m != nil {
				rows, _ := strconv.ParseFloat(m[1], 64)
				loops, _ := strconv.ParseFloat(m[2], 64)
				read += rows * loops
			}
		}
		if limit := float64(3 * c.Returned); read > limit {
			t.Errorf("the system properties read takes %.0f rows from the property table to return %d, over %.0f: it reads each series' history\n%s", read, c.Returned, limit, c.Plan)
		}
	}
	if !checked {
		t.Error("no plan was logged for the system properties read, so its rows read were not checked")
	}
}

// A managing component's batch lands a log line on each component its records are about,
// beside a metric, a property and an event on every record: the lines add one
// statement, not one per line (#3739).
func TestQueryCostOfLandingLogLinesOnTheirRecords(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name:      "land a managing component's batch with a log line on each component",
		LocksUpTo: landingLocks,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw, id := reportedFixture(t, db, items)
			keys := make([]storage.IdentityKey, items)
			for n := range keys {
				keys[n] = storage.IdentityKey{Key: "ucc-room-id", Value: fmt.Sprintf("R-%d", n+1)}
			}
			db.Exec(t, `update manages_relationship_live set last_reported_at = now() - interval '1 minute'`)
			return func() error {
				res, err := gw.ResolveRecordOwners(ctx, map[string][]storage.IdentityKey{id: keys})
				if err != nil {
					return err
				}
				f := &storage.FannedRows{Writer: storage.FanoutWriter(id)}
				for _, k := range keys {
					o := res[id].Owners[k]
					f.Relationships = append(f.Relationships, o.RelationshipID)
					if o.Kind == "component" {
						f.LogLines = append(f.LogLines, storage.LogLineWrite{OwnerKind: "component", OwnerID: o.ID, UpstreamID: id, Source: "rooms", Message: "again", Record: recordOf(res[id], k)})
					}
				}
				_, err = gw.LandBatch(ctx, storage.IngestBatch{BatchID: "reported-lines", Writer: storage.PushWriter(), Fanned: f})
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var n int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from log_line where message = 'again' and upstream_component_id is not null`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if want := (items + 1) / 2; n != want {
				t.Errorf("%d lines landed, want %d", n, want)
			}
		},
	})
}

// A managing component reports a value on a system through a relationship, and the landing
// writes it only when it changes the series' newest row, so each landing reads
// that one row first (#3739). The read must be a probe of the series' index and
// cost the same whatever history the series holds: a series on a system with
// months of samples must land as fast as a new one. The history here is older
// than the value in force, and the landed value alternates so a row is written.
func TestQueryCostOfLandingASystemPropertyReadsOneRowOfItsSeries(t *testing.T) {
	t.Parallel()
	var landed int
	r := querycost.Check(t, querycost.Path{
		Name:         "land a managing component's value on a system whose series keeps a long history",
		LogEveryPlan: true,
		LocksUpTo:    landingLocks,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw, id := reportedFixture(t, db, items)
			db.Exec(t, `insert into property (ts, owner_kind, system_id, record_id, property_type_id, instance, value, provenance, source, upstream_component_id)
				select now() - interval '1 hour' - n * interval '1 second', 'system', y.id, (select id from service_record where service_id = $2::uuid and value = 'R-2'),
					(select id from property_type where name = 'call-state'), '', to_jsonb(case when n % 2 = 0 then 'idle' else 'ringing' end), 'observed', 'ucc/http', $2::uuid
				from (select id from system where name = 'room-2') y cross join generate_series(1, $1::int) n`, items*10, id)
			db.Exec(t, `analyze property`)
			key := storage.IdentityKey{Key: "ucc-room-id", Value: "R-2"}
			return func() error {
				res, err := gw.ResolveRecordOwners(ctx, map[string][]storage.IdentityKey{id: {key}})
				if err != nil {
					return err
				}
				o := res[id].Owners[key]
				landed++
				f := &storage.FannedRows{Writer: storage.FanoutWriter(id), Relationships: []string{o.RelationshipID}}
				f.Properties = append(f.Properties, storage.PropertySampleWrite{OwnerKind: o.Kind, OwnerID: o.ID, Key: "call-state", Value: fmt.Sprintf("state-%d", landed), TS: time.Now().UTC(), Source: "ucc/http", Record: recordOf(res[id], key)})
				_, err = gw.LandBatch(ctx, storage.IngestBatch{BatchID: fmt.Sprintf("system-guard-%d", landed), Writer: storage.PushWriter(), Fanned: f})
				return err
			}
		},
	})
	checked := false
	for _, c := range r.Large.Costs {
		if !strings.Contains(c.SQL, "insert into property") || !strings.Contains(c.SQL, "not exists") || c.Plan == "" {
			continue
		}
		checked = true
		small := r.Small.Costs[c.SQL]
		t.Logf("the landing's rows read: %d at %d items, %d at %d\n%s", small.Read, r.Small.Items, c.Read, r.Large.Items, c.Plan)
		if !strings.Contains(c.Plan, "property_record_series_idx") {
			t.Errorf("the landing guard does not read the record's series index\n%s", c.Plan)
		}
		if c.Read > 2*small.Read+10 {
			t.Errorf("the landing reads %d rows at %d items and %d at %d: it reads the series' history\n%s", small.Read, r.Small.Items, c.Read, r.Large.Items, c.Plan)
		}
	}
	if !checked {
		t.Error("no landing statement had a plan logged, so nothing was checked")
	}
}

// The components list says of each component whether it is, or was, the
// upstream end of a manages relationship (#3739). It must be one index search
// per listed component, never a scan of the relationships per component, with
// a few managing components among the components and thousands of relationships.
func TestQueryCostOfListingComponentsThatMayManage(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "list every component with whether it reports on others",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'comp-' || n, id from generate_series(1, $1::int) n, product where name = 'generic-service'`, items)
			db.Exec(t, `insert into system (name) select 'sys-' || n from generate_series(1, $1::int) n`, items)
			// Every tenth component is a managing component holding a share of the relationships.
			db.Exec(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_system_id, key_id, value, by)
				select c.id, s.name, s.id, k.id, s.name, 'seed'
				from (select id, row_number() over (order by name) rn from component where name like 'comp-%') c
				join (select id, name, row_number() over (order by name) rn from system where name like 'sys-%') s
				  on c.rn % 10 = 0 and s.rn % (greatest($1::int, 10) / 10) = c.rn / 10 % (greatest($1::int, 10) / 10)
				cross join (select id from property_type where name = 'ucc-room-id') k`, items)
			db.Exec(t, `analyze`)
			var managers int
			if err := db.Conn.QueryRow(ctx, `select count(distinct upstream_component_id) from manages_relationship`).Scan(&managers); err != nil {
				t.Fatal(err)
			}
			if managers == 0 {
				t.Fatal("no managing components among the components")
			}
			return func() error {
				got, err := gw.ListComponents(ctx, all)
				if err != nil {
					return err
				}
				n := 0
				for _, c := range got {
					if c.ReportsOnOthers {
						n++
					}
				}
				if len(got) < items || n != managers {
					return fmt.Errorf("%d components listed, %d say they report on others, want at least %d and %d", len(got), n, items, managers)
				}
				return nil
			}
		},
	})
}

// A component's memberships name every system it is in, for a reader who may
// open none of them, one of them, or all (#3869). Whether the reader may open
// each is decided in the one statement, from the reader's own scope, so the
// read costs the same however many systems the fleet holds.
func TestQueryCostOfReadingAComponentsMemberships(t *testing.T) {
	t.Parallel()
	for _, r := range []struct {
		name string
		read func(first string) scope.Set
		open int // how many of the component's systems the reader may open
	}{
		{"none of its systems", func(string) scope.Set { return scope.Set{} }, 0},
		{"one of its systems", func(id string) scope.Set { return scope.Set{IDs: []string{id}} }, 1},
	} {
		querycost.Check(t, querycost.Path{
			Name: "read a component's memberships as a reader who may open " + r.name,
			Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
				ctx, all := context.Background(), scope.Set{All: true}
				gw := db.Gateway(t)
				if err := seed.Run(ctx, gw); err != nil {
					t.Fatal(err)
				}
				db.Exec(t, `insert into component (name, product_id) select 'comp-' || n, id from generate_series(1, $1::int) n, product where name = 'generic-device'`, items)
				db.Exec(t, `insert into system (name, label) select 'sys-' || n, 'System ' || n from generate_series(1, $1::int) n`, items)
				db.Exec(t, `insert into membership_relationship (downstream_system_id, upstream_component_id, is_primary, by)
					select s.id, c.id, s.name = c.name, 'hand' from (select id, substr(name, 6) as name from component where name like 'comp-%') c
					join (select id, substr(name, 5) as name from system where name like 'sys-%') s on s.name = c.name or (c.name = '1' and s.name in ('2', '3'))`)
				db.Exec(t, `analyze`)
				var first string
				if err := db.Conn.QueryRow(ctx, `select id from system where name = 'sys-1'`).Scan(&first); err != nil {
					t.Fatal(err)
				}
				read := r.read(first)
				return func() error {
					got, err := gw.ComponentMemberships(ctx, "comp-1", all, read)
					if err != nil {
						return err
					}
					open := 0
					for _, m := range got {
						if m.SystemUUID != "" {
							open++
						}
						if m.SystemLabel == "" {
							return fmt.Errorf("a membership with no label: %+v", m)
						}
					}
					if len(got) != 3 || open != r.open {
						return fmt.Errorf("%d systems named and %d open, want 3 and %d", len(got), open, r.open)
					}
					return nil
				}
			},
		})
	}
}

// A page of caused alarms names their causes, then reads what each cause the
// reader may open says of itself (#3869): one search by id for each cause on the
// page, however many alarms the fleet holds.
func TestQueryCostOfReadingWhatRootAlarmsSay(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "read what the causes on a page of alarms say",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'comp-' || n, id from generate_series(1, $1::int) n, product where name = 'generic-device'`, items)
			db.Exec(t, `insert into alarm (component_id, severity, message, dedup_key) select id, 'high', name || ' is down', name from component where name like 'comp-%'`)
			db.Exec(t, `analyze`)
			rows, err := db.Conn.Query(ctx, `select id::text from alarm order by dedup_key limit 10`)
			if err != nil {
				t.Fatal(err)
			}
			ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				t.Fatal(err)
			}
			return func() error {
				got, err := gw.RootAlarms(ctx, ids)
				if err != nil {
					return err
				}
				for _, id := range ids {
					if a := got[id]; a.Message == "" || a.RaisedAt.IsZero() {
						return fmt.Errorf("the cause %s says %+v, want its message and when it was raised", id, a)
					}
				}
				return nil
			}
		},
	})
}

// The fleet queue lists the system alarms a service's values hold, from a
// service that manages a large fleet of records but none of these systems
// (#3633). How it relates is read by a probe per type that stops at its first
// row, not a sort of every row it has, so the page costs the same however many
// records the service has.
func TestQueryCostOfListingAlarmsHeldByAServiceOfManyRecords(t *testing.T) {
	t.Parallel()
	const alarms = 5
	r := querycost.Check(t, querycost.Path{
		Name: "list the system alarms a service of many records holds",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'ucc', id from product where name = 'generic-service'`)
			// The service's records are rooms, so the list's own read of the
			// components stays the same size; fifteen to an item, so the
			// default sizes already reach a service of thousands.
			db.Exec(t, `insert into system (name) select 'room-' || n from generate_series(1, $1::int) n`, 15*items)
			db.Exec(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_system_id, key_id, value, by)
				select u.id, s.name, s.id, k.id, s.name, 'seed' from component u, system s, property_type k
				where u.name = 'ucc' and s.name like 'room-%' and k.name = 'ucc-room-id'`)
			db.Exec(t, `insert into system (name) select 'sys-' || n from generate_series(1, $1::int) n`, alarms)
			db.Exec(t, `insert into alarm (owner_kind, system_id, severity, message, dedup_key, upstream_component_ids)
				select 'system', s.id, 'high', 'down', 'down', array[(select id from component where name = 'ucc')] from system s where s.name like 'sys-%'`)
			return func() error {
				got, _, err := gw.ListFleetAlarms(ctx, all, all, storage.AlarmFilter{}, alarms)
				if err != nil {
					return err
				}
				if len(got) != alarms {
					return fmt.Errorf("listed %d alarms, want %d", len(got), alarms)
				}
				for _, a := range got {
					if len(a.Services) != 1 || a.Services[0].Name != "ucc" || a.Services[0].Through != "manages" {
						return fmt.Errorf("alarm %s services = %+v, want ucc through manages", a.ID, a.Services)
					}
				}
				return nil
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {},
	})
	// One statement reads the page, so its calls do not grow with the
	// records; what it reads must not either.
	for sql, large := range r.Large.Costs {
		if !strings.Contains(sql, "upstream_component_ids") {
			continue
		}
		if small := r.Small.Costs[sql]; large.Pages > 2*max(small.Pages, 1) {
			t.Errorf("the alarm read of %d alarms reads %d pages with %d records, %d with %d: it grows with the records",
				alarms, small.Pages, 15*r.Small.Items, large.Pages, 15*r.Large.Items)
		}
	}
}

// The rule sweep checks the services named on system firings and alarms, each
// held by a member's value from a service that manages a large fleet of
// records (#3633). Each check starts from the system's few members, so the
// sweep costs the same however many records the service has, and keeps the
// service, which still manages the members.
func TestQueryCostOfSweepingTheServicesOnSystemFirings(t *testing.T) {
	t.Parallel()
	const systems = 5
	r := querycost.Check(t, querycost.Path{
		Name: "sweep the services on system firings held by members' values",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'ucc', id from product where name = 'generic-service'`)
			db.Exec(t, `insert into system (name) select 'sys-' || n from generate_series(1, $1::int) n`, systems)
			db.Exec(t, `insert into component (name, product_id) select 'bar-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, systems)
			db.Exec(t, `insert into membership_relationship (downstream_system_id, upstream_component_id, by) select s.id, c.id, 'hand' from system s join component c on c.name = 'bar-' || substr(s.name, 5)`)
			db.Exec(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_component_id, key_id, value, by)
				select u.id, c.name, c.id, k.id, c.name, 'seed' from component u, component c, property_type k
				where u.name = 'ucc' and c.name like 'bar-%' and k.name = 'ucc-room-id'`)
			// The service's other records, fifteen to an item.
			db.Exec(t, `insert into system (name) select 'room-' || n from generate_series(1, $1::int) n`, 15*items)
			db.Exec(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_system_id, key_id, value, by)
				select u.id, s.name, s.id, k.id, s.name, 'seed' from component u, system s, property_type k
				where u.name = 'ucc' and s.name like 'room-%' and k.name = 'ucc-room-id'`)
			db.Exec(t, `insert into system_event_rule_firing (rule_id, system_id, identity, upstream_component_ids)
				select (select id from system_event_rule order by id limit 1), s.id, '', array[(select id from component where name = 'ucc')]
				from system s where s.name like 'sys-%'`)
			db.Exec(t, `insert into alarm (owner_kind, system_id, severity, message, dedup_key, upstream_component_ids)
				select 'system', s.id, 'high', 'down', 'down', array[(select id from component where name = 'ucc')] from system s where s.name like 'sys-%'`)
			return func() error { return gw.SweepEventRules(ctx, time.Now()) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var firings, alarms int
			if err := db.Conn.QueryRow(context.Background(), `select
				(select count(*) from system_event_rule_firing where upstream_component_ids <> '{}'),
				(select count(*) from alarm where upstream_component_ids <> '{}')`).Scan(&firings, &alarms); err != nil {
				t.Fatal(err)
			}
			if firings != systems || alarms != systems {
				t.Errorf("after the sweep %d firings and %d alarms name the service, want %d of each", firings, alarms, systems)
			}
		},
	})
	for sql, large := range r.Large.Costs {
		if !strings.Contains(sql, "upstream_component_ids = array(") {
			continue
		}
		if small := r.Small.Costs[sql]; large.Pages > 2*max(small.Pages, 1) {
			t.Errorf("the sweep reads %d pages with %d records, %d with %d: it grows with the records",
				small.Pages, 15*r.Small.Items, large.Pages, 15*r.Large.Items)
		}
	}
}

// The rule sweep checks the services named on system and component firings
// and alarms, from one service that manages thousands of records (#3972). A
// system has a few members, and each check must read only its own system's
// members and their links, however many records the service has and whatever
// Postgres knows about the tables. On tables that were never analyzed, as in
// a database copied from a template, it once joined every member to every
// live link of every component, for each firing: millions of pages a sweep.
func TestQueryCostOfSweepingAServiceOfManyRecordsWithoutStatistics(t *testing.T) {
	t.Parallel()
	sweepOfAServiceOfManyRecords(t, false)
}

// The same sweep with statistics gathered.
func TestQueryCostOfSweepingAServiceOfManyRecordsWithStatistics(t *testing.T) {
	t.Parallel()
	sweepOfAServiceOfManyRecords(t, true)
}

func sweepOfAServiceOfManyRecords(t *testing.T, analyzed bool) {
	const held = 200
	name := "sweep the service on firings when it manages many records, without statistics"
	if analyzed {
		name = "sweep the service on firings when it manages many records, with statistics"
	}
	relationshipTables := `('manages_relationship'::regclass, 'schedules_relationship'::regclass, 'membership_relationship'::regclass, 'slot_fill'::regclass)`
	r := querycost.Check(t, querycost.Path{
		Name: name,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `alter table manages_relationship set (autovacuum_enabled = false)`)
			db.Exec(t, `insert into component (name, product_id) select 'ucc', id from product where name = 'generic-service'`)
			db.Exec(t, `insert into component (name, product_id) select 'other', id from product where name = 'generic-service'`)
			// Every system has three members. The service manages all of them,
			// and another schedules every system.
			n := 15*items + held
			db.Exec(t, `insert into system (name) select 'sys-' || n from generate_series(1, $1::int) n`, n)
			db.Exec(t, `insert into component (name, product_id) select 'bar-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, 3*n)
			db.Exec(t, `insert into membership_relationship (downstream_system_id, upstream_component_id, by)
				select s.id, c.id, 'hand' from system s join component c on (substr(c.name, 5)::int - 1) / 3 = substr(s.name, 5)::int - 1 where s.name like 'sys-%' and c.name like 'bar-%'`)
			db.Exec(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_component_id, key_id, value, by)
				select u.id, c.name, c.id, k.id, c.name, 'seed' from component u, component c, property_type k
				where u.name = 'ucc' and c.name like 'bar-%' and k.name = 'ucc-room-id'`)
			db.Exec(t, `insert into schedules_relationship (upstream_component_id, upstream_instance, downstream_system_id, key_id, value, by)
				select u.id, s.name, s.id, k.id, s.name, 'seed' from component u, system s, property_type k
				where u.name = 'other' and s.name like 'sys-%' and k.name = 'ucc-room-id'`)
			// Only the last systems hold a firing and an alarm naming the service, so
			// a check that scans the links reads them nearly all before it finds one.
			db.Exec(t, `insert into system_event_rule_firing (rule_id, system_id, identity, upstream_component_ids)
				select (select id from system_event_rule order by id limit 1), s.id, '', array[(select id from component where name = 'ucc')]
				from system s where s.name = any(select 'sys-' || g from generate_series($1::int - $2::int + 1, $1::int) g)`, n, held)
			db.Exec(t, `insert into alarm (owner_kind, system_id, severity, message, dedup_key, upstream_component_ids)
				select 'system', s.id, 'high', 'down', 'down', array[(select id from component where name = 'ucc')]
				from system s where s.name = any(select 'sys-' || g from generate_series($1::int - $2::int + 1, $1::int) g)`, n, held)
			db.Exec(t, `insert into component_event_rule_firing (rule_id, component_id, instance, since, upstream_component_ids)
				select (select id from component_event_rule order by id limit 1), c.id, '', now(), array[(select id from component where name = 'ucc')]
				from component c where c.name = any(select 'bar-' || g from generate_series(3 * $1::int - $2::int + 1, 3 * $1::int) g)`, n, held)
			if analyzed {
				db.Exec(t, `analyze`)
			} else {
				// Never analyzed: no statistics. And the planner is made to
				// avoid nested loops, as wrong estimates did in a copied
				// database, so it joins whole tables if the SQL lets it.
				db.Exec(t, `delete from pg_statistic where starelid in `+relationshipTables)
				db.Exec(t, `update pg_class set relpages = greatest(pg_relation_size(oid) / 8192, 1), reltuples = 200000000 where oid in `+relationshipTables)
				db.Exec(t, `do $$ begin execute format('alter database %I set enable_nestloop = off', current_database()); end $$`)
				gw = db.Gateway(t)
			}
			return func() error { return gw.SweepEventRules(ctx, time.Now()) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var firings, alarms, comps int
			if err := db.Conn.QueryRow(context.Background(), `select
				(select count(*) from system_event_rule_firing where upstream_component_ids <> '{}'),
				(select count(*) from alarm where upstream_component_ids <> '{}'),
				(select count(*) from component_event_rule_firing where upstream_component_ids <> '{}')`).Scan(&firings, &alarms, &comps); err != nil {
				t.Fatal(err)
			}
			if firings != held || alarms != held || comps != held {
				t.Errorf("after the sweep %d system firings, %d alarms and %d component firings name the service, want %d of each", firings, alarms, comps, held)
			}
		},
	})
	found := false
	for sql, large := range r.Large.Costs {
		if !strings.Contains(sql, "upstream_component_ids = array(") {
			continue
		}
		found = true
		if small := r.Small.Costs[sql]; large.Pages > 2*max(small.Pages, 1) {
			t.Errorf("the sweep reads %d pages with %d records, %d with %d: it grows with the records",
				small.Pages, 45*r.Small.Items, large.Pages, 45*r.Large.Items)
		}
	}
	if !found {
		t.Error("the sweep's check did not run")
	}
}

// The rule sweep checks the services on many system firings, each held by a
// member's value from a service that manages only those few members (#3633).
// The check is one statement Postgres prices far above what it costs, by the
// firings it reads, and it runs on every sweep, so it must not be compiled
// (JIT) first: that took about 2 s a sweep, for a check of a millisecond.
func TestQueryCostOfSweepingManySystemFiringsWithFewRelationships(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name: "sweep the services on many system firings with few relationships",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'ucc', id from product where name = 'generic-service'`)
			db.Exec(t, `insert into system (name) select 'sys-' || n from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into component (name, product_id) select 'bar-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into membership_relationship (downstream_system_id, upstream_component_id, by) select s.id, c.id, 'hand' from system s join component c on c.name = 'bar-' || substr(s.name, 5)`)
			db.Exec(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_component_id, key_id, value, by)
				select u.id, c.name, c.id, k.id, c.name, 'seed' from component u, component c, property_type k
				where u.name = 'ucc' and c.name like 'bar-%' and k.name = 'ucc-room-id'`)
			db.Exec(t, `insert into system_event_rule_firing (rule_id, system_id, identity, upstream_component_ids)
				select (select id from system_event_rule order by id limit 1), s.id, '', array[(select id from component where name = 'ucc')]
				from system s where s.name like 'sys-%'`)
			db.Exec(t, `insert into alarm (owner_kind, system_id, severity, message, dedup_key, upstream_component_ids)
				select 'system', s.id, 'high', 'down', 'down', array[(select id from component where name = 'ucc')] from system s where s.name like 'sys-%'`)
			return func() error { return gw.SweepEventRules(ctx, time.Now()) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var firings, alarms int
			if err := db.Conn.QueryRow(context.Background(), `select
				(select count(*) from system_event_rule_firing where upstream_component_ids <> '{}'),
				(select count(*) from alarm where upstream_component_ids <> '{}')`).Scan(&firings, &alarms); err != nil {
				t.Fatal(err)
			}
			if firings != items || alarms != items {
				t.Errorf("after the sweep %d firings and %d alarms name the service, want %d of each", firings, alarms, items)
			}
		},
	})
	found := false
	for sql, large := range r.Large.Costs {
		if !strings.Contains(sql, "upstream_component_ids = array(") {
			continue
		}
		found = true
		for _, run := range []struct {
			items int
			c     querycost.Cost
		}{{r.Small.Items, r.Small.Costs[sql]}, {r.Large.Items, large}} {
			if run.c.JIT > 0 {
				t.Errorf("with %d firings the sweep spent %s compiling its check: it must not be compiled", run.items, run.c.JIT)
			}
		}
	}
	if !found {
		t.Error("the sweep's check did not run")
	}
}

// An admin approves a batch of ambiguous matches, and a new platform's batch of
// first matches, in a fleet with as many links already live (#3761, #3889). Each
// item is decided in its own transaction, so its statements run once per item;
// none may read every live link to decide one.
func TestQueryCostOfApprovingABatch(t *testing.T) {
	t.Parallel()
	querycost.Check(t, approveCostPath("approve a batch of ambiguous matches among as many live links", storage.ApprovalAmbiguousMatch))
	querycost.Check(t, approveCostPath("approve a batch of first matches", storage.ApprovalFirstMatch))
}

// approveCostPath approves every item of a kind in a waiting fleet, whose first
// matches are linked already when that is not the kind.
func approveCostPath(name, kind string) querycost.Path {
	own := "each item is decided in its own transaction, so one refused leaves the rest to go through, and each reads only its own record"
	return querycost.Path{
		Name:         name,
		LocksPerItem: "each item takes its own record's lock and row, and the manages lock a person's link takes, in its own transaction",
		PerItem: map[string]string{
			"advisory_xact_lock(hashtextextended(":              own,
			"select pg_advisory_xact_lock":                      own,
			"from service_record where service_id":              own,
			"from service_record s where s.service_id":          own + "; it asks whether the item's target is a system, whose slot the link may fill",
			"with recursive anc":                                own,
			"with live as":                                      own,
			"insert into manages_relationship":                  own,
			"from manages_relationship":                         own,
			"property_type property_type where id":              own,
			"from unmatched_record where upstream_component_id": own,
			"select exists (select $4 from":                     own,
			"select greatest( least((select s.unlinked_from":    own,
			"insert into service_record as s":                   own,
			"from metric_series s cross join lateral":           own,
			"insert into record_value_move":                     own,
			"property_observed o cross join lateral":            own,
			"from property_observed o join service_record r":    own,
			"delete from unmatched_record where":                own,
			"delete from service_record_field":                  own,
			"delete from value_lost":                            own,
			"insert into audit_log":                             own,
			"begin":                                             own,
			"commit":                                            own,
		},
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := waitingFleet(t, db, items, kind != storage.ApprovalFirstMatch)
			sc := storage.ApprovalScopes{RelationshipScopes: storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all, ComponentCommand: all}, LocationRead: all}
			items_, err := gw.ListApprovals(ctx, storage.ApprovalFilter{Kind: kind}, sc)
			if err != nil {
				t.Fatal(err)
			}
			ds := make([]storage.ApprovalDecision, len(items_))
			for i, a := range items_ {
				ds[i] = storage.ApprovalDecision{ID: a.ID, Choice: a.Choices[0].ID}
			}
			return func() error {
				res, err := gw.ApproveApprovals(ctx, "", ds, sc)
				for _, r := range res {
					if err == nil && r.Err != nil {
						err = r.Err
					}
				}
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var proposed, matched int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) filter (where by = 'proposal'), count(*) filter (where by = 'match')
				from manages_relationship where ended_at is null`).Scan(&proposed, &matched); err != nil {
				t.Fatal(err)
			}
			// The batch is what the list showed, and it shows the newest 1,000.
			before := items
			if kind == storage.ApprovalFirstMatch {
				before = 0
			}
			if proposed != min(items, storage.ApprovalsMost) || matched != before {
				t.Errorf("%d approved links and %d from before, want %d and %d", proposed, matched, min(items, storage.ApprovalsMost), before)
			}
		},
	}
}

// waitingFleet is a service with items records of each of two kinds among 3
// times as many components: d-n fits a-n and b-n, so it waits as an
// ambiguous match, and e-n fits c-n alone, so it waits as a first match, or is
// linked already when linked says so (#3761, #3889).
func waitingFleet(t testing.TB, db *querycost.DB, items int, linked bool) *storage.PG {
	ctx := context.Background()
	gw := db.Gateway(t)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	db.Exec(t, `insert into component (name, product_id) values ('ucc', (select id from product where name = 'generic-device'))`)
	db.Exec(t, `insert into component (name, product_id) select p || '-' || n, (select id from product where name = 'generic-device')
			from generate_series(1, $1::int) n, unnest(array['a', 'b', 'c']) p`, items)
	matchingService(t, db, gw, "ucc")
	// a-n and b-n both say X-n, so d-n is ambiguous; c-n alone says Y-n, so e-n links.
	db.Exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, value, provenance, source)
			select now(), 'component', id, (select id from property_type where name = 'serial-number'),
				to_jsonb(case when name like 'c-%' then 'Y-' else 'X-' end || substr(name, 3)), 'observed', 'snmp'
			from component where name ~ '^[abc]-'`)
	db.Exec(t, `insert into unmatched_record (upstream_component_id, key_id, value, heard_count, first_heard_at, last_heard_at)
			select (select id from component where name = 'ucc'), (select id from property_type where name = 'ucc-device-id'), p || '-' || n, 1, now(), now()
			from generate_series(1, $1::int) n, unnest(array['d', 'e']) p`, items)
	db.Exec(t, `insert into service_record (service_id, key_id, value) select upstream_component_id, key_id, value from unmatched_record`)
	db.Exec(t, `insert into service_record_field (service_id, key_id, value, property_type_id, compared, said_value)
			select upstream_component_id, key_id, value, (select id from property_type where name = 'serial-number'), true,
				case when value like 'd-%' then 'X-' else 'Y-' end || substr(value, 3) from unmatched_record`)
	db.Exec(t, `update match_key set refilled = true`)
	if linked {
		db.Exec(t, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_component_id, key_id, value, by)
			select r.service_id, r.value, c.id, r.key_id, r.value, 'match' from service_record r join component c on c.name = 'c-' || substr(r.value, 3)
			where r.value like 'e-%'`)
		db.Exec(t, `delete from unmatched_record where value like 'e-%'`)
	}
	if _, err := gw.MatchRecords(ctx); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"component", "service_record", "manages_relationship", "approval_rejection"} {
		db.Exec(t, `analyze `+table)
	}
	return gw
}

// Someone links a booking service's records to its systems one at a time, on a
// service that schedules many already, half of those ended (#3889). When a new
// link starts is read from the record's own earlier links, so it reads none of the
// service's other ones. It is the same on a table Postgres has no statistics for,
// as it is while links are being made.
func TestQueryCostOfSchedulingASystem(t *testing.T) {
	t.Parallel()
	// The links made, and how many others the service has for each item: enough
	// that reading them all is never the cheap way to find one.
	const made, others = 5, 20
	for name, analyzed := range map[string]bool{"schedule a few systems on a busy booking service": true, "schedule a few systems with no statistics yet": false} {
		r := querycost.Check(t, querycost.Path{
			Name:         name,
			LogEveryPlan: true,
			Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
				ctx := context.Background()
				gw := db.Gateway(t)
				if err := seed.Run(ctx, gw); err != nil {
					t.Fatal(err)
				}
				if !analyzed {
					db.Exec(t, `alter table schedules_relationship set (autovacuum_enabled = false)`)
				}
				db.Exec(t, `insert into component (name, product_id) values ('booking', (select id from product where name = 'generic-device'))`)
				db.Exec(t, `insert into system (name) select 'sys-' || n from generate_series(1, $1::int) n`, others*items+made)
				db.Exec(t, `insert into schedules_relationship (upstream_component_id, upstream_instance, downstream_system_id, key_id, value, by, created_at, ended_at)
					select (select id from component where name = 'booking'), s.name, s.id, (select id from property_type where name = 'ucc-room-id'), s.name, 'hand',
						now() - interval '2 days', case when n % 2 = 0 then now() - interval '1 day' end
					from generate_series(1, $1::int) n join system s on s.name = 'sys-' || n`, others*items)
				// Every record a link names has its row (#3820).
				db.Exec(t, `insert into service_record (service_id, key_id, value, was_linked) select upstream_component_id, key_id, value, true from schedules_relationship`)
				return func() error {
					if !analyzed {
						if _, err := db.Conn.Exec(ctx, `delete from pg_statistic where starelid = 'schedules_relationship'::regclass`); err != nil {
							return err
						}
					}
					for i := range made {
						sys := fmt.Sprintf("sys-%d", others*items+1+i)
						if _, err := gw.CreateRelationship(ctx, "", storage.RelationshipSpec{Type: "schedules", Upstream: "booking", DownstreamKind: "system", Downstream: sys,
							Key: "ucc-room-id", Value: sys}, allRelScopes()); err != nil {
							return err
						}
					}
					return nil
				}
			},
			Verify: func(t testing.TB, db *querycost.DB, items int) {
				var live, ended int
				if err := db.Conn.QueryRow(context.Background(), `select count(*) filter (where ended_at is null), count(*) filter (where ended_at is not null) from schedules_relationship`).Scan(&live, &ended); err != nil {
					t.Fatal(err)
				}
				if ended != others*items/2 || live != others*items/2+made {
					t.Errorf("%d live and %d ended, want %d and %d", live, ended, others*items/2+made, others*items/2)
				}
			},
		})
		found := false
		for sql, large := range r.Large.Costs {
			if !strings.Contains(sql, "s.proposed_since[") {
				continue
			}
			found = true
			small := r.Small.Costs[sql]
			t.Logf("%s: when a link starts read %d rows of %d and %d of %d", name, small.Read, others*r.Small.Items, large.Read, others*r.Large.Items)
			if small.Read < 0 || large.Read < 0 {
				t.Fatal("no plan was logged")
			}
			if large.Read > small.Read {
				t.Errorf("%s: it read %d rows with %d other relationships and %d with %d: it must not grow\n%s", name, small.Read, others*r.Small.Items, large.Read, others*r.Large.Items, large.Plan)
			}
		}
		if !found {
			t.Error("the read of when a link starts did not run")
		}
	}
}

// An admin opens Approvals with a batch of ambiguous matches and as many first
// matches waiting (#3761, #3889). The list is read in a fixed number of statements whatever the
// count: each one reads the whole list at once, bounded at the newest 1,000. What
// the reader is missing on each end is worked out for the whole list too, so it
// is the same for someone whose grants name each component one by one.
func TestQueryCostOfListingApprovals(t *testing.T) {
	t.Parallel()
	every := func(testing.TB, *querycost.DB) scope.Set { return all }
	named := func(where string) func(testing.TB, *querycost.DB) scope.Set {
		return func(t testing.TB, db *querycost.DB) (s scope.Set) {
			if err := db.Conn.QueryRow(context.Background(), `select array_agg(id::text) from component where `+where).Scan(&s.SelfIDs); err != nil {
				t.Fatal(err)
			}
			return s
		}
	}
	newest := func(items int) int { return min(2*items, storage.ApprovalsMost) }
	querycost.Check(t, listApprovalsCostPath("list the approvals waiting", every, newest))
	querycost.Check(t, listApprovalsCostPath("list the approvals waiting for someone with a grant on each component", named(`true`), newest))
	querycost.Check(t, listApprovalsCostPath("list the approvals waiting for someone with rights on every component but the service", named(`name <> 'ucc'`), newest))
	// Someone with rights on one component, and read of the service, is shown the
	// one item that proposes it. It reads the records that wait, many to a page, and
	// looks up no link or rejection of the rest.
	r := querycost.Check(t, listApprovalsCostPath("list the approvals waiting for someone with rights on one component", named(`name = 'c-1'`), func(int) int { return 1 }))
	found := false
	for sql, large := range r.Large.Costs {
		if !strings.Contains(sql, "own_comp") {
			continue
		}
		found = true
		t.Logf("%d pages for %d items, %d for %d", r.Small.Costs[sql].Pages, r.Small.Items, large.Pages, r.Large.Items)
		if most := int64(r.Large.Items) / 2; large.Pages > most {
			t.Errorf("it read %d pages for %d waiting records of each kind, want no lookup for each one (at most %d)", large.Pages, r.Large.Items, most)
		}
	}
	if !found {
		t.Error("the narrowed read did not run")
	}
}

// Every component's page asks what waits on it (#4036), so with a fleet's worth of
// proposals waiting, the read of one codec's two looks up nothing for the others:
// neither their links nor their rejections.
func TestQueryCostOfListingOneComponentsApprovals(t *testing.T) {
	t.Parallel()
	sc := storage.ApprovalScopes{RelationshipScopes: storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, ComponentCommand: all}, LocationRead: all}
	r := querycost.Check(t, querycost.Path{
		Name: "list the approvals pending on one component",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := waitingFleet(t, db, items, false)
			return func() error {
				got, err := gw.ListApprovals(context.Background(), storage.ApprovalFilter{Component: "c-1"}, sc)
				if err == nil && len(got) != 1 {
					err = fmt.Errorf("%d items listed, want 1", len(got))
				}
				return err
			}
		},
	})
	looksUpOnlyThePicked(t, r)
}

// looksUpOnlyThePicked holds a list narrowed to one component or system to the records
// that name it. Neither the read of the services that have one nor the read of the
// records themselves goes through the other pending records, or looks up a link or
// rejection of theirs.
func looksUpOnlyThePicked(t *testing.T, r querycost.Report) {
	t.Helper()
	for what, part := range map[string]string{"services": "select distinct s.service_id", "records": "picked as materialized"} {
		found := false
		for sql, large := range r.Large.Costs {
			if !strings.Contains(sql, part) {
				continue
			}
			found = true
			t.Logf("%s: %d pages for %d items, %d for %d", what, r.Small.Costs[sql].Pages, r.Small.Items, large.Pages, r.Large.Items)
			if most := int64(50); large.Pages > most {
				t.Errorf("%s: it read %d pages with %d pending records of each kind, want only the one component's (at most %d)\n%s", what, large.Pages, r.Large.Items, most, large.Plan)
			}
		}
		if !found {
			t.Errorf("the read of the %s did not run", what)
		}
	}
}

// A system's page asks the same of itself (#4036): every item is a system's, each found
// through a component in it, and the read of one system's looks up nothing for the others.
func TestQueryCostOfListingOneSystemsApprovals(t *testing.T) {
	t.Parallel()
	sc := storage.ApprovalScopes{RelationshipScopes: storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all, ComponentCommand: all}, LocationRead: all}
	r := querycost.Check(t, querycost.Path{
		Name: "list the approvals pending on one system",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := waitingSystems(t, db, items)
			return func() error {
				got, err := gw.ListApprovals(context.Background(), storage.ApprovalFilter{System: "s-1"}, sc)
				if err == nil && len(got) != 1 {
					err = fmt.Errorf("%d items listed, want 1", len(got))
				}
				return err
			}
		},
	})
	looksUpOnlyThePicked(t, r)
}

// listApprovalsCostPath lists what waits in a waiting fleet, for someone who reads
// everything and holds edit and command rights on the components rights says, and
// is shown as many as listed says.
func listApprovalsCostPath(name string, rights func(testing.TB, *querycost.DB) scope.Set, listed func(items int) int) querycost.Path {
	return querycost.Path{
		Name: name,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			// Half of what waits is ambiguous, and half is a first match.
			gw := waitingFleet(t, db, items, false)
			mine := rights(t, db)
			sc := storage.ApprovalScopes{RelationshipScopes: storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: mine, SystemRead: all, ComponentCommand: mine}, LocationRead: all}
			return func() error {
				got, err := gw.ListApprovals(context.Background(), storage.ApprovalFilter{}, sc)
				if err == nil && len(got) != listed(items) {
					err = fmt.Errorf("%d items listed, want %d", len(got), listed(items))
				}
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var several, first int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) filter (where outcome = 'several'), count(*) filter (where first_match) from service_record`).Scan(&several, &first); err != nil {
				t.Fatal(err)
			}
			if several != items || first != items {
				t.Errorf("%d ambiguous matches and %d first matches wait, want %d of each", several, first, items)
			}
		},
	}
}

// Someone opens the Unmatched tab of a service that lists every record twice, so
// each is shared with one other, and one value is on as many records as there are
// pairs (#3889). The records on one thing are read once for all of them, so what
// the tab reads grows in step with the list, not with its square.
func TestQueryCostOfListingUnmatchedRecords(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name: "list a service's unmatched records, each shared with another",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := waitingFleet(t, db, items, false)
			// Each e record is c-n's; a second one for it, and f records all on c-1.
			db.Exec(t, `insert into unmatched_record (upstream_component_id, key_id, value, heard_count, first_heard_at, last_heard_at)
				select (select id from component where name = 'ucc'), (select id from property_type where name = 'ucc-device-id'), p || '-' || n, 1, now(), now()
				from generate_series(1, $1::int) n, unnest(array['f', 'g']) p`, items)
			db.Exec(t, `insert into service_record (service_id, key_id, value) select upstream_component_id, key_id, value from unmatched_record where value ~ '^[fg]-'`)
			db.Exec(t, `insert into service_record_field (service_id, key_id, value, property_type_id, compared, said_value)
				select upstream_component_id, key_id, value, (select id from property_type where name = 'serial-number'), true,
					case when value like 'f-%' then 'Y-1' else 'Y-' || substr(value, 3) end from unmatched_record where value ~ '^[fg]-'`)
			if _, err := gw.MatchRecords(ctx); err != nil {
				t.Fatal(err)
			}
			for _, table := range []string{"unmatched_record", "service_record", "service_record_field"} {
				db.Exec(t, `analyze `+table)
			}
			return func() error {
				us, err := gw.ListUnmatchedRecords(ctx, "ucc", all, all)
				if err != nil {
					return err
				}
				shared := 0
				for _, u := range us {
					if u.Match != nil && u.Match.AlsoOnCount > 0 {
						shared++
					}
				}
				if shared == 0 {
					return fmt.Errorf("none of %d records is shared", len(us))
				}
				return nil
			}
		},
	})
	pages := func(r querycost.Run) (n int64) {
		for _, c := range r.Costs {
			n += c.Pages
		}
		return n
	}
	small, large, grew := pages(r.Small), pages(r.Large), int64(r.Large.Items/max(r.Small.Items, 1))
	t.Logf("%d pages for %d items, %d for %d", small, r.Small.Items, large, r.Large.Items)
	if large > 3*grew*small {
		t.Errorf("the tab read %d pages for %d items and %d for %d, more than in step with the items", small, r.Small.Items, large, r.Large.Items)
	}
}

// waitingSystems is a service with one record for each of items systems, each a first
// match found through the one component in it.
func waitingSystems(t testing.TB, db *querycost.DB, items int) *storage.PG {
	ctx := context.Background()
	gw := waitingFleet(t, db, items, true)
	db.Exec(t, `insert into system (name) select 's-' || n from generate_series(1, $1::int) n`, items)
	db.Exec(t, `insert into membership_relationship (downstream_system_id, upstream_component_id, by)
		select s.id, c.id, 'hand' from system s join component c on c.name = 'c-' || substr(s.name, 3)`)
	db.Exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, value, provenance, source)
		select now(), 'component', id, (select id from property_type where name = 'ucc-room-id'), to_jsonb('R-' || substr(name, 3)), 'observed', 'snmp'
		from component where name like 'c-%'`)
	db.Exec(t, `insert into service_record (service_id, key_id, value)
		select (select id from component where name = 'ucc'), (select id from property_type where name = 'ucc-room-id'), 'R-' || n from generate_series(1, $1::int) n`, items)
	db.Exec(t, `insert into service_record_field (service_id, key_id, value, property_type_id, compared, said_value)
		select service_id, key_id, value, key_id, true, value from service_record where value like 'R-%'`)
	if _, err := gw.MatchRecords(ctx); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"system", "membership_relationship", "property", "match_value", "service_record", "service_record_field"} {
		db.Exec(t, `analyze `+table)
	}
	return gw
}

// A service's systems wait as first matches, each found through a component in
// it (#3889): which component carries each value is one more statement for the
// list, not one for each system.
func TestQueryCostOfListingSystemsWaiting(t *testing.T) {
	t.Parallel()
	sc := storage.ApprovalScopes{RelationshipScopes: storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all, ComponentCommand: all}, LocationRead: all}
	querycost.Check(t, querycost.Path{
		Name: "list the systems waiting for approval",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, gw := context.Background(), waitingSystems(t, db, items)
			return func() error {
				got, err := gw.ListApprovals(ctx, storage.ApprovalFilter{Kind: storage.ApprovalFirstMatch}, sc)
				if err != nil {
					return err
				}
				// The list holds the newest storage.ApprovalsMost, so a larger fleet is cut to that.
				if want := min(items, storage.ApprovalsMost); len(got) != want {
					return fmt.Errorf("%d systems listed, want %d", len(got), want)
				}
				for _, a := range got {
					if len(a.MatchedOn.Components) != 1 {
						return fmt.Errorf("%s matched on %+v, want one component", a.Subject.Name, a.MatchedOn)
					}
				}
				return nil
			}
		},
	})
}

// The fleet view names every location above what its reader sees, even the ones
// they may not open (#3888). The reader here may read half of the systems, each
// in a room of its own, half of the components in no system, each with a module
// inside it that has no location of its own (#4029), and no location at all, so
// every row has its locations to name: one statement reads them, however many
// rows.
func TestQueryCostOfNamingTheLocationsAboveInTheFleetView(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "read the fleet view as a reader who may open no location",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			seedLocationsAbove(t, db, gw, items)
			db.Exec(t, modulesInside)
			db.Exec(t, `analyze`)
			half := func(table, prefix string) scope.Set {
				var set scope.Set
				if err := db.Conn.QueryRow(ctx, `select array_agg(id::text) from `+table+` where name like $1 and right(name, 1) in ('0', '2', '4', '6', '8')`, prefix+`%`).Scan(&set.IDs); err != nil {
					t.Fatal(err)
				}
				return set
			}
			systems, comps := half("system", "sys-"), half("component", "comp-")
			return func() error {
				v, err := gw.FleetProjection(ctx, scope.Set{}, systems, comps)
				if err != nil {
					return err
				}
				if len(v.Systems) != items/2 || len(v.Components) != items {
					return fmt.Errorf("%d systems and %d components, want %d and %d", len(v.Systems), len(v.Components), items/2, items)
				}
				for _, s := range v.Systems {
					if len(s.Above) != 3 || s.Above[0].Name != "top" {
						return fmt.Errorf("system %s sits under %v, want the three locations above it", s.Name, s.Above)
					}
				}
				for _, c := range v.Components {
					if len(c.Above) != 3 {
						return fmt.Errorf("a component sits under %v, want the three locations above it", c.Above)
					}
				}
				return nil
			}
		},
	})
}

// spareFleet is items components in no system, every other one in outage and the rest
// never observed.
func spareFleet(t testing.TB, db *querycost.DB, items int) *storage.PG {
	gw := db.Gateway(t)
	if err := seed.Run(context.Background(), gw); err != nil {
		t.Fatal(err)
	}
	db.Exec(t, `insert into component (name, product_id) select 'spare-' || n, p.id from generate_series(1, $1::int) n, product p where p.name = 'generic-device'`, items)
	db.Exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, value, provenance, source_rule)
		select now(), 'component', id, (select id from property_type where namespace = 'builtin' and name = 'health'), to_jsonb('outage'::text), 'calculated', 'health-rollup'
		from component where name ~ '^spare-.*[02468]$'`)
	db.Exec(t, `analyze`)
	return gw
}

// Explore polls the fleet view all day and shows nothing of a component in no system
// (#4036), so for a reader of everything, thousands of spares add no row to it.
func TestQueryCostOfTheFleetViewAmongSpares(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "read the fleet view in a fleet of components in no system",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := spareFleet(t, db, items)
			return func() error {
				v, err := gw.FleetProjection(context.Background(), all, all, all)
				if err == nil && len(v.Components) != 0 {
					err = fmt.Errorf("it carries %d components in no system, want none", len(v.Components))
				}
				return err
			}
		},
	})
}

// A Relationships tab asks for the health of the few it shows (#4036): what that reads
// does not grow with the fleet they are in.
func TestQueryCostOfTheHealthOfAFewComponents(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name: "read the health of 20 components",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := spareFleet(t, db, items)
			var ids []string
			if err := db.Conn.QueryRow(context.Background(), `select array_agg(id::text) from (select id from component where name like 'spare-%' order by id limit 20) c`).Scan(&ids); err != nil {
				t.Fatal(err)
			}
			return func() error {
				hs, err := gw.ComponentHealths(context.Background(), ids, all)
				if err == nil && len(hs) != 20 {
					err = fmt.Errorf("%d answered, want 20", len(hs))
				}
				return err
			}
		},
	})
	for sql, large := range r.Large.Costs {
		small := r.Small.Costs[sql]
		t.Logf("%d pages among %d components, %d among %d", small.Pages, r.Small.Items, large.Pages, r.Large.Items)
		if large.Pages > 2*small.Pages {
			t.Errorf("it read %d pages among %d components and %d among %d, want no growth with the fleet", small.Pages, r.Small.Items, large.Pages, r.Large.Items)
		}
	}
}

// An outage changes the health of many components at once. Each change is
// written to both records in one statement (#4170), however many there are.
func TestQueryCostOfRecordingTheHealthOfManyComponents(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name:         "record a health change on each of many components",
		LocksPerItem: "a health lock for each component, up to maxHealthLocks, and one for them all past that",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := spareFleet(t, db, items)
			db.Exec(t, unreachableSQL, `spare-%`)
			// spareFleet gives half of them an outage already. It goes, so that every
			// one has a change to write.
			db.Exec(t, `delete from property where component_id in (select id from component where name like 'spare-%')`)
			var ids []string
			if err := db.Conn.QueryRow(context.Background(), `select array_agg(id::text) from component where name like 'spare-%'`).Scan(&ids); err != nil {
				t.Fatal(err)
			}
			return func() error { return gw.ExportRecomputeComponentHealth(context.Background(), ids) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var kept int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from health_transition where value = 'outage'`).Scan(&kept); err != nil {
				t.Fatal(err)
			}
			if kept != items {
				t.Errorf("%d health changes were kept, want %d", kept, items)
			}
		},
	})
}

// Every placed system here has two systems inside it, one inside the other,
// each placed where it is, and the reader may open every system and no
// location: the one statement that lists the systems works out what is above
// them all, however many there are.
func TestQueryCostOfPlacingSystemsInsideOthersInTheFleetView(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "read the fleet view with two systems inside each placed one",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into location (name, label, location_type) select 'top', 'Top', id from location_type where name = 'campus'`)
			db.Exec(t, `insert into location (name, label, location_type, parent_id) select 'b-' || n, 'Building ' || n, t.id, l.id
				from generate_series(1, $1::int) n, location_type t, location l where t.name = 'building' and l.name = 'top'`, items)
			db.Exec(t, `insert into system (name, location_id) select 'outer-' || name, id from location where name like 'b-%'`)
			db.Exec(t, `insert into system (name, location_id) select 'mid-' || name, location_id from system where name like 'outer-%'`)
			db.Exec(t, `insert into system (name, location_id) select 'inner-' || name, location_id from system where name like 'mid-%'`)
			db.Exec(t, `insert into membership_relationship (downstream_system_id, upstream_system_id, by)
				select o.id, i.id, 'hand' from system o join system i on i.name = 'mid-' || o.name or (o.name like 'mid-%' and i.name = 'inner-' || o.name)`)
			db.Exec(t, `analyze`)
			return func() error {
				v, err := gw.FleetProjection(ctx, scope.Set{}, all, scope.Set{})
				if err != nil {
					return err
				}
				if want := 3*items + 1; len(v.Systems) != want { // the platform system too
					return fmt.Errorf("%d systems, want %d", len(v.Systems), want)
				}
				for _, s := range v.Systems {
					if s.Name == storage.PlatformSystemName {
						continue
					}
					if len(s.Above) != 2 || s.Above[0].Name != "top" {
						return fmt.Errorf("system %s sits under %v, want the two locations above it", s.Name, s.Above)
					}
				}
				return nil
			}
		},
	})
}

// seedLocationsAbove lays out items rooms, fifty to a building on one campus, with
// a system and a component in each.
func seedLocationsAbove(t testing.TB, db *querycost.DB, gw *storage.PG, items int) {
	t.Helper()
	if err := seed.Run(context.Background(), gw); err != nil {
		t.Fatal(err)
	}
	db.Exec(t, `insert into location (name, label, location_type) select 'top', 'Top', id from location_type where name = 'campus'`)
	db.Exec(t, `insert into location (name, label, location_type, parent_id) select 'b-' || n, 'Building ' || n, t.id, l.id
		from generate_series(1, greatest($1::int / 50, 1)) n, location_type t, location l where t.name = 'building' and l.name = 'top'`, items)
	db.Exec(t, `insert into location (name, label, location_type, parent_id) select 'r-' || n, 'Room ' || n, t.id, l.id
		from generate_series(1, $1::int) n join location l on l.name = 'b-' || (1 + n % greatest($1::int / 50, 1)), location_type t where t.name = 'room'`, items)
	db.Exec(t, `insert into system (name, location_id) select 'sys-' || name, id from location where name like 'r-%'`)
	db.Exec(t, `insert into component (name, product_id, location_id) select 'comp-' || l.name, p.id, l.id from location l, product p where l.name like 'r-%' and p.name = 'generic-device'`)
}

// modulesInside puts a module with no location of its own in each component.
const modulesInside = `insert into component (name, product_id, parent_id) select 'mod-' || name, product_id, id from component where name like 'comp-r-%'`

// rowsLocated checks that a page of rows, each at a location of its own, got the
// three locations above each, the campus by name alone.
func rowsLocated(ctx context.Context, gw *storage.PG, at []string, read scope.Set, items int) error {
	if len(at) != items {
		return fmt.Errorf("%d rows with a location, want %d", len(at), items)
	}
	paths, err := gw.LocationPaths(ctx, at, read)
	if err != nil {
		return err
	}
	for _, id := range at {
		run := paths[id]
		if len(run) != 3 || run[0].Name != "top" || run[0].ID != "" {
			return fmt.Errorf("location %s sits under %v, want the three locations above it", id, run)
		}
	}
	return nil
}

// locationsAboveCost measures one read of a page of rows and the naming of the
// locations above them (#4029), as a reader who may open one building and
// nothing above it: one walk and one scope check, however many rows.
func locationsAboveCost(t *testing.T, name, more string, at func(ctx context.Context, gw *storage.PG, items int) ([]string, error)) {
	t.Helper()
	querycost.Check(t, querycost.Path{
		Name: name,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			seedLocationsAbove(t, db, gw, items)
			if more != "" {
				db.Exec(t, more)
			}
			db.Exec(t, `analyze`)
			var read scope.Set
			if err := db.Conn.QueryRow(ctx, `select array_agg(id::text) from location where name = 'b-1'`).Scan(&read.IDs); err != nil {
				t.Fatal(err)
			}
			return func() error {
				ids, err := at(ctx, gw, items)
				if err != nil {
					return err
				}
				return rowsLocated(ctx, gw, ids, read, items)
			}
		},
	})
}

// A person given many components, and not the locations they sit at, opens the
// component list, which every page that says where a component is reads. Half of
// them are modules, each at the location of the component it is in.
func TestQueryCostOfNamingTheLocationsAboveComponents(t *testing.T) {
	t.Parallel()
	locationsAboveCost(t, "list components and the locations above them", modulesInside, func(ctx context.Context, gw *storage.PG, items int) ([]string, error) {
		rows, err := gw.ListComponents(ctx, scope.Set{All: true})
		if err != nil {
			return nil, err
		}
		own := map[string]bool{}
		var at, modules []string
		for i := range rows {
			if rows[i].LocationID != nil {
				own[*rows[i].LocationID] = true
			} else if rows[i].ParentID != nil {
				modules = append(modules, rows[i].ID)
			}
		}
		inherited, err := gw.InheritedLocations(ctx, modules)
		if err != nil {
			return nil, err
		}
		for _, id := range inherited {
			if !own[id] {
				return nil, fmt.Errorf("a module sits at %s, where no component is", id)
			}
			at = append(at, id)
		}
		return at, nil
	})
}

// The same person opens Alarms, every row at a location of its own: half are on
// components, and half on systems inside another.
func TestQueryCostOfNamingTheLocationsAboveAlarms(t *testing.T) {
	t.Parallel()
	locationsAboveCost(t, "list alarms and the locations above them",
		`insert into system (name, location_id) select 'inner-' || name, location_id from system where name like 'sys-r-%';
		insert into membership_relationship (downstream_system_id, upstream_system_id, by) select o.id, i.id, 'hand' from system o join system i on i.name = 'inner-' || o.name;
		insert into alarm (component_id, severity, message, dedup_key) select id, 'high', 'down', 'k' from component where name like 'comp-r-%' and right(name, 1) in ('0', '2', '4', '6', '8');
		insert into alarm (owner_kind, system_id, severity, message, dedup_key) select 'system', id, 'high', 'down', 'k' from system where name like 'inner-%' and right(name, 1) in ('1', '3', '5', '7', '9')`,
		func(ctx context.Context, gw *storage.PG, items int) ([]string, error) {
			all := scope.Set{All: true}
			rows, _, err := gw.ListFleetAlarms(ctx, all, all, storage.AlarmFilter{}, items+1)
			var at []string
			for i := range rows {
				if rows[i].LocationID != "" {
					at = append(at, rows[i].LocationID)
				}
			}
			return at, err
		})
}

// Outposts, one in each location.
func TestQueryCostOfNamingTheLocationsAboveOutposts(t *testing.T) {
	t.Parallel()
	locationsAboveCost(t, "list outposts and the locations above them", `
		with u as (insert into users (id, kind) select id, 'machine' from location where name like 'r-%' returning id)
		insert into outpost (user_id, name, location_id) select l.id, 'edge-' || l.name, l.id from location l join u on u.id = l.id`,
		func(ctx context.Context, gw *storage.PG, items int) ([]string, error) {
			rows, err := gw.ListOutposts(ctx, scope.Set{All: true})
			var at []string
			for i := range rows {
				if rows[i].LocationID != nil {
					at = append(at, *rows[i].LocationID)
				}
			}
			return at, err
		})
}

// An admin opens Approvals in a fleet where every record is linked and none
// waits (#3761). The list reads the records that wait, by their partial
// index, so what it reads does not grow with the linked records.
func TestQueryCostOfListingApprovalsAmongLinkedRecords(t *testing.T) {
	t.Parallel()
	sc := storage.ApprovalScopes{RelationshipScopes: storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all, ComponentCommand: all}, LocationRead: all}
	r := querycost.Check(t, querycost.Path{
		Name:         "list the approvals when only linked records exist",
		LogEveryPlan: true,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := waitingFleet(t, db, items, true)
			// Only the linked records stay: the ambiguous ones are let go.
			db.Exec(t, `delete from service_record where outcome = 'several'`)
			db.Exec(t, `analyze service_record`)
			return func() error {
				got, err := gw.ListApprovals(context.Background(), storage.ApprovalFilter{}, sc)
				if err == nil && len(got) != 0 {
					err = fmt.Errorf("%d items listed, want none", len(got))
				}
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var linked int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from service_record where outcome = 'matched'`).Scan(&linked); err != nil {
				t.Fatal(err)
			}
			if linked != items {
				t.Errorf("%d linked records, want %d", linked, items)
			}
		},
	})
	found := false
	for sql, large := range r.Large.Costs {
		if !strings.Contains(sql, "from service_record s") || !strings.Contains(sql, "s.moved") {
			continue
		}
		found = true
		small := r.Small.Costs[sql]
		if large.Read < 0 || small.Read < 0 {
			t.Errorf("no plan was logged for the waiting-services read")
		}
		if large.Read > small.Read {
			t.Errorf("the read of the waiting services read %d rows with %d linked records and %d with %d: it must not grow", small.Read, r.Small.Items, large.Read, r.Large.Items)
		}
	}
	if !found {
		t.Error("the waiting-services read did not run")
	}
}

// One component is read, and a few are listed, beside a service that manages
// and a service that schedules nearly everything (#3983). Whether each reports
// on others is found by its own links, so a component with none costs the same
// however many links the others hold, with statistics or without. Postgres once
// expected a match in the first rows, and read both tables to their end.
func TestQueryCostOfReadingAComponentBesideAServiceOfManyLinks(t *testing.T) {
	t.Parallel()
	for name, analyzed := range map[string]bool{
		"read components beside a service of many links":                     true,
		"read components beside a service of many links, without statistics": false,
	} {
		r := querycost.Check(t, componentsBesideManyLinksPath(name, analyzed))
		found := 0
		for sql, large := range r.Large.Costs {
			if !strings.Contains(sql, "reports_on_others") {
				continue
			}
			found++
			// An index may grow one level deeper for each component read.
			small := r.Small.Costs[sql]
			if large.Pages > small.Pages+2*large.Returned {
				t.Errorf("%s: it read %d pages beside few links and %d beside many: it must not grow\n%s", name, small.Pages, large.Pages, large.Plan)
			}
		}
		if found != 2 {
			t.Errorf("%s: %d component reads ran, want the one read and the list", name, found)
		}
	}
}

func componentsBesideManyLinksPath(name string, analyzed bool) querycost.Path {
	// 100 links beside 10,000 at the default size, and no more at a larger one.
	links := func(items int) int { return min(items*items/4, 10_000) }
	const tables = `('manages_relationship'::regclass, 'schedules_relationship'::regclass)`
	return querycost.Path{
		Name:         name,
		LogEveryPlan: true,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			if !analyzed {
				db.Exec(t, `alter table manages_relationship set (autovacuum_enabled = false)`)
				db.Exec(t, `alter table schedules_relationship set (autovacuum_enabled = false)`)
			}
			db.Exec(t, `insert into component (name, product_id) select n, (select id from product where name = 'generic-service')
				from unnest(array['idle', 'ucc', 'booking', 'once-managed', 'once-scheduled']) n`)
			db.Exec(t, `insert into system (name) select 'sys-' || n from generate_series(1, $1::int) n`, links(items))
			for table, c := range map[string][2]string{"manages_relationship": {"ucc", "once-managed"}, "schedules_relationship": {"booking", "once-scheduled"}} {
				db.Exec(t, `insert into `+table+` (upstream_component_id, upstream_instance, downstream_system_id, key_id, value, by)
					select c.id, s.name, s.id, k.id, s.name, 'hand' from component c, system s, property_type k
					where c.name = $1 and k.name = 'ucc-room-id'`, c[0])
				// One whose only link has ended.
				db.Exec(t, `insert into `+table+` (upstream_component_id, upstream_instance, downstream_system_id, key_id, value, by, ended_at)
					select c.id, 'gone', s.id, k.id, 'gone', 'hand', now() from component c, system s, property_type k
					where c.name = $1 and s.name = 'sys-1' and k.name = 'ucc-room-id'`, c[1])
			}
			return func() error {
				if !analyzed {
					for _, sql := range []string{
						`delete from pg_statistic where starelid in ` + tables,
						`update pg_class set relpages = 0, reltuples = -1 where oid in ` + tables,
					} {
						if _, err := db.Conn.Exec(ctx, sql); err != nil {
							return err
						}
					}
				}
				idle, err := gw.GetComponent(ctx, "idle", all)
				if err != nil {
					return err
				}
				if idle.ReportsOnOthers {
					return fmt.Errorf("idle says it reports on others")
				}
				listed, err := gw.ListComponents(ctx, all)
				if err != nil {
					return err
				}
				got := map[string]bool{}
				for _, c := range listed {
					got[c.Name] = c.ReportsOnOthers
				}
				want := map[string]bool{"idle": false, "ucc": true, "booking": true, "once-managed": true, "once-scheduled": true}
				if !maps.Equal(got, want) {
					return fmt.Errorf("reports on others: %v, want %v", got, want)
				}
				return nil
			}
		},
	}
}

// inboxRows gives one person items delivered inbox entries about one alarm,
// and their fleet-wide read; it returns the person's uuid.
func inboxRows(t testing.TB, db *querycost.DB, items int, status, channel string) string {
	t.Helper()
	db.Exec(t, `insert into component (name, product_id) select 'panel', (select id from product limit 1)`)
	db.Exec(t, unreachableSQL, `panel`)
	var id string
	if err := db.Conn.QueryRow(context.Background(), `insert into users (kind) values ('person') returning id::text`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	db.Exec(t, `insert into person (user_id, username) values ($1::uuid, 'ada')`, id)
	db.Exec(t, `insert into notification (alarm_id, component_id, transition, rule_name, type_name, target_name, subject, text, facts,
			status, channel, recipient_user_id, recipient_name, created_at, next_attempt_at)
		select a.id, a.component_id, 'raised', 'r', 'alarm-raised', 't', 's', 'x',
			jsonb_build_object('RaisedAt', '2026-12-22T14:43:43Z', 'ClearedAt', ''), $1, $2, $3::uuid, 'ada',
			now() - n * interval '1 second', now() - n * interval '1 second'
		from alarm a cross join generate_series(1, $4::int) n`, status, channel, id, items)
	return id
}

// A person opens their inbox, which has grown over the years (#3899).
func TestQueryCostOfReadingAnInbox(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "read a page of a person's inbox",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			id := inboxRows(t, db, items, storage.NotificationSent, storage.DeliveryInbox)
			return func() error {
				box, err := gw.ListInbox(ctx, id, storage.InboxFilter{Limit: 100}, all, all)
				if err == nil && (box.Unread != items || box.Notifications[0].RaisedAt == nil) {
					return fmt.Errorf("inbox = %d unread, first %+v", box.Unread, box.Notifications[0])
				}
				return err
			}
		},
	})
}

// The delivery tick takes the next due message from a long queue (#3899).
func TestQueryCostOfDeliveringTheNextMessage(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "deliver the next due message of a long queue",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			inboxRows(t, db, items, storage.NotificationQueued, storage.DeliveryEmail)
			return func() error {
				_, err := gw.DeliverNext(ctx, func(context.Context, storage.NotificationSend) storage.SendResult {
					return storage.SendResult{OK: true, Status: 250}
				})
				return err
			}
		},
	})
}

// A system's slots are read with each one's guard, names and ids both (#4009).
// The read is one statement, for one system of ten slots in a fleet whose other
// systems declare slots of their own.
func TestQueryCostOfReadingASystemsSlots(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "read a system's ten slots with what each one takes, in a growing fleet",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into system (name) select 'cost-' || n from generate_series(0, $1::int) n`, items)
			db.Exec(t, `insert into system_slot (owner_kind, system_id, name, label)
				select 'system', y.id, 'slot-' || n, 'Slot ' || n from generate_series(1, 10) n, system y where y.name = 'cost-0'`)
			db.Exec(t, `insert into system_slot (owner_kind, system_id, name, label)
				select 'system', y.id, 'other', 'Other' from system y where y.name like 'cost-%' and y.name <> 'cost-0'`)
			db.Exec(t, `insert into system_slot_type (slot_id, component_type_id) select s.id, t.id from system_slot s, component_type t where t.name = 'display' and t.namespace = 'builtin'`)
			db.Exec(t, `insert into system_slot_product (slot_id, product_id) select s.id, p.id from system_slot s, product p where p.name = 'generic-device' and p.namespace = 'builtin'`)
			db.Exec(t, `analyze`)
			return func() error {
				got, err := gw.EffectiveSlots(ctx, "cost-0", all, all)
				if err != nil {
					return err
				}
				if len(got) != 10 || len(got[0].AcceptedTypeIDs) != 1 || len(got[0].PinnedProductIDs) != 1 {
					return fmt.Errorf("%d slots read, want 10, each with its type and product", len(got))
				}
				return nil
			}
		},
	})
}

// An operator of one location reads the simulated components beside an outpost
// that serves many locations (#4076): the devices, who answers for whom, and
// which of them the operator's grants reach.
func TestQueryCostOfListingAnOutpostsSimulatedComponents(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "list an outpost's simulated components for an operator of one location",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge"}, all, all); err != nil {
				t.Fatal(err)
			}
			mine, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: "mine", LocationType: "building"}, all, all)
			if err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id, location_id) select 'panel-' || n, (select id from product limit 1), case when n % 2 = 0 then $2::uuid end from generate_series(1, $1::int) n`, items, mine.ID)
			db.Exec(t, `insert into endpoint (name, transport, component, outpost_id, params)
				select 'tcp', 'tcp', c.id, (select user_id from outpost where name = 'edge'), jsonb_build_object('target', '127.60.' || (row_number() over ()) / 250 || '.' || (row_number() over ()) % 250 || ':80')
				from component c where c.name like 'panel-%'`)
			db.Exec(t, `analyze`)
			reach := scope.Set{LocationIDs: []string{mine.ID}}
			return func() error {
				got, err := gw.OutpostSimDevices(ctx, "edge", reach, reach)
				if err != nil {
					return err
				}
				if len(got) != items/2 {
					return fmt.Errorf("%d devices read, want the %d in the operator's location", len(got), items/2)
				}
				return nil
			}
		},
	})
}

// The simulator asks for what is broken on the services that hold no endpoint,
// each found through the component its own user pushes as (#4076).
func TestQueryCostOfReadingWhatIsBrokenOnPushingServices(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "read what is broken on four pushing services, in a growing fleet",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			if err := gw.EnsureRole(ctx, "", storage.Role{Name: "pusher", Permissions: []string{"telemetry:push"}}); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'panel-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
			names := []string{"push-1", "push-2", "push-3", "push-4"}
			for _, n := range names {
				c, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: n}, all, all, all, all, all)
				if err != nil {
					t.Fatal(err)
				}
				user, err := gw.EnsureMachine(ctx, "", n)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := gw.CreateGrant(ctx, "", user, storage.GrantSpec{Role: "pusher", ScopeKind: "component", ScopeID: c.ID, ScopeOp: scope.OpSelf}, all); err != nil {
					t.Fatal(err)
				}
			}
			db.Exec(t, `insert into sim_impairment (component_id, latency_ms) select id, 40 from component`)
			db.Exec(t, `analyze`)
			return func() error {
				got, err := gw.PusherSimImpairments(ctx, names)
				if err != nil {
					return err
				}
				if len(got) != len(names) {
					return fmt.Errorf("%d services read as broken, want %d", len(got), len(names))
				}
				return nil
			}
		},
	})
}

// A batch of systems with components, all in one location, is checked before
// it is written for whether the caller's rights reach what it makes (#3306).
// The answer is the location's, so it is read once however many rows there are.
func TestQueryCostOfCheckingWhatABatchCreateReaches(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "check a batch create of systems with components, for a caller whose rights are at one location",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			hq, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: "hq", LocationType: "building"}, all, all)
			if err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into system (name, location_id) select 'cost-' || n, (select id from location where name = 'hq') from generate_series(1, $1::int) n`, items)
			db.Exec(t, `analyze`)
			systems := make([]storage.PlannedSystem, items)
			for i := range systems {
				systems[i] = storage.PlannedSystem{System: storage.SystemSpec{Name: fmt.Sprintf("new-%d", i), LocationName: &hq.Name},
					Components: []storage.PlannedComponent{{Slot: "screen"}}}
			}
			sc := storage.NewPlanScopes(func(resource, action string, _ ...string) scope.Set {
				if action == "update" {
					return all
				}
				return scope.Set{LocationIDs: []string{hq.ID}, IDs: []string{hq.ID}}
			})
			return func() error { return gw.CheckPlanReach(ctx, systems, sc) }
		},
	})
}

// The same check over a batch whose every row lands in a location of its own,
// named by its address: the statements follow the rights, not the rows.
func TestQueryCostOfCheckingWhatABatchCreateReachesInManyLocations(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "check a batch create of systems with components, each in a location of its own, for a caller whose rights are at the location above",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			hq, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: "hq", LocationType: "building"}, all, all)
			if err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into secret (name, secret_type, owner_kind, location_id, value)
				select 'hq-comm', st.id, 'location', l.id, '{}'::jsonb from secret_type st, location l where st.name = 'snmp-community' and l.name = 'hq'`)
			snmp := "snmp-generic"
			db.Exec(t, `insert into location (name, location_type, parent_id)
				select 'cost-' || n, l.location_type, l.id from location l, generate_series(1, $1::int) n where l.name = 'hq'`, items)
			db.Exec(t, `analyze`)
			systems := make([]storage.PlannedSystem, items)
			for i := range systems {
				at := fmt.Sprintf("hq.cost-%d", i+1)
				systems[i] = storage.PlannedSystem{System: storage.SystemSpec{Name: fmt.Sprintf("new-%d", i), LocationName: &at},
					Components: []storage.PlannedComponent{{Slot: "screen", Endpoints: []storage.EndpointSpec{{Driver: &snmp,
						Inputs: map[string]string{"host": fmt.Sprintf("10.9.%d.%d", i/250, i%250+1), "community": "hq-comm"}}}}}}
			}
			sc := storage.NewPlanScopes(func(resource, action string, _ ...string) scope.Set {
				if action == "update" {
					return all
				}
				return scope.Set{LocationIDs: []string{hq.ID}, IDs: []string{hq.ID}}
			})
			return func() error { return gw.CheckPlanReach(ctx, systems, sc) }
		},
	})
}

// secretsInManyLocations fills a fleet with locations under hq, each owning one
// admin-sensitive secret, and one component in hq with a secret of its own. It
// returns the gateway, the scope of a grant at hq, and the component's id.
func secretsInManyLocations(t testing.TB, db *querycost.DB, items int) (*storage.PG, scope.Set, string) {
	t.Helper()
	ctx, all := context.Background(), scope.Set{All: true}
	gw := db.Gateway(t)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	hq, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: "hq", LocationType: "building"}, all, all)
	if err != nil {
		t.Fatal(err)
	}
	db.Exec(t, `insert into location (name, location_type, parent_id)
		select 'cost-' || n, l.location_type, l.id from location l, generate_series(1, $1::int) n where l.name = 'hq'`, items)
	db.Exec(t, `insert into component (name, product_id, location_id) select 'display', (select id from product limit 1), id from location where name = 'hq'`)
	db.Exec(t, `insert into secret (name, secret_type, owner_kind, location_id, value, admin_sensitive)
		select 'comm', st.id, 'location', l.id, '{}'::jsonb, true from secret_type st, location l where st.name = 'snmp-community'`)
	db.Exec(t, `insert into secret (name, secret_type, owner_kind, component_id, value, admin_sensitive)
		select 'own', st.id, 'component', c.id, '{}'::jsonb, true from secret_type st, component c where st.name = 'snmp-community' and c.name = 'display'`)
	db.Exec(t, `analyze`)
	var component string
	if err := db.Conn.QueryRow(ctx, `select id from component where name = 'display'`).Scan(&component); err != nil {
		t.Fatal(err)
	}
	return gw, scope.Set{IDs: []string{hq.ID}}, component
}

// The secrets directory leaves out an admin-sensitive secret where the caller is
// not an admin, in the list's own statement (ADR-4501).
func TestQueryCostOfListingSecretsForAnAdminOfOneLocation(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "list the admin-sensitive secrets of many locations for an admin of the location above",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw, at, _ := secretsInManyLocations(t, db, items)
			return func() error {
				got, err := gw.ListSecrets(context.Background(), at, at)
				if err == nil && len(got) != items+1 {
					err = fmt.Errorf("listed %d secrets, want %d", len(got), items+1)
				}
				return err
			}
		},
	})
}

// One component's effective secrets among the secrets of many other locations.
func TestQueryCostOfResolvingAComponentsSecretsForAnAdminOfOneLocation(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "resolve one component's secrets among those of many locations, for an admin of the location above",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw, at, component := secretsInManyLocations(t, db, items)
			return func() error {
				got, err := gw.ResolveSecrets(context.Background(), component, scope.Set{All: true}, at)
				if err == nil && len(got) != 1 {
					err = fmt.Errorf("resolved %d secrets, want the location's alone", len(got))
				}
				return err
			}
		},
	})
}

// A power command names one port of a switch: the issue checks it against the
// port table's rows that have a PoE setting (#4177), in one statement however
// many ports the switch has.
func TestQueryCostOfIssuingACommandOnOnePortOfALargeSwitch(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "issue a command on one port of a large switch",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			_, hash, prefix, err := auth.NewBearerToken()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
				t.Fatal(err)
			}
			var actor string
			if err := db.Conn.QueryRow(ctx, `select user_id from person where username = 'root'`).Scan(&actor); err != nil {
				t.Fatal(err)
			}
			if _, err := gw.CreatePropertyType(ctx, "", storage.PropertyTypeSpec{Name: "rig-port-state", DataType: "string",
				Validation: []byte(`{"enum": ["on", "off"]}`)}); err != nil {
				t.Fatal(err)
			}
			if _, err := gw.CreateCommandType(ctx, "", storage.CommandTypeSpec{Name: "rig-set-port", TargetPropertyType: "rig-port-state",
				ParamsSchema:  []byte(`{"type":"object","required":["port","state"],"properties":{"port":{"type":"string"},"state":{"enum":["on","off"]}}}`),
				InstanceParam: "port", ValueParam: "state", SettleWindowSeconds: 60}); err != nil {
				t.Fatal(err)
			}
			if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "rig-ports", Label: "rig-ports", Version: "1.0.0", Spec: []byte(`{"version": 1, "transport": "snmp",
				"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "community", "kind": "secret", "secret_type": "snmp-community", "required": true}],
				"polls": [{"name": "ports", "schedule": {"every": "30s"}, "row": "port", "request": {"walk": {"columns": ["1.3.6.1.4.1.9.1.2"]}},
					"emits": [{"name": "rig-port-state", "extract": {"oid": "1.3.6.1.4.1.9.1.2"}}]}]}`)}); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'switch', (select id from product limit 1)`)
			db.Exec(t, `insert into endpoint (name, transport, component, driver_id, params)
				select 'snmp', 'snmp', c.id, (select id from driver where name = 'rig-ports'), '{"target": "10.0.0.1:161"}' from component c where c.name = 'switch'`)
			db.Exec(t, `insert into table_read (endpoint_id, function_name, read_at) select id, 'ports', now() from endpoint`)
			db.Exec(t, `insert into table_instance (endpoint_id, function_name, instance, last_observed_at)
				select e.id, 'ports', 'ge' || n, now() from endpoint e, generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into property (owner_kind, component_id, property_type_id, instance, value, provenance, source)
				select 'component', c.id, (select id from property_type where name = 'rig-port-state'), 'ge' || n, '"on"', 'observed', 'snmp'
				from component c, generate_series(1, $1::int) n where c.name = 'switch'`, items)
			db.Exec(t, `analyze`)
			return func() error {
				_, err := gw.IssueCommand(ctx, actor, "component", "switch", "rig-set-port", "", nil, json.RawMessage(`{"port":"ge1","state":"off"}`))
				return err
			}
		},
	})
}

// Naming an outpost asks whether it serves a place the caller can read
// (ADR-4190). The check is one statement, however many places the fleet has and
// however many of them bind the outpost or pin to it.
func TestQueryCostOfChoosingAnOutpost(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "name an outpost for an endpoint, for a caller whose rights are at one location, in a growing fleet",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"edge-1", "edge-2"} {
				if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: name}, all, all); err != nil {
					t.Fatal(err)
				}
			}
			hq, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: "hq", LocationType: "building"}, all, all)
			if err != nil {
				t.Fatal(err)
			}
			panel, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "panel", LocationName: &hq.Name}, all, all, all, all, all)
			if err != nil {
				t.Fatal(err)
			}
			ep, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Component: &panel.ID, Transport: "icmp", Params: []byte(`{"target":"10.30.0.5"}`)}, all)
			if err != nil {
				t.Fatal(err)
			}
			// The rest of the fleet: a location each, bound to the outpost asked
			// for, with a component in it whose endpoint is pinned to it.
			db.Exec(t, `insert into location (name, location_type) select 'cost-' || n, l.location_type from location l, generate_series(1, $1::int) n where l.name = 'hq'`, items)
			db.Exec(t, `insert into component (name, product_id, location_id) select 'cost-' || l.name, (select id from product limit 1), l.id from location l where l.name like 'cost-%'`)
			db.Exec(t, `insert into outpost_binding (owner_kind, location_id, outpost_id) select 'location', l.id, o.user_id from location l, outpost o where l.name like 'cost-%' and o.name = 'edge-2'`)
			db.Exec(t, `insert into endpoint (name, component, transport, params, outpost_id) select 'icmp', c.id, 'icmp', '{"target":"10.40.0.1"}', o.user_id from component c, outpost o where c.name like 'cost-%' and o.name = 'edge-2'`)
			db.Exec(t, `analyze`)
			at := scope.Set{LocationIDs: []string{hq.ID}}
			may := storage.OutpostChoice{Locations: scope.Set{IDs: []string{hq.ID}}, Components: at}
			name := "edge-2"
			return func() error {
				_, err := gw.UpdateEndpoint(ctx, "", ep.ID, storage.EndpointPatch{Outpost: &name, Choice: may}, all, all)
				if !errors.Is(err, storage.ErrOutpostNotFound) {
					return fmt.Errorf("an outpost that serves only other places = %v, want ErrOutpostNotFound", err)
				}
				return nil
			}
		},
	})
}

// Many components stop answering at once, and one round of the evaluator opens
// an alarm on each, with the event that opened it (#4196).
func TestQueryCostOfOpeningAnAlarmOnEachOfManyComponents(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name:  "open an alarm, with its event, on each of many components",
		Items: 200, // one round: the evaluator writes more in rounds of this size
		PerItem: map[string]string{
			`select coalesce((select value #>>`: "the check for a planned reboot, read for each component that stops answering (#3462)",
			`FROM ONLY "public"."event"`:        "the key that holds each alarm to its event, checked by id at the commit",
		},
		LocksPerItem: "the evaluator holds each series it judges, and the health of each component it moves, until its round commits",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'codec-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
			if _, err := gw.CreateEventRule(ctx, "", storage.EventRuleSpec{Name: "goes-dark", SampleKey: "endpoint-reachable", Fire: criteria("eq", "down"),
				Severity: "high", FireEventType: "rule-fired"}, scope.Set{All: true}); err != nil {
				t.Fatal(err)
			}
			if err := storage.ExportBindEveryProduct(ctx, gw, "goes-dark"); err != nil {
				t.Fatal(err)
			}
			ev, err := gw.Evaluator("production")
			if err != nil {
				t.Fatal(err)
			}
			rows, err := db.Conn.Query(ctx, `select id::text from component where name like 'codec-%'`)
			if err != nil {
				t.Fatal(err)
			}
			ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				t.Fatal(err)
			}
			b := storage.IngestBatch{BatchID: "dark", Writer: storage.OutpostWriter("", "")}
			for _, id := range ids {
				b.Groups = append(b.Groups, storage.IngestGroup{TaskID: "t-" + id, Writer: storage.OutpostWriter(id, "tcp"),
					Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: id, Key: "endpoint-reachable", Instance: "tcp", Value: "down", TS: time.Now()}}})
			}
			if res, err := ev.Land(ctx, b); err != nil || !res.Landed || len(res.Refused) != 0 {
				t.Fatalf("land: %+v, %v", res, err)
			}
			return func() error { _, err := ev.CalcTick(ctx); return err }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var n int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from alarm a join event e on e.id = a.opening_event_id and e.alarm_id = a.id`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n < items {
				t.Errorf("%d alarms name their event, want %d", n, items)
			}
		},
	})
}

// A severity is turned on for a rule that already fired, on a component with a
// long history of the rule's events. The firing is from before firings kept
// their event, so it is looked up (#4196): by its time, whatever the history.
func TestQueryCostOfFindingTheEventOfALateAlarm(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "find the event a rule fired with, in a long history of its events",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'codec', (select id from product limit 1)`)
			clear := criteria("eq", "up")
			if _, err := gw.CreateEventRule(ctx, "", storage.EventRuleSpec{Name: "goes-dark", SampleKey: "endpoint-reachable", Fire: criteria("eq", "down"),
				Clear: &clear, FireEventType: "rule-fired"}, scope.Set{All: true}); err != nil {
				t.Fatal(err)
			}
			if err := storage.ExportBindRule(ctx, gw, "goes-dark", storage.EventRuleBindingSpec{Component: "codec"}); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into event (ts, owner_kind, component_id, event_type_id, instance, origin, message, provenance, source, source_rule, derived_by_rule_id)
				select now() - n * interval '1 minute', 'component', c.id, r.fire_event_type_id, 'tcp', 'derived', 'down', 'observed', 'rule', r.name, r.id
				from component c, component_event_rule r, generate_series(0, $1::int) n where c.name = 'codec' and r.name = 'goes-dark'`, items)
			db.Exec(t, `insert into component_event_rule_firing (rule_id, component_id, instance, since)
				select derived_by_rule_id, component_id, instance, max(ts) from event group by 1, 2, 3`)
			severity := "high"
			return func() error {
				_, err := gw.UpdateEventRule(ctx, "", "goes-dark", storage.EventRulePatch{Severity: &severity}, scope.Set{All: true})
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var newest bool
			if err := db.Conn.QueryRow(context.Background(), `select a.opening_event_id = (select id from event order by ts desc limit 1) from alarm a`).Scan(&newest); err != nil {
				t.Fatal(err)
			}
			if !newest {
				t.Error("the alarm does not name the event its rule fired with")
			}
		},
	})
}

// The capacity page reads the systems of each standard and the catalog's
// structure on every load (#3619): neither read may grow per system.
func TestQueryCostOfReadingTheCapacityCatalog(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "read the capacity catalog and the systems of each standard",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			std, err := gw.CreateStandard(ctx, "", storage.Standard{Name: "counted-room", Label: "Counted room"})
			if err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into system (name, standard_id) select 'room-' || n, $2::uuid from generate_series(1, $1::int) n`, items, std.ID)
			return func() error {
				if _, err := gw.CapacityInputs(ctx); err != nil {
					return err
				}
				_, err := gw.CatalogStructure(ctx)
				return err
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			in, err := db.Gateway(t).CapacityInputs(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if got := in.SystemsByStandard["counted-room"]; got != items {
				t.Errorf("counted-room systems = %d, want %d", got, items)
			}
		},
	})
}

// steadyCalcRules seeds components that each report a temperature, with a calc
// rule over it and one that reads that rule's output, both worked out.
func steadyCalcRules(t testing.TB, db *querycost.DB, items int) *storage.PG {
	t.Helper()
	ctx := context.Background()
	all := scope.Set{All: true}
	gw := db.Gateway(t)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	db.Exec(t, `insert into component (name, product_id) select 'codec-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
	for _, r := range []struct{ name, in, out string }{{"first", "room-temperature", "warmest"}, {"next", "warmest", "warmest-again"}} {
		if _, err := gw.CreateMetricType(ctx, "", storage.MetricTypeSpec{Name: r.out, DataType: "float"}); err != nil {
			t.Fatal(err)
		}
		if _, err := gw.CreateCalcRule(ctx, "", storage.CalcRuleSpec{ComponentRead: all, Name: r.name, OwnerKind: rules.OwnerComponent,
			Inputs: []rules.CalcInput{{Alias: "x", Key: r.in}}, Reduce: rules.CalcReduce{Expr: "max(x)"}, OutputKey: r.out}, all); err != nil {
			t.Fatal(err)
		}
		if err := gw.BindCalcRuleEverywhere(ctx, rules.OwnerComponent, r.name); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := db.Conn.Query(ctx, `select id::text from component where name like 'codec-%'`)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	ms := make([]storage.MetricSampleWrite, 0, len(ids))
	for _, id := range ids {
		ms = append(ms, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: id, Key: "room-temperature", Value: 20, Source: "test", TS: time.Now()})
	}
	if err := gw.InsertMetricSamples(ctx, storage.PushWriter(), ms); err != nil {
		t.Fatal(err)
	}
	return gw
}

// Every component's steady calculated values are worked out again, the second
// from the first: the round each rule makes about every 25 minutes (#4268).
func TestQueryCostOfWorkingOutSteadyCalculatedValues(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name:  "work out a steady value, and one read from it, on each of many components",
		Items: 200, // one round: the evaluator serves more in rounds of this size
		PerItem: map[string]string{
			`insert into component_calc_rule_pending`:     "each due mark is its own statement, so it holds no other mark while it waits on one being served (markCalcWindowsDue); a pass makes at most 500",
			`select exists (select $1 from metric_series`: "whether a steady metric's newest row is under 12 hours old, read for each value that did not move (metricOutputFresh)",
		},
		LocksPerItem: "a round holds the state of each component it works out until it commits",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := steadyCalcRules(t, db, items)
			// The first rule's answer marks the second, so until none is marked.
			for {
				ev, err := gw.Evaluator("production")
				if err != nil {
					t.Fatal(err)
				}
				d, err := ev.CalcTick(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if d.Served == 0 {
					break
				}
			}
			db.Exec(t, `update component_calc_rule_state set computed_at = now() - interval '30 minutes', window_due_at = now() - interval '1 minute'`)
			// A new evaluator remembers no inputs, so it passes none over.
			ev, err := gw.Evaluator("production")
			if err != nil {
				t.Fatal(err)
			}
			// A pass stops at its time budget, so a slow machine needs more than one.
			return func() error {
				for {
					d, err := ev.CalcTick(ctx)
					if err != nil || d.Served == 0 {
						return err
					}
				}
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var n int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from component_calc_rule_state where value = '20' and computed_at > now() - interval '5 minutes'`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != 2*items {
				t.Errorf("%d values worked out again, want %d", n, 2*items)
			}
		},
	})
}

// One component's metrics are read, with where each calculated one stands
// (#4268), however many other components the rules run on.
func TestQueryCostOfReadingAComponentsCalculatedValues(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name:  "read one component's calculated values in a fleet of many",
		Items: 1000,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := steadyCalcRules(t, db, items)
			for range 4 {
				if _, err := gw.DrainCalcPending(ctx, 2*items); err != nil {
					t.Fatal(err)
				}
			}
			var id string
			if err := db.Conn.QueryRow(ctx, `select id::text from component where name = 'codec-1'`).Scan(&id); err != nil {
				t.Fatal(err)
			}
			return func() error {
				ms, err := gw.EffectiveMetrics(ctx, "component", id, scope.Set{All: true})
				if err != nil {
					return err
				}
				n := 0
				for _, m := range ms {
					if m.Calc.At != nil && m.Calc.Problem == "" {
						n++
					}
				}
				if n != 2 {
					return fmt.Errorf("%d values say when they were worked out, want 2", n)
				}
				return nil
			}
		},
	})
}

// twoRecordsEach is items components, or systems, that two records of one
// service are each about. Both records have said twenty states and counts, and
// the second is the newest. bind gives them their rules before the last ones land.
func twoRecordsEach(t testing.TB, db *querycost.DB, kind string, items int, bind func(*storage.PG)) (*storage.PG, []string) {
	t.Helper()
	ctx := context.Background()
	gw := db.Gateway(t)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	db.Exec(t, `insert into component (name, product_id) values ('ucc', (select id from product where name = 'generic-service'))`)
	if kind == rules.OwnerComponent {
		db.Exec(t, `insert into component (name, product_id) select 'thing-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
	} else {
		db.Exec(t, `insert into system (name) select 'thing-' || n from generate_series(1, $1::int) n`, items)
	}
	db.Exec(t, `insert into manages_relationship (upstream_component_id, key_id, value, upstream_instance, downstream_`+kind+`_id, by, created_at)
		select u.id, (select id from property_type where name = 'ucc-room-id'), x.name || '-' || r, x.name || '-' || r, x.id, 'seed', now() - interval '1 day'
		from `+kind+` x cross join (select id from component where name = 'ucc') u cross join generate_series(1, 2) r where x.name like 'thing-%'`)
	var service string
	if err := db.Conn.QueryRow(ctx, `select id::text from component where name = 'ucc'`).Scan(&service); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Add(-time.Minute)
	land := func(round int) {
		keys := make([]storage.IdentityKey, 0, 2*items)
		for n := range items {
			for r := range 2 {
				keys = append(keys, storage.IdentityKey{Key: "ucc-room-id", Value: fmt.Sprintf("thing-%d-%d", n+1, r+1)})
			}
		}
		res, err := gw.ResolveRecordOwners(ctx, map[string][]storage.IdentityKey{service: keys})
		if err != nil {
			t.Fatal(err)
		}
		f := &storage.FannedRows{Writer: storage.FanoutWriter(service)}
		for i, k := range keys {
			o, ref := res[service].Owners[k], recordOf(res[service], k)
			ts := at.Add(time.Duration(2*round+i%2) * time.Second)
			f.Relationships = append(f.Relationships, o.RelationshipID)
			f.Metrics = append(f.Metrics, storage.MetricSampleWrite{OwnerKind: o.Kind, OwnerID: o.ID, Key: "participant-count", Value: float64(round), TS: ts, Source: "ucc/push", Record: ref})
			f.Properties = append(f.Properties, storage.PropertySampleWrite{OwnerKind: o.Kind, OwnerID: o.ID, Key: "call-state", Value: fmt.Sprintf("s%d", round), TS: ts, Source: "ucc/push", Record: ref})
		}
		if _, err := gw.LandBatch(ctx, storage.IngestBatch{BatchID: fmt.Sprintf("two-records-%d", round), Writer: storage.PushWriter(), Fanned: f, PushedBy: service}); err != nil {
			t.Fatal(err)
		}
	}
	for round := range 19 {
		land(round)
	}
	bind(gw)
	land(19)
	db.Exec(t, `analyze`)
	rows, err := db.Conn.Query(ctx, `select id::text from `+kind+` where name like 'thing-%' order by id`)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return gw, ids
}

// Calculated values are worked out from what a service's records say: one from
// a property and one from a metric, on each component. Each read asks whether
// the link a value came through still stands (#4369).
func TestQueryCostOfWorkingOutValuesFromRecords(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name:         "work out two values from a service's records on each of many components",
		Items:        200, // one round: the evaluator serves more in rounds of this size
		LogEveryPlan: true,
		LocksPerItem: "a round holds the state of each component it works out until it commits",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			all := scope.Set{All: true}
			gw, _ := twoRecordsEach(t, db, rules.OwnerComponent, items, func(gw *storage.PG) {
				for _, r := range []struct{ name, in, reduce string }{{"in-call", "call-state", `any(x, # == "s19") ? 1.0 : 0.0`}, {"most", "participant-count", "max(x)"}} {
					if _, err := gw.CreateMetricType(ctx, "", storage.MetricTypeSpec{Name: r.name, DataType: "float"}); err != nil {
						t.Fatal(err)
					}
					if _, err := gw.CreateCalcRule(ctx, "", storage.CalcRuleSpec{ComponentRead: all, Name: r.name, OwnerKind: rules.OwnerComponent,
						Inputs: []rules.CalcInput{{Alias: "x", Key: r.in}}, Reduce: rules.CalcReduce{Expr: r.reduce}, OutputKey: r.name}, all); err != nil {
						t.Fatal(err)
					}
					if err := gw.BindCalcRuleEverywhere(ctx, rules.OwnerComponent, r.name); err != nil {
						t.Fatal(err)
					}
				}
			})
			ev, err := gw.Evaluator("production")
			if err != nil {
				t.Fatal(err)
			}
			// A pass stops at its time budget, so a slow machine needs more than one.
			return func() error {
				for {
					d, err := ev.CalcTick(ctx)
					if err != nil || d.Served == 0 {
						return err
					}
				}
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var n int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from component_calc_rule_state where value in ('1', '19')`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != 2*items {
				t.Errorf("%d values worked out, want %d", n, 2*items)
			}
		},
	})
}

// Once the links end, each component lost what the rules read. What each has left is
// read for a round in one statement an input, however many lost one (#4369). A value
// that is over has the rules look again behind the round, so many owners at a time
// (lookAgain). That is not counted here: how much of it falls among the rounds is
// down to how fast the machine is.
func TestQueryCostOfWorkingOutValuesBehindEndedLinks(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name:         "work out two values on each of many components whose links ended",
		Items:        200,
		LogEveryPlan: true,
		LocksPerItem: "a round holds the state of each component it works out until it commits",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			all := scope.Set{All: true}
			gw, _ := twoRecordsEach(t, db, rules.OwnerComponent, items, func(gw *storage.PG) {
				for _, r := range []struct{ name, in, reduce string }{{"in-call", "call-state", `any(x, # == "s19") ? 1.0 : 0.0`}, {"most", "participant-count", "max(x)"}} {
					if _, err := gw.CreateMetricType(ctx, "", storage.MetricTypeSpec{Name: r.name, DataType: "float"}); err != nil {
						t.Fatal(err)
					}
					if _, err := gw.CreateCalcRule(ctx, "", storage.CalcRuleSpec{ComponentRead: all, Name: r.name, OwnerKind: rules.OwnerComponent,
						Inputs: []rules.CalcInput{{Alias: "x", Key: r.in}}, Reduce: rules.CalcReduce{Expr: r.reduce}, OutputKey: r.name}, all); err != nil {
						t.Fatal(err)
					}
					if err := gw.BindCalcRuleEverywhere(ctx, rules.OwnerComponent, r.name); err != nil {
						t.Fatal(err)
					}
				}
			})
			ev, err := gw.Evaluator("production")
			if err != nil {
				t.Fatal(err)
			}
			tick := func() error {
				for {
					d, err := ev.CalcTick(ctx)
					if err != nil || d.Served == 0 {
						return err
					}
				}
			}
			if err := tick(); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into value_lost (component_id, metric_type_id, property_type_id, said_at, lost_at)
				select c.id, m.id, p.id, now(), now() from component c cross join (values ('participant-count', null), (null, 'call-state')) k (m, p)
				left join metric_type m on m.name = k.m left join property_type p on p.name = k.p
				where exists (select 1 from manages_relationship r where r.downstream_component_id = c.id)`)
			db.Exec(t, `update manages_relationship set ended_at = now()`)
			db.Exec(t, `insert into component_calc_rule_pending (rule_id, component_id, eval_key) select rule_id, component_id, '' from component_calc_rule_state on conflict do nothing`)
			db.Exec(t, `analyze`)
			storage.ExportHoldRecordValues(gw)
			return tick
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var n int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from component_calc_rule_state where value is null`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != 2*items {
				t.Errorf("%d values are over, want %d", n, 2*items)
			}
		},
	})
}

// A system rule reads a property and a metric that a service's records say of
// each system, and asks whether the link each came through still stands (#4369).
func TestQueryCostOfEvaluatingSystemRulesOnRecords(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name:         "evaluate a system rule on what a service's records say of each of many systems",
		Items:        500,
		LogEveryPlan: true,
		LocksPerItem: "an evaluation holds the lock of each system it evaluates until it commits",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			all := scope.Set{All: true}
			gw, ids := twoRecordsEach(t, db, rules.OwnerSystem, items, func(gw *storage.PG) {
				if _, err := gw.CreateSystemEventRule(ctx, "", storage.SystemEventRuleSpec{Name: "busy", FireCriteria: ptrStr(`system["call-state"] == "none" && system["participant-count"] > 50`),
					Severity: ptrStr("warning"), FireEventType: ptrStr("rule-fired"), BindPlatform: true,
					ComponentRead: all, SystemRead: all, SystemUpdate: all, VariableRead: all}, all); err != nil {
					t.Fatal(err)
				}
			})
			return func() error { return gw.ExportEvaluateSystemBatch(ctx, ids, time.Now()) }
		},
	})
}

// A record left a long history behind on a system when its link ended, and
// nothing else says what it did (#4369). Each evaluation looks past all of it,
// and must check no link for a row of it.
func TestQueryCostOfASystemRuleBehindAnEndedLink(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name:         "evaluate a system rule on a system whose only record left a long history",
		Items:        2000,
		LogEveryPlan: true,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			all := scope.Set{All: true}
			gw, ids := twoRecordsEach(t, db, rules.OwnerSystem, 1, func(gw *storage.PG) {
				if _, err := gw.CreateSystemEventRule(ctx, "", storage.SystemEventRuleSpec{Name: "busy", FireCriteria: ptrStr(`system["call-state"] == "none"`),
					Severity: ptrStr("warning"), FireEventType: ptrStr("rule-fired"), BindPlatform: true,
					ComponentRead: all, SystemRead: all, SystemUpdate: all, VariableRead: all}, all); err != nil {
					t.Fatal(err)
				}
			})
			db.Exec(t, `insert into property (ts, owner_kind, system_id, record_id, property_type_id, instance, value, provenance, source, upstream_component_id)
				select p.ts - n * interval '1 minute', p.owner_kind, p.system_id, p.record_id, p.property_type_id, p.instance, to_jsonb('old-' || n), p.provenance, p.source, p.upstream_component_id
				from (select * from property where system_id = $2::uuid and value = '"s19"' order by ts desc limit 1) p, generate_series(1, $1::int) n`, items, ids[0])
			db.Exec(t, `update manages_relationship set ended_at = now()`)
			db.Exec(t, `analyze`)
			return func() error { return gw.ExportEvaluateSystemBatch(ctx, ids, time.Now()) }
		},
	})
	for _, c := range r.Large.Costs {
		if strings.Contains(c.SQL, "property_type_in_effect()") && strings.Contains(c.SQL, "n.upstream_component_id") {
			t.Logf("reads %d rows at %d of history and %d at %d\n%s", r.Small.Costs[c.SQL].Read, r.Small.Items, c.Read, r.Large.Items, c.Plan)
		}
	}
}

// Many inner systems raise an alarm in one tick, each inside a system at another
// location, and a rule tells a person at each location (#4442). One with a
// location of its own goes by that, one with none by the outer system's
// (ADR-4464). Who is told is worked out for all of them at once.
func TestQueryCostOfTellingPeopleAboutNestedSystems(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "tell people about alarms on systems inside systems",
		// Each alarm's snooze lock, up to maxSnoozeLocks of them.
		LocksPerItem: "one snooze lock for each alarm, up to a fixed number, then one for all",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			all := scope.Set{All: true}
			ids := map[string]string{}
			for _, name := range []string{"campus-1", "campus-2"} {
				l, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: name, LocationType: "campus"}, all, all)
				if err != nil {
					t.Fatal(err)
				}
				ids[name] = l.ID
			}
			// A room for each system, ten to a building.
			for campus, c := range map[string]string{"campus-1": "outer", "campus-2": "inner"} {
				db.Exec(t, `insert into location (name, location_type, parent_id) select $1::text || '-building-' || n, (select id from location_type where name = 'building'), $2::uuid
					from generate_series(0, $3::int / 10) n`, c, ids[campus], items)
				db.Exec(t, `insert into location (name, location_type, parent_id) select $1::text || '-room-' || n, (select id from location_type where name = 'room'), b.id
					from generate_series(1, $2::int) n join location b on b.name = $1 || '-building-' || n / 10`, c, items)
			}
			db.Exec(t, `insert into system (name, location_id) select 'outer-' || n, l.id from generate_series(1, $1::int) n join location l on l.name = 'outer-room-' || n`, items)
			db.Exec(t, `insert into system (name, location_id) select 'inner-' || n, l.id from generate_series(1, $1::int) n
				join location l on l.name = 'inner-room-' || n`, items)
			db.Exec(t, `insert into membership_relationship (downstream_system_id, upstream_system_id, by)
				select o.id, i.id, 'hand' from generate_series(1, $1::int) n join system o on o.name = 'outer-' || n join system i on i.name = 'inner-' || n`, items)
			db.Exec(t, `insert into alarm (owner_kind, system_id, severity, message, dedup_key) select 'system', id, 'high', 'down', 'k' from system where name like 'inner-%'`)
			for _, campus := range []string{"campus-1", "campus-2"} {
				u, err := gw.CreatePerson(ctx, "", storage.PersonSpec{Username: "at-" + campus, Email: campus + "@example.com"}, all)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := gw.CreateGrant(ctx, "", u.ID, storage.GrantSpec{Role: "viewer", ScopeKind: "location", ScopeID: ids[campus]}, all); err != nil {
					t.Fatal(err)
				}
				if _, err := gw.CreateNotificationTarget(ctx, "", storage.NotificationTargetSpec{Name: "tell-" + campus, Kind: storage.TargetUser,
					User: "at-" + campus, Channels: []string{storage.DeliveryInbox}}, all, storage.SecretUse{}, storage.PeopleUse{Users: true}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := gw.CreateActionRule(ctx, "", storage.ActionRuleSpec{Name: "tell", On: []string{"raised"}, Targets: []string{"tell-campus-1", "tell-campus-2"}}, all); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `analyze`)
			var owners, alarms []string
			if err := db.Conn.QueryRow(ctx, `select array_agg(system_id::text order by id), array_agg(id::text order by id) from alarm`).Scan(&owners, &alarms); err != nil {
				t.Fatal(err)
			}
			return func() error { return gw.ExportQueueRaises(ctx, "system", owners, alarms) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var inner, outer int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) filter (where recipient_name = 'at-campus-2'), count(*) filter (where recipient_name = 'at-campus-1')
				from notification`).Scan(&inner, &outer); err != nil {
				t.Fatal(err)
			}
			if inner != items || outer != 0 {
				t.Errorf("%d told over the systems' own location and %d over the outer systems', want %d and 0", inner, outer, items)
			}
		},
	})
}

// Someone whose role covers one location lists its variables while every other
// location in the fleet has its own (#4228): the scope is in the one query.
func TestQueryCostOfListingOneLocationsVariables(t *testing.T) {
	t.Parallel()
	const held = 20
	querycost.Check(t, querycost.Path{
		Name: "list one location's variables, among a fleet's",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			hq, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: "hq", LocationType: "building"}, all, all)
			if err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into location (name, location_type) select 'other-' || n, l.location_type from location l, generate_series(1, $1::int) n where l.name = 'hq'`, items)
			db.Exec(t, `insert into variable (name, value_type, owner_kind, location_id, value) select 'v-' || n, 'int', 'location', l.id, '1' from location l, generate_series(1, $1::int) n where l.name = 'hq'`, held)
			db.Exec(t, `insert into variable (name, value_type, owner_kind, location_id, value) select 'v', 'int', 'location', l.id, '1' from location l where l.name <> 'hq'`)
			db.Exec(t, `analyze`)
			read := scope.Set{IDs: []string{hq.ID}}
			return func() error {
				got, err := gw.ListVariables(ctx, read)
				if err != nil {
					return err
				}
				if len(got) != held {
					return fmt.Errorf("listed %d variables, want %d", len(got), held)
				}
				return nil
			}
		},
	})
}

// A watch that follows a system's check times reads its members when it opens,
// and again when the system changes (#4433), among a fleet of other systems'.
func TestQueryCostOfReadingOneSystemsMembersToFollow(t *testing.T) {
	t.Parallel()
	const members = 12
	querycost.Check(t, querycost.Path{
		Name: "read the members a watch follows",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"watched", "others"} {
				if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: name}, all, all, all); err != nil {
					t.Fatal(err)
				}
			}
			db.Exec(t, `insert into component (name, product_id) select 'member-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, members+items)
			db.Exec(t, `insert into membership_relationship (upstream_component_id, downstream_system_id, by) select c.id, s.id, 'hand' from component c
				join system s on s.name = case when split_part(c.name, '-', 2)::int <= $1 then 'watched' else 'others' end
				where c.name like 'member-%'`, members)
			db.Exec(t, `analyze`)
			return func() error {
				ms, err := gw.ListMembers(ctx, "watched", all, all)
				if err != nil {
					return err
				}
				if len(ms) != members {
					return fmt.Errorf("read %d members, want %d", len(ms), members)
				}
				return nil
			}
		},
	})
}

// placedFleet is items components, half at a location and half elsewhere. Every
// other one has no location of its own and sits where its system does. A last
// system holds as many more, and none of them has a location.
func placedFleet(t testing.TB, db *querycost.DB, items int) *storage.PG {
	gw := db.Gateway(t)
	if err := seed.Run(context.Background(), gw); err != nil {
		t.Fatal(err)
	}
	db.Exec(t, `insert into location (name, location_type) select n, id from location_type, unnest(array['here', 'there']) n where name = 'campus'`)
	db.Exec(t, `insert into location (name, location_type, parent_id) select 'b-' || n, t.id, l.id from generate_series(1, greatest($1::int / 50 * 2, 2)) n
		join location l on l.name = case n % 2 when 0 then 'here' else 'there' end, location_type t where t.name = 'building'`, items)
	db.Exec(t, `insert into system (name, location_id) select 'sys-' || name, id from location where name like 'b-%'`)
	db.Exec(t, `insert into component (name, product_id, location_id) select 'comp-' || n, p.id, case n % 4 when 0 then s.location_id when 1 then s.location_id end
		from generate_series(1, $1::int) n join system s on s.name = 'sys-b-' || (n % greatest($1::int / 50 * 2, 2) + 1), product p where p.name = 'generic-device'`, items)
	db.Exec(t, `insert into membership_relationship (upstream_component_id, downstream_system_id, is_primary, by) select c.id, s.id, true, 'hand' from component c
		join system s on s.name = 'sys-b-' || (substr(c.name, 6)::int % greatest($1::int / 50 * 2, 2) + 1) where c.name like 'comp-%'`, items)
	db.Exec(t, `insert into system (name) values ('big')`)
	db.Exec(t, `insert into component (name, product_id) select 'big-' || n, id from generate_series(1, $1::int) n, product where name = 'generic-device'`, items)
	db.Exec(t, `insert into membership_relationship (upstream_component_id, downstream_system_id, is_primary, by) select c.id, s.id, true, 'hand' from component c, system s where c.name like 'big-%' and s.name = 'big'`)
	db.Exec(t, `insert into endpoint (name, transport, component, params) select 'tcp', 'tcp', id, '{}'::jsonb from component where name like 'comp-%' or name like 'big-%'`)
	db.Exec(t, `insert into variable (name, value_type, owner_kind, component_id, value) select 'v', 'int', 'component', id, '1' from component where name like 'comp-%' or name like 'big-%'`)
	db.Exec(t, `analyze`)
	return gw
}

// A role on a location lists what is there and a role on a system what is in it
// (ADR-4464), in one statement each, however many that is.
func TestQueryCostOfListingWhatARoleReaches(t *testing.T) {
	t.Parallel()
	for _, r := range []struct {
		name, find string
		set        func(id string) scope.Set
		want       func(items int) int
	}{
		{"a role on a location", `select id::text from location where name = 'here'`,
			func(id string) scope.Set { return scope.Set{LocationIDs: []string{id}} }, func(items int) int { return items / 2 }},
		{"a role on a system", `select id::text from system where name = 'big'`,
			func(id string) scope.Set { return scope.Set{SystemIDs: []string{id}} }, func(items int) int { return items }},
	} {
		querycost.Check(t, querycost.Path{
			Name: "list the components, endpoints and variables " + r.name + " reaches",
			Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
				ctx, gw := context.Background(), placedFleet(t, db, items)
				var id string
				if err := db.Conn.QueryRow(ctx, r.find).Scan(&id); err != nil {
					t.Fatal(err)
				}
				set, want := r.set(id), r.want(items)
				return func() error {
					components, err := gw.ListComponents(ctx, set)
					if err != nil {
						return err
					}
					endpoints, err := gw.ListEndpoints(ctx, set)
					if err != nil {
						return err
					}
					variables, err := gw.ListVariables(ctx, set)
					if err != nil {
						return err
					}
					if len(components) != want || len(endpoints) != want || len(variables) != want {
						return fmt.Errorf("%d components, %d endpoints and %d variables, want %d of each", len(components), len(endpoints), len(variables), want)
					}
					return nil
				}
			},
		})
	}
}

// A fault in a system that fills a slot of another is read for own or impacted
// beside a fleet of systems that hold other systems: the walk of what is inside
// starts from the systems asked and reads none of the others (#4544).
func TestQueryCostOfReadingWhatIsInsideASystem(t *testing.T) {
	t.Parallel()
	var outer string
	querycost.Check(t, querycost.Path{
		Name:         "evaluate a fault in a system inside another",
		LogEveryPlan: true,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, n := range []string{"outer", "inner"} {
				s, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: n}, all, all, all)
				if err != nil {
					t.Fatal(err)
				}
				ids = append(ids, s.ID)
			}
			outer = ids[0]
			if _, err := gw.SetSystemSlot(ctx, "", "system", outer, storage.SystemSlotSpec{Name: "sound", Quorum: new(1), Holds: "systems"}); err != nil {
				t.Fatal(err)
			}
			if err := gw.AssignChildSystem(ctx, "", "outer", "sound", "inner", all, all); err != nil {
				t.Fatal(err)
			}
			if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "amp"}, all, all, all, all, all); err != nil {
				t.Fatal(err)
			}
			if err := gw.AddMember(ctx, "", "inner", "amp", all, all, all, all); err != nil {
				t.Fatal(err)
			}
			if _, err := gw.CalcTick(ctx); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select 'leaf-' || n, (select product_id from component where name = 'amp') from generate_series(1, $1::int * 10) n`, items)
			db.Exec(t, `insert into system (name) select 'room-' || n from generate_series(1, $1::int) n`, items)
			db.Exec(t, `insert into membership_relationship (downstream_system_id, upstream_component_id, by)
				select y.id, c.id, 'hand' from component c join system y on y.name = 'room-' || (1 + substr(c.name, 6)::int % $1::int) where c.name like 'leaf-%'`, items)
			db.Exec(t, `insert into membership_relationship (downstream_system_id, upstream_system_id, by)
				select a.id, b.id, 'hand' from system a join system b on b.name = 'room-' || (substr(a.name, 6)::int + 1)
				where a.name like 'room-%' and substr(a.name, 6)::int % 5 = 1`)
			db.Exec(t, `analyze`)
			return func() error {
				if _, err := gw.RaiseAlarm(ctx, "", "amp", storage.AlarmSpec{Severity: "high", Message: "down", DedupKey: "down"}); err != nil {
					return err
				}
				for range 3 {
					if _, err := gw.CalcTick(ctx); err != nil {
						return err
					}
				}
				return nil
			}
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var cause string
			if err := db.Conn.QueryRow(context.Background(), `select coalesce(cause, '') from property where system_id = $1::uuid and provenance = 'calculated' order by id desc limit 1`, outer).Scan(&cause); err != nil {
				t.Fatal(err)
			}
			if cause != "own" {
				t.Errorf("the outer system reads %q, want own", cause)
			}
		},
	})
}

// A component page reads what feeds its component, and reads it again when a
// reading lands. It reads that component's outlet and nothing of the rest of the
// fleet's power cords (#3753).
func TestQueryCostOfReadingOneComponentsPower(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name:  "read what feeds one component, among a fleet's power cords",
		Items: 2000, // fewer, and Postgres scans the few pages there are
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			cords := func(from string) string {
				return strings.ReplaceAll(strings.ReplaceAll(networkLinksSQL(from),
					"'network-link', 'cat6', true", "'power-cord', 'power-cord', false"), "'network'", "'ac_power'")
			}
			db.Exec(t, `insert into component (name, product_id) select n, (select id from product limit 1) from unnest(array['pdu', 'load']) n`)
			db.Exec(t, cords(`from component c join component u on u.name = 'pdu' where c.name = 'load'`))
			db.Exec(t, `insert into component (name, product_id) select 'far-pdu-' || n, (select id from product limit 1) from generate_series(0, $1::int / 8) n`, items)
			db.Exec(t, `insert into component (name, product_id) select 'far-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
			db.Exec(t, cords(`from component c join component u on u.name = 'far-pdu-' || (substr(c.name, 5)::int / 8) where c.name ~ '^far-[0-9]'`))
			db.Exec(t, `update connection_edge e set provider_port = c.name from component c where c.id = e.dependent_component_id`)
			db.Exec(t, `analyze`)
			return func() error {
				got, err := gw.ComponentPower(ctx, "load", scope.Set{All: true})
				if err != nil {
					return err
				}
				if len(got.Supplies) != 1 {
					return fmt.Errorf("%d supplies, want one", len(got.Supplies))
				}
				return nil
			}
		},
	})
	for sql, large := range r.Large.Costs {
		if small := r.Small.Costs[sql]; large.Pages > 2*small.Pages+20 {
			t.Errorf("it read %d pages among %d power cords and %d among %d, want no growth: %s", small.Pages, r.Small.Items, large.Pages, r.Large.Items, sql)
		}
	}
}

// Every walk of a PDU's outlets asks for its open power cycles. It does not
// read the ones it has already sent (#3753).
func TestQueryCostOfAPDUsReadingAfterManyPowerCycles(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name:  "find a PDU's open power cycles, after many settled ones",
		Items: 2000, // fewer, and Postgres scans the few pages there are
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select n, (select id from product limit 1) from unnest(array['pdu', 'load']) n`)
			db.Exec(t, `insert into command (command_type_id, owner_kind, component_id, via_component_id, relationship_type, relationship_id, target_kind, target_id, target_instance, instance, status, settled_by, settled_at)
				select (select id from command_type where name = 'power-cycle'), 'component', l.id, p.id, 'connection', uuidv7(), 'component', l.id, '4', '4', 'settled', 'observation', now()
				from component l, component p, generate_series(1, 5 * $1::int) where l.name = 'load' and p.name = 'pdu'`, items)
			db.Exec(t, `analyze`)
			var pdu string
			if err := db.Conn.QueryRow(ctx, `select id::text from component where name = 'pdu'`).Scan(&pdu); err != nil {
				t.Fatal(err)
			}
			return func() error {
				n, err := gw.ExportOpenCommandsOn(ctx, pdu, "outlet-state")
				if err == nil && n != 0 {
					err = fmt.Errorf("%d open commands, want none", n)
				}
				return err
			}
		},
	})
	for sql, large := range r.Large.Costs {
		if small := r.Small.Costs[sql]; large.Pages > 2*small.Pages+20 {
			t.Errorf("it read %d pages after %d power cycles and %d after %d, want no growth: %s", small.Pages, 5*r.Small.Items, large.Pages, 5*r.Large.Items, sql)
		}
	}
}

// The count of what loses its network reads what is behind the component, in
// one statement, and nothing of the rest of the fleet (#3753).
func TestQueryCostOfCountingWhatLosesItsNetwork(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name:  "read what feeds a switch that a few get their network through, among a fleet's links",
		Items: 2000,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			db.Exec(t, `insert into component (name, product_id) select n, (select id from product limit 1) from unnest(array['pdu', 'load']) n`)
			db.Exec(t, strings.ReplaceAll(strings.ReplaceAll(networkLinksSQL(`from component c join component u on u.name = 'pdu' where c.name = 'load'`),
				"'network-link', 'cat6', true", "'power-cord', 'power-cord', false"), "'network'", "'ac_power'"))
			db.Exec(t, `update connection_edge set provider_port = '4'`)
			db.Exec(t, `insert into component (name, product_id) select 'near-' || n, (select id from product limit 1) from generate_series(1, 20) n`)
			db.Exec(t, `insert into component (name, product_id) select 'far-sw-' || n, (select id from product limit 1) from generate_series(0, $1::int / 8) n`, items)
			db.Exec(t, `insert into component (name, product_id) select 'far-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
			db.Exec(t, networkLinksSQL(`from component c join component u on u.name = 'load' where c.name like 'near-%'`))
			db.Exec(t, networkLinksSQL(`from component c join component u on u.name = 'far-sw-' || (substr(c.name, 5)::int / 8) where c.name ~ '^far-[0-9]'`))
			db.Exec(t, `analyze`)
			return func() error {
				got, err := gw.ComponentPower(ctx, "load", scope.Set{All: true})
				if err != nil {
					return err
				}
				if got.NetworkDependents != 20 {
					return fmt.Errorf("%d dependents, want 20", got.NetworkDependents)
				}
				return nil
			}
		},
	})
	for sql, large := range r.Large.Costs {
		if small := r.Small.Costs[sql]; large.Pages > 2*small.Pages+20 {
			t.Errorf("it read %d pages among %d links and %d among %d, want no growth: %s", small.Pages, r.Small.Items, large.Pages, r.Large.Items, sql)
		}
	}
}

// relatedCost is a fleet of boxes that each had a firmware change, under a
// related_to rule already caught up, and what lands a button press on each.
func relatedCost(t testing.TB, db *querycost.DB, items int) (*storage.PG, func()) {
	ctx, all := context.Background(), scope.Set{All: true}
	gw := db.Gateway(t)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"test-firmware-changed", "test-button-pressed"} {
		if _, err := gw.CreateEventType(ctx, "", storage.EventTypeSpec{Name: n}); err != nil {
			t.Fatal(err)
		}
	}
	db.Exec(t, `insert into component (name, product_id) select 'box-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
	if _, err := gw.CreateCorrelationRule(ctx, "", storage.CorrelationRuleSpec{Name: "after-firmware", Type: storage.CorrelationRelatedTo,
		Event: []storage.CorrelationEvent{{EventType: "test-button-pressed"}}, Related: []storage.CorrelationRelated{{CorrelationEvent: storage.CorrelationEvent{EventType: "test-firmware-changed"}}},
		TimeLimit: 10 * time.Minute}, all, all); err != nil {
		t.Fatal(err)
	}
	on := true
	if _, err := gw.UpdateCorrelationRule(ctx, "", "after-firmware", storage.CorrelationRulePatch{Enabled: &on}, storage.CorrelationInclude{Read: all}, all); err != nil {
		t.Fatal(err)
	}
	land := func(typ string) {
		db.Exec(t, `insert into event (owner_kind, component_id, event_type_id, origin, ts, message, provenance)
			select 'component', c.id, (select id from event_type where name = $1), 'caught', now(), 'x', 'observed' from component c where c.name like 'box-%'`, typ)
	}
	land("test-firmware-changed")
	if err := gw.LinkRelated(ctx); err != nil {
		t.Fatal(err)
	}
	return gw, func() { land("test-button-pressed") }
}

// The pass that links related events takes a new event on every box.
func TestQueryCostOfLinkingRelatedEvents(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "link a new related event on each of many components",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw, press := relatedCost(t, db, items)
			press()
			return func() error { return gw.LinkRelated(context.Background()) }
		},
		Verify: func(t testing.TB, db *querycost.DB, items int) {
			var links int
			if err := db.Conn.QueryRow(context.Background(), `select count(*) from correlation_link`).Scan(&links); err != nil {
				t.Fatal(err)
			}
			if links != items {
				t.Errorf("the pass made %d links, want %d", links, items)
			}
		},
	})
}

// A read of many events with what each is related to.
func TestQueryCostOfReadingRelatedEvents(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "read what many events are related to",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx, all := context.Background(), scope.Set{All: true}
			gw, press := relatedCost(t, db, items)
			press()
			if err := gw.LinkRelated(ctx); err != nil {
				t.Fatal(err)
			}
			rows, err := db.Conn.Query(ctx, `select event_id from correlation_link`)
			if err != nil {
				t.Fatal(err)
			}
			ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
			if err != nil {
				t.Fatal(err)
			}
			return func() error {
				got, err := gw.ListRelated(ctx, nil, ids, all, all)
				if err == nil && len(got.Events) != items {
					err = fmt.Errorf("read %d related events, want %d", len(got.Events), items)
				}
				return err
			}
		},
	})
}
