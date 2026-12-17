package storage_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The shipped outlet rule (#3634): an outlet that powers a component and reads
// off raises one alarm on the PDU, named for the outlet, and it is the root of
// the alarms on what the outlet powers.

// outletReads lands one reading of an outlet's state on comp.
func (r *portRig) outletReads(t *testing.T, comp, outlet, value string) {
	t.Helper()
	if err := insertProperties(r.ctx, r.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: comp,
		Key: storage.OutletStateKey, Instance: outlet, Value: value, TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
}

// outletAlarms is comp's open outlet alarms, each as its outlet and id.
func (r *portRig) outletAlarms(t *testing.T, comp string) map[string]string {
	t.Helper()
	as, err := r.gw.ListAlarms(r.ctx, comp, storage.AlarmFilter{})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, a := range as {
		if a.RaisedByRule != nil && *a.RaisedByRule == storage.OutletRule {
			out[a.Instance()] = a.ID
		}
	}
	return out
}

func TestAnOutletThatIsOffIsTheRootOfWhatItPowers(t *testing.T) {
	t.Parallel()
	r := newPortRig(t)
	// server-1 stands in for the PDU: nothing else here relies on it but by signal.
	relate(t, r.gw, "power", "speaker-1", "server-1", "3")
	relate(t, r.gw, "power", "display-2", "server-1", "4")

	r.outletReads(t, "server-1", "5", "off")
	r.elapse(t)
	if got := r.outletAlarms(t, "server-1"); len(got) != 0 {
		t.Fatalf("outlet 5 is off and powers nothing, and raised %v", got)
	}

	r.outletReads(t, "server-1", "3", "off")
	r.elapse(t)
	got := r.outletAlarms(t, "server-1")
	if len(got) != 1 || got["3"] == "" {
		t.Fatalf("outlet 3 off with speaker-1 on it raised %v, want one alarm about outlet 3", got)
	}
	if a := r.alarm(t, "speaker-1", r.down(t, "speaker-1").ID); a.RootAlarmID != got["3"] {
		t.Errorf("speaker-1's root = %q, want outlet 3's alarm %s", a.RootAlarmID, got["3"])
	}
	if a := r.alarm(t, "display-2", r.down(t, "display-2").ID); a.RootAlarmID != "" {
		t.Errorf("display-2 is on outlet 4, and names %q as its root", a.RootAlarmID)
	}

	r.outletReads(t, "server-1", "3", "on")
	if got := r.outletAlarms(t, "server-1"); len(got) != 0 {
		t.Errorf("outlet 3 is on again and left %v open", got)
	}
}

// A component plugged into an outlet that is already off raises the alarm, and
// one taken off it clears the alarm: the write evaluates the rule, since no new
// reading comes while the outlet stays off.
func TestTheOutletRuleFollowsItsRelationship(t *testing.T) {
	t.Parallel()
	r := newPortRig(t)
	r.outletReads(t, "server-1", "3", "off")
	relate(t, r.gw, "power", "speaker-1", "server-1", "3")
	r.elapse(t)
	if got := r.outletAlarms(t, "server-1"); len(got) != 1 || got["3"] == "" {
		t.Fatalf("speaker-1 was put on outlet 3 while it was off: alarms %v, want one about outlet 3", got)
	}
	unrelate(t, r.gw, "power", "speaker-1", "server-1")
	if got := r.outletAlarms(t, "server-1"); len(got) != 0 {
		t.Errorf("outlet 3 powers nothing any more, and %v stay open", got)
	}
}

// A planned power cycle raises nothing: while the command runs, the outlet it
// cut is off on purpose. The hold is for that outlet and that cut alone. It is
// over once the outlet reads on again, and an outlet that never comes back
// alarms once the command's hold has passed.
func TestAPlannedPowerCycleHoldsTheOutletAlarm(t *testing.T) {
	t.Parallel()
	for name, issue := range map[string]func(t *testing.T, r *powerRig){
		"asked of the display": func(t *testing.T, r *powerRig) { r.cycle(t) },
		"asked of the PDU": func(t *testing.T, r *powerRig) {
			if _, err := r.gw.IssueCommand(r.ctx, r.actor, "component", "pdu-1", "set-outlet", "", nil, json.RawMessage(`{"outlet": 3, "state": "reboot"}`)); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newPowerRig(t, pduPower, "display-2")
			r.listed(t, "3", r.now(t))
			r.power(t, "pdu-1", "4", "display-2", "")
			all := scope.Set{All: true}
			if _, err := r.gw.CreateEventRuleBinding(r.ctx, "", storage.OutletRule, storage.EventRuleBindingSpec{Component: "pdu-1", VariableRead: all}, all, all); err != nil {
				t.Fatal(err)
			}
			reads := func(outlet, value string) {
				t.Helper()
				if err := insertProperties(r.ctx, r.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.up,
					Key: storage.OutletStateKey, Instance: outlet, Value: value, TS: time.Now().UTC()}}); err != nil {
					t.Fatal(err)
				}
			}
			alarms := func(outlet string, after time.Duration) int {
				t.Helper()
				if err := r.gw.SweepEventRules(r.ctx, time.Now().Add(after)); err != nil {
					t.Fatal(err)
				}
				return r.count(t, `select count(*) from alarm a join component_event_rule er on er.id = a.raised_by_rule_id
					where er.name = $1 and a.cleared_at is null and a.dedup_key like '%' || $2`, storage.OutletRule, outlet)
			}
			issue(t, r)
			if d := r.pull(t, "outpost-a"); len(d) != 1 {
				t.Fatalf("the PDU's outpost pulled %d commands, want the cut", len(d))
			}
			r.exec(t, `update command set executed_at = now()`)
			reads("3", "off")
			reads("4", "off")
			if n := alarms("3", time.Minute); n != 0 {
				t.Fatalf("outlet 3 raised %d alarms while the cycle had it off, want none", n)
			}
			if n := alarms("4", time.Minute); n != 1 {
				t.Errorf("outlet 4, which nobody cut, holds %d alarms, want 1", n)
			}
			reads("3", "on")
			reads("3", "off")
			if n := alarms("3", time.Minute); n != 1 {
				t.Errorf("outlet 3 went off again by itself after the cycle: %d alarms, want 1", n)
			}
		})
	}
}

