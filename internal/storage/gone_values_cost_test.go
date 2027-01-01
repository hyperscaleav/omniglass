package storage_test

import (
	"context"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycost"
)

// Deleting one component's endpoint, or saving a driver that stops reading a
// value, with the work it writes down (#4547), reads nothing of the other
// components, and does not grow with what the component has ever said.
func TestQueryCostOfTakingAValueAway(t *testing.T) {
	t.Parallel()
	const spec = `{"version":1,"transport":"http","inputs":[{"name":"host","kind":"string","required":true}],
		"polls":[{"name":"status","schedule":{"every":"30s"},"request":{"path":"/s"},"emits":[{"name":"participant-count","extract":{"jsonpath":"n"}}]}]}`
	const dropped = `{"version":1,"transport":"http","inputs":[{"name":"host","kind":"string","required":true}],
		"polls":[{"name":"status","schedule":{"every":"30s"},"request":{"path":"/s"},"emits":[{"name":"fan-speed","extract":{"jsonpath":"n"}}]}]}`
	for _, name := range []string{"delete an endpoint", "save a driver that stops reading a value"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := querycost.Check(t, querycost.Path{
				Name:         name,
				LogEveryPlan: true,
				// Items is the samples the component keeps, and the other
				// components the rule is bound to.
				Items: 2000,
				Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
					ctx := context.Background()
					gw := db.Gateway(t)
					if err := seed.Run(ctx, gw); err != nil {
						t.Fatal(err)
					}
					gw.EventKicks()
					storage.ExportStopRecordValues(gw)
					drv, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "probe", Label: "Probe", Version: "1.0.0", Spec: []byte(spec)})
					if err != nil {
						t.Fatal(err)
					}
					db.Exec(t, `insert into component (name, product_id) select 'panel-' || n, (select id from product limit 1) from generate_series(0, $1::int) n`, items)
					if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge-t"}, all, all); err != nil {
						t.Fatal(err)
					}
					driver, node, comp := "probe", "edge-t", "panel-0"
					ep, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &driver, Component: &comp, Outpost: &node, Choice: storage.AnyOutpost,
						Inputs: map[string]string{"host": "10.0.0.1"}}, all)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := gw.CreateEventRule(ctx, "", storage.EventRuleSpec{Name: "busy", SampleKey: "participant-count",
						Fire: exprCriteria(`value > 50`), Severity: "high", FireEventType: "rule-fired"}, all); err != nil {
						t.Fatal(err)
					}
					db.Exec(t, `insert into component_event_rule_binding (rule_id, component_id) select r.id, c.id from component_event_rule r, component c where r.name = 'busy'`)
					db.Exec(t, `with s as (insert into metric_series (metric_type_id, owner_kind, component_id, instance, provenance, source)
							select t.id, 'component', c.id, '', 'observed', 'http' from component c, metric_type t where t.name = 'participant-count' returning id, owner_id)
						insert into metric (series_id, ts, value) select s.id, now() - n * interval '1 second', 1 from s join component c on c.id = s.owner_id and c.name = 'panel-0', generate_series(1, $1::int) n`, items)
					db.Exec(t, `analyze`)
					return func() error {
						if name == "delete an endpoint" {
							if err := gw.DeleteEndpoint(ctx, "", "panel-0/"+ep.Name, all, all); err != nil {
								return err
							}
						} else if _, err := gw.UpdateDriver(ctx, "", drv.ID, storage.DriverPatch{Spec: []byte(dropped)}); err != nil {
							return err
						}
						return gw.SettleRecordValues(ctx)
					}
				},
				Verify: func(t testing.TB, db *querycost.DB, _ int) {
					var left int
					if err := db.Conn.QueryRow(context.Background(), `select count(*) from endpoint e join driver d on d.id = e.driver_id
						where d.name = 'probe' and d.spec::text like '%participant-count%'`).Scan(&left); err != nil {
						t.Fatal(err)
					}
					if left != 0 {
						t.Error("the endpoint still reads the value")
					}
				},
			})
			for sql, large := range r.Large.Costs {
				// The delete's own read of the endpoint it was asked for, as
				// before: the planner scans a table this small.
				if strings.Contains(sql, "endpoint_placement_for") {
					continue
				}
				if small := r.Small.Costs[sql]; large.Read > 2*small.Read+100 {
					t.Errorf("reads %d rows with %d items and %d with %d, want no growth: %s\n%s",
						small.Read, r.Small.Items, large.Read, r.Large.Items, sql, large.Plan)
				}
			}
		})
	}
}
