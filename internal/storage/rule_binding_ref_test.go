package storage_test

import (
	"errors"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A binding named by its point, component:<name>, resolves the component as a
// create names it (#3329): in the caller's read, refusing a name two readable
// components share, and then the binding by the resolved id. Two components
// named e-1, one on each campus, each carry a binding of the event rule and of
// the calc rule: an all-scope read is told the name is ambiguous, a read of
// the west campus reaches the west one's, and its delete leaves the east's.
func TestABindingNamedByItsComponentResolvesInTheReadScope(t *testing.T) {
	t.Parallel()
	r := newVarRig(t)
	west, p := "west", r.p.Name
	w, err := r.f.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "e-1", ProductName: &p, LocationName: &west},
		r.f.all, r.f.all, r.f.all, r.f.all, r.f.all)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, r.f.conn, `insert into endpoint (name, transport, component, params) values ('icmp', 'icmp', $1::uuid, '{}'::jsonb)`, w.ID)
	var westID, eastID string
	if err := r.f.conn.QueryRow(r.ctx, `select id::text from location where name = 'west'`).Scan(&westID); err != nil {
		t.Fatal(err)
	}
	if err := r.f.conn.QueryRow(r.ctx, `select id::text from component where name = 'e-1' and id <> $1::uuid`, w.ID).Scan(&eastID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.f.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "rtt-doubled", DataType: "float"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.f.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{Name: "rtt-doubled", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "r", Key: "icmp-rtt-avg"}}, Reduce: rules.CalcReduce{Expr: "avg(r) * 2"}, OutputKey: "rtt-doubled"}, r.f.all); err != nil {
		t.Fatal(err)
	}
	high := "high"
	// The east's first, so a resolve by name alone would meet it first.
	for _, id := range []string{eastID, w.ID} {
		if _, err := r.f.gw.CreateEventRuleBinding(r.ctx, "", "rtt-high", storage.EventRuleBindingSpec{Component: id,
			Overrides: storage.EventRuleOverrides{Severity: &high}, VariableRead: r.f.all}, r.f.all, r.f.all); err != nil {
			t.Fatal(err)
		}
		if _, err := r.f.gw.CreateCalcRuleBinding(r.ctx, "", "component", "rtt-doubled",
			storage.CalcRuleBindingSpec{CalcRulePoint: storage.CalcRulePoint{Component: id}}, r.f.all, r.f.all, r.f.all); err != nil {
			t.Fatal(err)
		}
	}
	var ambig *storage.ErrAmbiguousName
	if _, err := r.f.gw.GetEventRuleBinding(r.ctx, "rtt-high", "component:e-1", r.f.all); !errors.As(err, &ambig) {
		t.Errorf("an event rule binding by a name two components share: %v, want it refused as ambiguous", err)
	}
	if _, err := r.f.gw.GetCalcRuleBinding(r.ctx, "component", "rtt-doubled", "component:e-1", r.f.all); !errors.As(err, &ambig) {
		t.Errorf("a calc rule binding by a name two components share: %v, want it refused as ambiguous", err)
	}
	westRead, westWrite := scope.Set{LocationIDs: []string{westID}}, scope.Set{IDs: []string{w.ID}}
	b, err := r.f.gw.GetEventRuleBinding(r.ctx, "rtt-high", "component:e-1", westRead)
	if err != nil || b.ComponentID != w.ID {
		t.Fatalf("the west reader's event rule binding on e-1: %+v, %v, want the west one's", b, err)
	}
	cb, err := r.f.gw.GetCalcRuleBinding(r.ctx, "component", "rtt-doubled", "component:e-1", westRead)
	if err != nil || cb.PointID != w.ID {
		t.Fatalf("the west reader's calc rule binding on e-1: %+v, %v, want the west one's", cb, err)
	}
	if err := r.f.gw.DeleteEventRuleBinding(r.ctx, "", "rtt-high", "component:e-1", westRead, westWrite); err != nil {
		t.Fatal(err)
	}
	if err := r.f.gw.DeleteCalcRuleBinding(r.ctx, "", "component", "rtt-doubled", "component:e-1", westRead, westWrite); err != nil {
		t.Fatal(err)
	}
	for table, rule := range map[string]string{"component_event_rule_binding": "component_event_rule", "component_calc_rule_binding": "component_calc_rule"} {
		var left string
		want := eastID
		if err := r.f.conn.QueryRow(r.ctx, `select string_agg(b.component_id::text, ',') from `+table+` b join `+rule+` x on x.id = b.rule_id
			where b.component_id is not null and x.name in ('rtt-high', 'rtt-doubled')`).Scan(&left); err != nil {
			t.Fatal(err)
		}
		if left != want {
			t.Errorf("%s: component bindings left on %s, want the east e-1's alone (%s)", table, left, want)
		}
	}
}