// An outlet that a cycle cut and that never comes back alarms once the
// command's hold has passed.
func TestAnOutletThatNeverComesBackAlarmsAfterTheHold(t *testing.T) {
	t.Parallel()
	r := newPowerRig(t, pduPower)
	r.listed(t, "3", r.now(t))
	all := scope.Set{All: true}
	if _, err := r.gw.CreateEventRuleBinding(r.ctx, "", storage.OutletRule, storage.EventRuleBindingSpec{Component: "pdu-1", VariableRead: all}, all, all); err != nil {
		t.Fatal(err)
	}
	r.cycle(t)
	r.pull(t, "outpost-a")
	if err := insertProperties(r.ctx, r.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.up,
		Key: storage.OutletStateKey, Instance: "3", Value: "off", TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	open := func(after time.Duration) int {
		t.Helper()
		if err := r.gw.SweepEventRules(r.ctx, time.Now().Add(after)); err != nil {
			t.Fatal(err)
		}
		return r.count(t, `select count(*) from alarm a join component_event_rule er on er.id = a.raised_by_rule_id where er.name = $1 and a.cleared_at is null`, storage.OutletRule)
	}
	if n := open(4 * time.Minute); n != 0 {
		t.Errorf("inside the hold outlet 3 holds %d alarms, want none", n)
	}
	if n := open(6 * time.Minute); n != 1 {
		t.Errorf("past the hold with outlet 3 still off: %d alarms, want 1", n)
	}
}

// A rule on a display that reads its outlet's current through its power
// relationship is held while a planned power cycle has that outlet off, as the
// outlet rule on the PDU is: the display's outlet drawing nothing is what the
// cycle does. Once the outlet reads on again the hold is over, and an outlet
// still drawing nothing fires.
func TestAPlannedPowerCycleHoldsARuleThatReadsTheOutlet(t *testing.T) {
	t.Parallel()
	r := newPowerRig(t, pduPower)
	r.listed(t, "3", r.now(t))
	all := scope.Set{All: true}
	r.exec(t, `insert into product_property (product_id, property_type_id)
		select c.product_id, p.id from component c, property_type p where c.name = 'display-1' and p.name = 'power-state' on conflict do nothing`)
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "draws-nothing", SampleKey: "power-state",
		Fire: rules.Criteria{Expr: `value == "on" && upstream.power["outlet-current"] < 0.2`}, Severity: "average",
		FireEventType: "rule-fired", ComponentRead: all}, all); err != nil {
		t.Fatal(err)
	}
	bindEverywhere(t, r.gw, "draws-nothing")
	draws := func(amps float64) {
		t.Helper()
		if err := insertMetrics(r.ctx, r.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.up,
			Key: "outlet-current", Instance: "3", Value: amps, TS: time.Now().UTC()}}); err != nil {
			t.Fatal(err)
		}
	}
	alarms := func() int {
		t.Helper()
		if err := r.gw.SweepEventRules(r.ctx, time.Now().Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		return r.count(t, `select count(*) from alarm a join component_event_rule er on er.id = a.raised_by_rule_id
			where er.name = 'draws-nothing' and a.cleared_at is null`)
	}
	draws(2)
	if err := insertProperties(r.ctx, r.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.down,
		Key: "power-state", Value: "on", TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	if n := alarms(); n != 0 {
		t.Fatalf("the outlet draws 2 A: %d alarms, want none", n)
	}
	r.cycle(t)
	r.pull(t, "outpost-a")
	r.exec(t, `update command set executed_at = now()`)
	draws(0)
	if n := alarms(); n != 0 {
		t.Errorf("the planned cycle has the outlet off: %d alarms, want none", n)
	}
	if err := insertProperties(r.ctx, r.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.up,
		Key: storage.OutletStateKey, Instance: "3", Value: "on", TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	draws(0)
	if n := alarms(); n != 1 {
		t.Errorf("the outlet is back on and still draws nothing: %d alarms, want 1", n)
	}
}

// A cut asked of the PDU holds the outlet alarm whichever way the command
// spells the outlet: set-outlet types it an integer, which 3.0 and 30e-1 are,
// and the PDU switches outlet 3 for each.
func TestAPlannedCycleHoldsTheOutletAlarmHoweverTheOutletIsSpelled(t *testing.T) {
	t.Parallel()
	for _, spelling := range []string{"3", "3.0", "30e-1"} {
		t.Run(spelling, func(t *testing.T) {
			t.Parallel()
			r := newPowerRig(t, pduPower, "display-2")
			r.listed(t, "3", r.now(t))
			all := scope.Set{All: true}
			if _, err := r.gw.CreateEventRuleBinding(r.ctx, "", storage.OutletRule, storage.EventRuleBindingSpec{Component: "pdu-1", VariableRead: all}, all, all); err != nil {
				t.Fatal(err)
			}
			if _, err := r.gw.IssueCommand(r.ctx, r.actor, "component", "pdu-1", "set-outlet", "", nil, json.RawMessage(`{"outlet": `+spelling+`, "state": "reboot"}`)); err != nil {
				t.Fatal(err)
			}
			r.pull(t, "outpost-a")
			r.exec(t, `update command set executed_at = now()`)
			if err := insertProperties(r.ctx, r.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.up,
				Key: storage.OutletStateKey, Instance: "3", Value: "off", TS: time.Now().UTC()}}); err != nil {
				t.Fatal(err)
			}
			if err := r.gw.SweepEventRules(r.ctx, time.Now().Add(time.Minute)); err != nil {
				t.Fatal(err)
			}
			if n := r.count(t, `select count(*) from alarm a join component_event_rule er on er.id = a.raised_by_rule_id
				where er.name = $1 and a.cleared_at is null`, storage.OutletRule); n != 0 {
				t.Errorf("outlet spelled %s: the planned cycle raised %d outlet alarms, want none", spelling, n)
			}
		})
	}
}
