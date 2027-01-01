package storage_test

import (
	"context"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycost"
)

// reportingSwitch is a switch, sw, with 48 ports that each keep history rows of
// a port property and of a port metric, a rule on each that reads the ports,
// and a component, tv, to cable to it. Each rule is also bound to history other
// components that change nothing about it.
func reportingSwitch(t testing.TB, db *querycost.DB, history int) *storage.PG {
	t.Helper()
	ctx := context.Background()
	gw := db.Gateway(t)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	// A server drives the rules on its own tick, not on each write.
	gw.EventKicks()
	db.Exec(t, `insert into component (name, product_id) select n, (select id from product limit 1) from unnest(array['sw','tv']) n`)
	for _, r := range []storage.EventRuleSpec{
		{Name: "port-down", SampleKey: storage.PortLinkKey, Fire: exprCriteria(`value == "down" && instance in component.connection_ports.network.source`)},
		{Name: "busy-port", SampleKey: "participant-count", Fire: exprCriteria(`value > 50 && instance in component.connection_ports.network.source`)},
	} {
		r.Severity, r.FireEventType = "high", "rule-fired"
		if _, err := gw.CreateEventRule(ctx, "", r, all); err != nil {
			t.Fatal(err)
		}
		bindComponents(t, gw, r.Name, "sw")
	}
	db.Exec(t, `insert into component (name, product_id) select 'other-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, history)
	db.Exec(t, `insert into component_event_rule_binding (rule_id, component_id)
		select r.id, c.id from component_event_rule r, component c where c.name like 'other-%'`)
	db.Exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
		select now() - n * interval '1 second', 'component', c.id, t.id, 'ge' || p, to_jsonb(case when n % 2 = 0 then 'up' else 'down' end), 'observed', 'feed'
		from component c, property_type t, generate_series(1, 48) p, generate_series(1, $1::int) n
		where c.name = 'sw' and t.name = $2`, history, storage.PortLinkKey)
	db.Exec(t, `insert into property_observed (component_id, property_type_id, instance, provenance, observer, observed_at)
		select c.id, t.id, 'ge' || p, 'observed', 'feed', now() from component c, property_type t, generate_series(1, 48) p
		where c.name = 'sw' and t.name = $1`, storage.PortLinkKey)
	db.Exec(t, `with s as (insert into metric_series (metric_type_id, owner_kind, component_id, instance, provenance, source)
			select t.id, 'component', c.id, 'ge' || p, 'observed', 'feed' from component c, metric_type t, generate_series(1, 48) p
			where c.name = 'sw' and t.name = 'participant-count' returning id)
		insert into metric (series_id, ts, value) select s.id, now() - n * interval '1 second', 1 from s, generate_series(1, $1::int) n`, history)
	db.Exec(t, `analyze`)
	return gw
}

// Connecting and ending one cable reads each port's newest value, not what the
// port has ever said: the cost does not grow with the history a switch keeps,
// nor with the components a rule is bound to.
func TestQueryCostOfCablingASwitchWithHistory(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		ended bool
	}{{"connect a cable to a switch that keeps a long history", false}, {"end a cable on a switch that keeps a long history", true}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := querycost.Check(t, querycost.Path{
				Name:         c.name,
				LogEveryPlan: true,
				// Items is the rows of history each of the 48 ports keeps, and the
				// other components each rule is bound to.
				Items: 2000,
				Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
					ctx := context.Background()
					gw := reportingSwitch(t, db, items)
					sc := storagetest.LinkScopes(all)
					connect := func() (*storage.Relationship, error) {
						return gw.CreateRelationship(ctx, "", cable(connection.KindNetworkLink, "sw", "ge1", "tv"), sc)
					}
					if !c.ended {
						return func() error { _, err := connect(); return err }
					}
					made, err := connect()
					if err != nil {
						t.Fatal(err)
					}
					db.Exec(t, `delete from component_event_due`)
					return func() error { return gw.EndRelationship(ctx, "", made.ID, sc) }
				},
				Verify: func(t testing.TB, db *querycost.DB, _ int) {
					var ports int
					if err := db.Conn.QueryRow(context.Background(), `select count(*) from component_event_due where instance = 'ge1'`).Scan(&ports); err != nil {
						t.Fatal(err)
					}
					if ports != 2 {
						t.Errorf("%d series of ge1 marked due, want the property and the metric", ports)
					}
				},
			})
			for sql, c := range r.Large.Costs {
				if c.Read > 1000 {
					t.Log(c.Plan, sql)
				}
			}
			for sql, large := range r.Large.Costs {
				if small := r.Small.Costs[sql]; large.Read > 2*small.Read+100 {
					t.Errorf("reads %d rows with %d rows of history a port and %d with %d (bindings a rule too), want no growth: %s\n%s",
						small.Read, r.Small.Items, large.Read, r.Large.Items, sql, large.Plan)
				}
			}
		})
	}
}
