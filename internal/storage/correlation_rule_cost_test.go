package storage_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// BenchmarkOwnCorrelationRules is what an operator's own correlation rules cost the
// evaluation (#4197): a batch in which 100 components' alarms open, one in which
// they clear and one in which nothing changes, with so many rules on. Each rule
// reads a battery, and each component hangs off a power strip that is down, so each
// alarm is asked by every rule, and only the last fits. forms=50 has fifty earlier forms of rules kept too, and
// stand=1000 a thousand alarms already under one of the strips.
// With no rule of an operator's it runs as it stands on a tree without them, to
// compare the two:
//
//	go test ./internal/storage -run '^$' -bench 'OwnCorrelationRules/own=0' -count=6
func BenchmarkOwnCorrelationRules(b *testing.B) {
	for _, c := range []struct{ own, forms, stand int }{{0, 0, 0}, {1, 0, 0}, {10, 0, 0}, {20, 0, 0}, {20, 50, 0}, {20, 0, 1000}, {50, 0, 0}, {100, 0, 0}} {
		name := fmt.Sprintf("own=%d", c.own)
		if c.forms > 0 {
			name += fmt.Sprintf("/forms=%d", c.forms)
		}
		if c.stand > 0 {
			name += fmt.Sprintf("/stand=%d", c.stand)
		}
		b.Run(name, func(b *testing.B) {
			const alarms, under = 100, 25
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
			if _, err := gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "no-signal", SampleKey: correlate.SignalKey,
				Fire: criteria("eq", "absent"), Clear: ptrCriteria(criteria("eq", "present")), Severity: "high"}, scope.Set{All: true}); err != nil {
				b.Fatal(err)
			}
			bindOfficialRules(b, gw, "generic-device")
			bindEverywhere(b, gw, "no-signal")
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
			run(`insert into component (name, product_id) select n, (select id from product where name = 'generic-device') from (
				select 'strip-' || i as n from generate_series(0, $1::int / $2::int - 1) i union all select 'item-' || i from generate_series(0, $1::int - 1) i) x`, alarms, under)
			run(`with made as (
					insert into connection_relationship (from_component_id, to_component_id, kind, medium, reached_through, by)
					select s.id, c.id, 'power-cord', 'power-cord', false, 'hand' from generate_series(0, $1::int - 1) i
						join component c on c.name = 'item-' || i join component s on s.name = 'strip-' || i / $2::int returning id, from_component_id, to_component_id
				), carried as (insert into connection_relationship_protocol (connection_id, protocol, direction, provider) select id, 'ac_power', 'forward', 'from' from made)
				insert into connection_edge (connection_id, protocol, provider_component_id, dependent_component_id, reached_through)
				select id, 'ac_power', from_component_id, to_component_id, false from made`, alarms, under)
			for i := range c.own {
				run(`insert into correlation_rule (namespace, name, event_sample_key, related_sample_key, related_alarm_effect, related_caused, side, protocols, same_port, time_limit, type, enabled, official, "when")
					values ('local', $1, 'signal-state', 'endpoint-reachable', 'outage', null, 'upstream', '{ac_power}', false, interval '7 days', 'caused_by', true, false, $2)`,
					fmt.Sprintf("own-%d", i), fmt.Sprintf(`event.value["battery-charge"] < %v && related_event.type != "x"`, map[bool]float64{false: 0.1, true: 0.9}[i == c.own-1]))
			}
			for i := range c.forms {
				run(`insert into correlation_rule_past (rule_id, rule_name, event_sample_key, related_sample_key, related_alarm_effect, related_caused, side, protocols, same_port, time_limit, "when", rule_official, since, until)
					select id, name, event_sample_key, related_sample_key, related_alarm_effect, related_caused, side, protocols, same_port, time_limit, "when", official, 0, $1::bigint + 1
					from correlation_rule where namespace = 'local' order by name offset $1::bigint % $2 limit 1`, i, c.own)
			}
			run(unreachableSQL, "strip-%")
			if c.stand > 0 {
				run(`insert into component (name, product_id) select 'stood-' || i, (select id from product where name = 'generic-device') from generate_series(1, $1::int) i`, c.stand)
				run(unreachableSQL, "stood-%")
				run(`update alarm a set root_alarm_id = s.id, cause_alarm_id = s.id, correlation_own = true, correlation_rule_id = (select id from correlation_rule where name = 'own-0')
					from alarm s join component sc on sc.id = s.component_id, component c where sc.name = 'strip-0' and c.id = a.component_id and c.name like 'stood-%'`)
			}
			rows, err := conn.Query(ctx, `select id::text from component where name like 'item-%'`)
			if err != nil {
				b.Fatal(err)
			}
			items, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				b.Fatal(err)
			}
			var charge []storage.MetricSampleWrite
			for _, id := range items {
				charge = append(charge, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: id, Key: "battery-charge", Value: 0.5, TS: time.Now().UTC()})
			}
			if err := insertMetrics(ctx, gw, charge); err != nil {
				b.Fatal(err)
			}
			batch := func(value string) time.Duration {
				b.Helper()
				evs := make([]storage.PropertySampleWrite, len(items))
				for i, id := range items {
					evs[i] = storage.PropertySampleWrite{OwnerKind: "component", OwnerID: id, Key: correlate.SignalKey, Value: value, TS: time.Now().UTC()}
				}
				start := time.Now()
				if err := gw.InsertPropertySamples(ctx, storage.PushWriter(), evs); err != nil {
					b.Fatal(err)
				}
				return time.Since(start)
			}
			batch("present")
			for range 3 { // the plans and the caches
				batch("absent")
				batch("present")
			}
			run(`analyze`)
			var open, clear, quiet, sweep time.Duration
			n := 0
			for b.Loop() {
				n++
				quiet += batch("present")
				open += batch("absent")
				if n == 1 {
					var grouped int
					if err := conn.QueryRow(ctx, `select count(*) from alarm where root_alarm_id is not null and cleared_at is null`).Scan(&grouped); err != nil {
						b.Fatal(err)
					}
					if want := min(c.own, 1) * alarms; c.stand == 0 && grouped != want {
						b.Fatalf("%d alarms are grouped, want %d", grouped, want)
					}
				}
				start := time.Now()
				if err := gw.SweepEventRules(ctx, time.Now()); err != nil {
					b.Fatal(err)
				}
				sweep += time.Since(start)
				clear += batch("present")
			}
			for unit, d := range map[string]time.Duration{"open-ms": open, "clear-ms": clear, "quiet-ms": quiet, "sweep-ms": sweep} {
				b.ReportMetric(float64(d.Microseconds())/1000/float64(n), unit)
			}
		})
	}
}
