package storage_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycost"
)

// handSetRack is a component, tv, that keeps history rows of a power state, and
// as many other components bound to the same event rule and to the same system
// rule's systems: nothing about them changes when tv's value does.
func handSetRack(t testing.TB, db *querycost.DB, history int) *storage.PG {
	t.Helper()
	ctx := context.Background()
	gw := db.Gateway(t)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	// A server drives the rules on its own tick, not on each write.
	gw.EventKicks()
	db.Exec(t, `insert into component (name, product_id) values ('tv', (select id from product limit 1))`)
	if _, err := gw.CreateEventRule(ctx, "", storage.EventRuleSpec{Name: "off", SampleKey: "power-state",
		Fire: exprCriteria(`value == "off"`), Severity: "high", FireEventType: "rule-fired"}, all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, gw, "off", "tv")
	db.Exec(t, `insert into component (name, product_id) select 'other-' || n, (select id from product limit 1) from generate_series(1, $1::int) n`, history)
	db.Exec(t, `insert into component_event_rule_binding (rule_id, component_id)
		select r.id, c.id from component_event_rule r, component c where r.name = 'off' and c.name like 'other-%'`)
	db.Exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
		select now() - n * interval '1 second', 'component', c.id, t.id, '', to_jsonb('on'::text), p, case p when 'observed' then 'feed' else 'operator' end
		from component c, property_type t, unnest(array['observed','declared']) p, generate_series(1, $1::int) n
		where c.name = 'tv' and t.name = 'power-state'`, history)
	db.Exec(t, `insert into property_observed (component_id, property_type_id, instance, provenance, observer, observed_at)
		select c.id, t.id, '', 'observed', 'feed', now() from component c, property_type t where c.name = 'tv' and t.name = 'power-state'`)
	db.Exec(t, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
		select now() - n * interval '1 second', 'component', c.id, t.id, '', to_jsonb('on'::text), 'observed', 'feed'
		from component c, property_type t, generate_series(1, 20) n
		where c.name like 'other-%' and t.name = 'power-state'`)
	db.Exec(t, `analyze`)
	return gw
}

// Setting a property by hand, and clearing it, evaluates the rules that read
// it on that component: the cost does not grow with the values the component
// has had, nor with the other components a rule is bound to.
func TestQueryCostOfSettingAPropertyByHand(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		clear bool
	}{{"set a property by hand on a component with a long history", false}, {"clear a property set by hand on a component with a long history", true}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := querycost.Check(t, querycost.Path{
				Name:         c.name,
				LogEveryPlan: true,
				// Items is the values tv has had of each kind, and the other
				// components the rule is bound to.
				Items: 2000,
				Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
					ctx := context.Background()
					gw := handSetRack(t, db, items)
					set := func() error {
						_, err := gw.SetProperty(ctx, "", "component", "tv", "power-state", "", json.RawMessage(`"off"`), all, all)
						return err
					}
					if !c.clear {
						return set
					}
					if err := set(); err != nil {
						t.Fatal(err)
					}
					return func() error { return gw.ClearProperty(ctx, "", "component", "tv", "power-state", "", all, all) }
				},
			})
			for sql, large := range r.Large.Costs {
				// The one read of a component's bound rules scans every binding.
				// A reported reading runs the same statement, so it is not this
				// write's to fix.
				if strings.Contains(sql, "from component_event_rule_binding b where") {
					continue
				}
				if small := r.Small.Costs[sql]; large.Read > 2*small.Read+100 {
					t.Errorf("reads %d rows with %d rows of history and %d with %d (bindings too), want no growth: %s\n%s",
						small.Read, r.Small.Items, large.Read, r.Large.Items, sql, large.Plan)
				}
			}
		})
	}
}

// A system rule that reads a member's value asks for the one set by hand with
// one probe, however often the value has been set.
func TestQueryCostOfASystemRuleReadingAValueSetByHandManyTimes(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name:         "evaluate a system whose member was set by hand many times",
		LogEveryPlan: true,
		// Items is the values tv has had of each kind.
		Items: 2000,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := handSetRack(t, db, items)
			if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "room"}, all, all, all); err != nil {
				t.Fatal(err)
			}
			if err := gw.AddMember(ctx, "", "room", "tv", all, all, all, all); err != nil {
				t.Fatal(err)
			}
			fire := `any(members, #["power-state"] == "off")`
			if _, err := gw.CreateSystemEventRule(ctx, "", storage.SystemEventRuleSpec{Name: "room-off", FireCriteria: &fire,
				Severity: ptrStr("high"), FireEventType: ptrStr("rule-fired"), Message: ptrStr("Off"), BindSystem: "room",
				ComponentRead: all, SystemRead: all, SystemUpdate: all, VariableRead: all}, all); err != nil {
				t.Fatal(err)
			}
			var room string
			if err := gw.ExportSystemIDByName(ctx, "room", &room); err != nil {
				t.Fatal(err)
			}
			return func() error { return gw.ExportEvaluateSystem(ctx, room) }
		},
	})
	read := false
	for sql, large := range r.Large.Costs {
		// The one statement that returns values set by hand.
		if !strings.Contains(sql, "h.value #>>") {
			continue
		}
		read = true
		if small := r.Small.Costs[sql]; large.Read > 2*small.Read+100 {
			t.Errorf("reads %d rows with %d values set by hand and %d with %d, want no growth: %s\n%s",
				small.Read, r.Small.Items, large.Read, r.Large.Items, sql, large.Plan)
		}
	}
	if !read {
		t.Error("the evaluation did not read the values set by hand")
	}
}

// So does a tick, evaluating a reading that arrives under the value set by hand.
func TestQueryCostOfATickOverAValueSetByHandManyTimes(t *testing.T) {
	t.Parallel()
	r := querycost.Check(t, querycost.Path{
		Name:         "evaluate a reading of a property set by hand many times",
		LogEveryPlan: true,
		// Items is the values tv has had of each kind.
		Items: 2000,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := handSetRack(t, db, items)
			var tv string
			if err := db.Conn.QueryRow(ctx, `select id::text from component where name = 'tv'`).Scan(&tv); err != nil {
				t.Fatal(err)
			}
			gw.SetWaker(&dropWaker{})
			if err := gw.InsertPropertySamples(ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component",
				OwnerID: tv, Key: "power-state", Value: "off", Source: "feed", TS: time.Now().UTC()}}); err != nil {
				t.Fatal(err)
			}
			time.Sleep(1100 * time.Millisecond)
			return func() error { return gw.EventTick(ctx) }
		},
	})
	read := false
	for sql, large := range r.Large.Costs {
		// The one statement that returns values set by hand.
		if !strings.Contains(sql, "h.value #>>") {
			continue
		}
		read = true
		if small := r.Small.Costs[sql]; large.Read > 2*small.Read+100 {
			t.Errorf("reads %d rows with %d values set by hand and %d with %d, want no growth: %s\n%s",
				small.Read, r.Small.Items, large.Read, r.Large.Items, sql, large.Plan)
		}
	}
	if !read {
		t.Error("the tick did not read the values set by hand")
	}
}
