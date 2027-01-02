package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycost"
)

// polledFleet seeds components, each in a system of its own, that a driver
// reads over an snmp endpoint and a push feed reports too, the endpoint's
// reading the newer, with a calc rule on a metric and one on a property for
// owners of the kind, all worked out.
func polledFleet(t testing.TB, db *querycost.DB, items int, kind string) *storage.PG {
	t.Helper()
	ctx := context.Background()
	all := scope.Set{All: true}
	gw := db.Gateway(t)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "probe", Label: "Probe", Version: "1.0.0", Spec: []byte(goneDriverSpec)}); err != nil {
		t.Fatal(err)
	}
	db.Exec(t, `insert into component (name, product_id) select 'codec-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, items)
	db.Exec(t, `insert into endpoint (name, transport, component, driver_id, params)
		select 'snmp', 'snmp', c.id, (select id from driver where name = 'probe'), '{}' from component c where c.name like 'codec-%'`)
	if kind == rules.OwnerSystem {
		db.Exec(t, `insert into system (name) select 'room-' || n from generate_series(1, $1::int) n`, items)
		db.Exec(t, `insert into membership_relationship (upstream_component_id, downstream_system_id, by)
			select c.id, s.id, 'hand' from generate_series(1, $1::int) n join component c on c.name = 'codec-' || n join system s on s.name = 'room-' || n`, items)
		db.Exec(t, `insert into system_slot (owner_kind, system_id, name, label) select 'system', id, 'seat', 'Seat' from system`)
		db.Exec(t, `insert into slot_fill (system_id, slot_id, membership_relationship_id, position)
			select m.downstream_system_id, s.id, m.id, 1 from membership_relationship m join system_slot s on s.system_id = m.downstream_system_id`)
	}
	for _, r := range []struct{ name, in, reduce, out string }{
		{"count", "participant-count", "max(x)", "most"},
		{"power", "power-state", `any(x, # == "off") ? 1.0 : 0.0`, "off-now"},
	} {
		if _, err := gw.CreateMetricType(ctx, "", storage.MetricTypeSpec{Name: r.out, DataType: "float"}); err != nil {
			t.Fatal(err)
		}
		if _, err := gw.CreateCalcRule(ctx, "", storage.CalcRuleSpec{ComponentRead: all, Name: r.name, OwnerKind: kind,
			Inputs: []rules.CalcInput{{Alias: "x", Key: r.in}}, Reduce: rules.CalcReduce{Expr: r.reduce}, OutputKey: r.out}, all); err != nil {
			t.Fatal(err)
		}
		if err := gw.BindCalcRuleEverywhere(ctx, kind, r.name); err != nil {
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
	var ms []storage.MetricSampleWrite
	var ps []storage.PropertySampleWrite
	for at, source := range []string{"feed", "snmp"} {
		for _, id := range ids {
			ts := time.Now().Add(time.Duration(at-2) * time.Second)
			ms = append(ms, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: id, Key: "participant-count", Value: float64(20 + at), Source: source, TS: ts})
			ps = append(ps, storage.PropertySampleWrite{OwnerKind: "component", OwnerID: id, Key: "power-state", Value: []string{"on", "off"}[at], Source: source, TS: ts})
		}
	}
	if err := gw.InsertMetricSamples(ctx, storage.PushWriter(), ms); err != nil {
		t.Fatal(err)
	}
	if err := gw.InsertPropertySamples(ctx, storage.PushWriter(), ps); err != nil {
		t.Fatal(err)
	}
	return gw
}

// calcRound works the calculated values out until none is due, then makes
// every one due again and returns the round that works them all out.
func calcRound(t testing.TB, db *querycost.DB, gw *storage.PG, kind string) func() error {
	t.Helper()
	ctx := context.Background()
	tick := func(ev storage.Evaluator) error {
		for {
			d, err := ev.CalcTick(ctx)
			if err != nil || d.Served == 0 {
				return err
			}
		}
	}
	ev, err := gw.Evaluator("production")
	if err != nil {
		t.Fatal(err)
	}
	if err := tick(ev); err != nil {
		t.Fatal(err)
	}
	db.Exec(t, `update `+kind+`_calc_rule_state set computed_at = now() - interval '30 minutes', window_due_at = now() - interval '1 minute'`)
	// A new evaluator remembers no inputs, so it passes none over.
	ev, err = gw.Evaluator("production")
	if err != nil {
		t.Fatal(err)
	}
	return func() error { return tick(ev) }
}

func testQueryCostOfCalculatedValuesFromTwoSources(t *testing.T, kind string, gone bool) {
	name := "work out two values on each of many " + kind + "s, each given by an endpoint and a push feed"
	if gone {
		name += ", the newer from an endpoint since deleted"
	}
	querycost.Check(t, querycost.Path{
		Name:  name,
		Items: 200,
		PerItem: map[string]string{
			`_calc_rule_pending`:                          "each due mark is its own statement, so it holds no other mark while it waits on one being served (markCalcWindowsDue); a pass makes at most 500",
			`select exists (select $1 from metric_series`: "whether a steady metric's newest row is under 12 hours old, read for each value that did not move (metricOutputFresh)",
		},
		LocksPerItem: "a round holds the state of each owner it works out until it commits",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			gw := polledFleet(t, db, items, kind)
			run := calcRound(t, db, gw, kind)
			if gone {
				db.Exec(t, `delete from endpoint`)
			}
			return run
		},
	})
}

func TestQueryCostOfComponentValuesFromTwoSources(t *testing.T) {
	t.Parallel()
	testQueryCostOfCalculatedValuesFromTwoSources(t, rules.OwnerComponent, false)
}

func TestQueryCostOfSystemValuesFromTwoSources(t *testing.T) {
	t.Parallel()
	testQueryCostOfCalculatedValuesFromTwoSources(t, rules.OwnerSystem, false)
}

func TestQueryCostOfComponentValuesWhoseNewerSourceIsGone(t *testing.T) {
	t.Parallel()
	testQueryCostOfCalculatedValuesFromTwoSources(t, rules.OwnerComponent, true)
}

// The read a system rule makes of many systems' own values, each reported by a
// service over an endpoint, with a long history.
func TestQueryCostOfReadingSystemsOwnValues(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name: "read the values a service reports about each of many systems, over an endpoint, with a history",
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw, _ := reportedFixture(t, db, items)
			db.Exec(t, `insert into endpoint (name, transport, component, params) select 'http', 'http', id, '{}' from component where name = 'ucc'`)
			db.Exec(t, `insert into property (ts, owner_kind, system_id, record_id, property_type_id, instance, value, provenance, source, upstream_component_id)
				select p.ts - h * interval '1 minute', p.owner_kind, p.system_id, p.record_id, p.property_type_id, p.instance,
					to_jsonb(case when h % 2 = 0 then 'idle' else 'active' end), p.provenance, p.source, p.upstream_component_id
				from property p cross join generate_series(1, 20) h where p.system_id is not null and p.provenance = 'observed'`)
			rows, err := db.Conn.Query(ctx, `select distinct system_id::text from property where system_id is not null and provenance = 'observed'`)
			if err != nil {
				t.Fatal(err)
			}
			ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				t.Fatal(err)
			}
			return func() error {
				got, err := gw.ExportSystemOwnValues(ctx, ids, []string{"call-state"}, []string{"participant-count"})
				if err == nil && len(got) != len(ids) {
					t.Errorf("%d systems have values, want %d", len(got), len(ids))
				}
				return err
			}
		},
	})
}
