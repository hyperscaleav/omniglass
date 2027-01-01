package storage_test

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// BenchmarkASwitchGoesDown is what a large outage costs: a switch with 600
// components on it, 400 of them powered by 40 PDUs on it too, all of which stop
// answering, are swept while their alarms stand open, and answer again. Each
// poll lands on its own, as an outpost sends it. It uses nothing newer than the
// shipped rules, so it runs on an older tree to compare the two:
//
//	go test ./internal/storage -run '^$' -bench ASwitchGoesDown -benchtime 3x -count=6
func BenchmarkASwitchGoesDown(b *testing.B) {
	const components, pdus, powered = 600, 40, 10
	ctx := context.Background()
	dsn := storagetest.NewDSN(b)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		b.Fatal(err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		b.Fatal(err)
	}
	bindEverywhere(b, gw, "reachability-lost")
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	run := func(sql string, args ...any) {
		b.Helper()
		if _, err := conn.Exec(ctx, sql, args...); err != nil {
			b.Fatal(err)
		}
	}
	run(`update component_event_rule set fire_sustain = '0' where name = 'reachability-lost'`)
	run(`insert into component (name, product_id) select n, (select id from product where name = 'generic-device') from (
		select 'core' as n union all select 'pdu-' || i from generate_series(0, $1::int - 1) i
		union all select 'item-' || i from generate_series(0, $2::int - $1::int - 1) i) x`, pdus, components)
	join := func(kind, medium, protocol, from, to string) {
		run(`with made as (
				insert into connection_relationship (from_component_id, to_component_id, kind, medium, reached_through, by)
				select s.id, c.id, '` + kind + `', '` + medium + `', false, 'hand' from component c join component s on ` + from + ` where ` + to + ` returning id, from_component_id, to_component_id
			), carried as (insert into connection_relationship_protocol (connection_id, protocol, direction, provider) select id, '` + protocol + `', 'forward', 'from' from made)
			insert into connection_edge (connection_id, protocol, provider_component_id, dependent_component_id, reached_through)
			select id, '` + protocol + `', from_component_id, to_component_id, false from made`)
	}
	join("network-link", "cat6", "network", `s.name = 'core'`, `c.name <> 'core'`)
	join("power-cord", "power-cord", "ac_power", `s.name = 'pdu-' || (split_part(c.name, '-', 2)::int / `+strconv.Itoa(powered)+`)`,
		`c.name like 'item-%' and split_part(c.name, '-', 2)::int < `+strconv.Itoa(pdus*powered))
	rows, err := conn.Query(ctx, `select id::text from component where name = 'core' or name like 'pdu-%' or name like 'item-%' order by name`)
	if err != nil {
		b.Fatal(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		b.Fatal(err)
	}
	all := scope.Set{All: true}
	for _, id := range ids {
		if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: "tcp", Component: &id, Params: []byte(`{"target":"127.0.0.1:1"}`)}, all); err != nil {
			b.Fatal(err)
		}
	}
	poll := func(value string) time.Duration {
		b.Helper()
		start := time.Now()
		for _, id := range ids {
			if err := insertProperties(ctx, gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: id, Key: "endpoint-reachable", Instance: "tcp", Value: value, TS: time.Now().UTC()}}); err != nil {
				b.Fatal(err)
			}
		}
		return time.Since(start)
	}
	sweep := func() time.Duration {
		b.Helper()
		start := time.Now()
		if err := gw.SweepEventRules(ctx, time.Now()); err != nil {
			b.Fatal(err)
		}
		return time.Since(start)
	}
	poll("up")
	poll("down")
	sweep()
	poll("up")
	sweep()
	run(`analyze`)
	var open, first, standing, clear time.Duration
	n := 0
	for b.Loop() {
		n++
		open += poll("down")
		first += sweep()
		if n == 1 {
			var alarms, grouped int
			if err := conn.QueryRow(ctx, `select count(*), count(*) filter (where root_alarm_id is not null) from alarm where cleared_at is null`).Scan(&alarms, &grouped); err != nil {
				b.Fatal(err)
			}
			if alarms != len(ids) || grouped != len(ids)-1 {
				b.Fatalf("%d alarms are open and %d grouped, want %d and %d", alarms, grouped, len(ids), len(ids)-1)
			}
		}
		standing += sweep()
		clear += poll("up")
		clear += sweep()
	}
	for unit, d := range map[string]time.Duration{"open-ms": open, "first-sweep-ms": first, "standing-sweep-ms": standing, "clear-ms": clear} {
		b.ReportMetric(float64(d.Microseconds())/1000/float64(n), unit)
	}
}
