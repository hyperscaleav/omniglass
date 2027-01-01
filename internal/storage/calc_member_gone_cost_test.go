package storage_test

import (
	"context"
	"strconv"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycost"
)

// Taking the only component behind one system's calculated value out of it, and
// working the value out again, costs the same however many other systems the
// rule runs on (#4546).
func TestQueryCostOfTakingTheOnlyComponentOutOfASystem(t *testing.T) {
	t.Parallel()
	querycost.Check(t, querycost.Path{
		Name:  "take the only component behind a system's calculated value out of it and work it out again",
		Items: 1000, // the other systems the rule runs on
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			gw.EventKicks()
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			db.Exec(t, `insert into component (name, product_id) select 'c' || n, (select id from product limit 1) from generate_series(1, $1::int + 1) n`, items)
			db.Exec(t, `insert into system (name) select 's' || n from generate_series(1, $1::int + 1) n`, items)
			_, err := gw.CreateMetricType(ctx, "", storage.MetricTypeSpec{Name: "trouble", DataType: "float"})
			must(err)
			for n := range items + 1 {
				name := "s" + strconv.Itoa(n+1)
				_, err := gw.SetSystemSlot(ctx, "", "system", name, storage.SystemSlotSpec{Name: "seat", Label: "Seat", Quorum: new(0)})
				must(err)
				must(gw.AddMember(ctx, "", name, "c"+strconv.Itoa(n+1), all, all, all, all))
				must(gw.AssignSlot(ctx, "", name, "seat", "c"+strconv.Itoa(n+1), all, all, all, all))
			}
			_, err = gw.CreateCalcRule(ctx, "", storage.CalcRuleSpec{ComponentRead: all, Name: "trouble", OwnerKind: rules.OwnerSystem,
				Inputs: []rules.CalcInput{{Alias: "n", Key: "participant-count"}}, Reduce: rules.CalcReduce{Expr: `max(n) > 50 ? 1.0 : 0.0`}, OutputKey: "trouble"}, all)
			must(err)
			for n := range items + 1 {
				_, err = gw.BindCalcRuleUnfit(ctx, "system", "trouble", storage.CalcRulePoint{System: "s" + strconv.Itoa(n+1)}, storage.CalcRuleOverrides{})
				must(err)
			}
			db.Exec(t, `with s as (insert into metric_series (metric_type_id, owner_kind, component_id, instance, provenance, source)
					select t.id, 'component', c.id, '', 'observed', 'feed' from component c, metric_type t where t.name = 'participant-count' returning id)
				insert into metric (series_id, ts, value) select s.id, now(), 90 from s`)
			for {
				got, err := gw.CalcTick(ctx)
				must(err)
				if got.Depth == 0 {
					break
				}
			}
			db.Exec(t, `analyze`)
			return func() error {
				if err := gw.UnassignSlot(ctx, "", "s1", "seat", "c1", all, all, all, all); err != nil {
					return err
				}
				if _, err := gw.CalcTick(ctx); err != nil {
					return err
				}
				// The system rules look again at a value that ended.
				storage.ExportWaitRecordValues(gw)
				if err := gw.SettleRecordValues(ctx); err != nil {
					return err
				}
				return gw.EventTick(ctx)
			}
		},
	})
}
