package storage_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A component event rule reads a value of another component through a
// relationship (#3634): the current the outlet a display is on draws, though
// the PDU is what reports it.

// drawsNothing is the rule these tests read through: a display that says it is
// on while its outlet draws almost nothing.
const drawsNothing = "draws-nothing"

// drawFire is drawsNothing's fire criteria.
const drawFire = `value == "on" && upstream.power["outlet-current"] < 0.2`

// drawRig is a portRig with drawsNothing bound to every component, with no
// sustain, so each evaluation shows at once. Their product declares power-state,
// so a binding of their own fits. server-1 and amp-1 stand in for
// two PDUs.
type drawRig struct{ *portRig }

func newDrawRig(t *testing.T) *drawRig {
	t.Helper()
	r := &drawRig{newPortRig(t)}
	mustExec(t, r.conn, `insert into product_property (product_id, property_type_id)
		select c.product_id, p.id from component c, property_type p where c.name = 'display-1' and p.name = 'power-state' on conflict do nothing`)
	r.rule(t, drawsNothing, drawFire)
	return r
}

// rule makes a rule on power-state with the fire criteria, bound everywhere.
func (r *drawRig) rule(t *testing.T, name, fire string) *storage.EventRule {
	t.Helper()
	made, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: name, SampleKey: "power-state",
		Fire: rules.Criteria{Expr: fire}, Severity: "average", FireEventType: "rule-fired"}, r.all)
	if err != nil {
		t.Fatal(err)
	}
	bindEverywhere(t, r.gw, name)
	return made
}

// draws lands what an outlet draws, in amps.
func (r *drawRig) draws(t *testing.T, pdu, outlet string, amps float64) {
	t.Helper()
	if err := insertMetrics(r.ctx, r.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: pdu,
		Key: "outlet-current", Instance: outlet, Value: amps, TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
}

// is lands a display's own power state.
func (r *drawRig) is(t *testing.T, comp, state string) {
	t.Helper()
	if err := insertProperties(r.ctx, r.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: comp,
		Key: "power-state", Value: state, TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
}

// holds reports whether the rule holds an open alarm on a component.
func (r *drawRig) holds(t *testing.T, rule, comp string) bool {
	t.Helper()
	as, err := r.gw.ListAlarms(r.ctx, comp, storage.AlarmFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range as {
		if a.RaisedByRule != nil && *a.RaisedByRule == rule {
			return true
		}
	}
	return false
}

func (r *drawRig) want(t *testing.T, comp string, want bool, why string) {
	t.Helper()
	if got := r.holds(t, drawsNothing, comp); got != want {
		t.Errorf("%s: %s alarms = %v, want %v", why, comp, got, want)
	}
}

func TestARuleReadsTheValueOfTheOutletItIsOn(t *testing.T) {
	t.Parallel()
	r := newDrawRig(t)
	relate(t, r.gw, "power", "display-1", "server-1", "3")
	relate(t, r.gw, "power", "display-2", "server-1", "4")
	r.draws(t, "server-1", "3", 0.05)
	r.draws(t, "server-1", "4", 1.4)
	for _, c := range []string{"display-1", "display-2"} {
		r.is(t, c, "on")
	}
	r.want(t, "display-1", true, "outlet 3 draws 0.05 A")
	r.want(t, "display-2", false, "outlet 4 draws 1.4 A")
}

// A component with no such relationship, or with two, has no one outlet to
// read, so the rule raises nothing there.
func TestARuleReadingAnOutletNeedsExactlyOne(t *testing.T) {
	t.Parallel()
	r := newDrawRig(t)
	r.draws(t, "server-1", "3", 0)
	r.draws(t, "amp-1", "1", 0)
	r.is(t, "display-1", "on")
	r.want(t, "display-1", false, "display-1 is on no outlet")

	relate(t, r.gw, "power", "display-2", "server-1", "3")
	relate(t, r.gw, "power", "display-2", "amp-1", "1")
	r.is(t, "display-2", "on")
	r.want(t, "display-2", false, "display-2 has two supplies, and no one of them is picked")
}

// A value that is not there yet is waited for: the rule raises nothing, and
// what it holds stays.
func TestARuleWaitsForTheUpstreamsFirstValue(t *testing.T) {
	t.Parallel()
	r := newDrawRig(t)
	relate(t, r.gw, "power", "display-1", "server-1", "3")
	r.draws(t, "server-1", "4", 0)
	r.is(t, "display-1", "on")
	r.want(t, "display-1", false, "outlet 3 has no value, though outlet 4 does")
}

// A connection reads as a power relationship does, at the port it is on, and a
// property reads as a metric does, by its own type.
func TestARuleReadsTheLinkOfTheSwitchPortItIsOn(t *testing.T) {
	t.Parallel()
	r := newDrawRig(t)
	r.rule(t, "on-a-dead-port", `value == "on" && upstream.connection["link-state"] == "down"`)
	for comp, port := range map[string]string{"display-1": "ge1", "display-2": "ge2"} {
		unrelate(t, r.gw, "connection", comp, "switch-1") // the fixture's, on no port
		relate(t, r.gw, "connection", comp, "switch-1", port)
	}
	r.link(t, "ge1", "down")
	r.link(t, "ge2", "up")
	r.is(t, "display-1", "on")
	r.is(t, "display-2", "on")
	if !r.holds(t, "on-a-dead-port", "display-1") {
		t.Error("display-1 is on a port that is down, and raised nothing")
	}
	if r.holds(t, "on-a-dead-port", "display-2") {
		t.Error("display-2 is on a port that is up, and alarms")
	}
}

// What a rule reads through a relationship is checked when it is saved: the
// type, and the key, on the rule and on a binding's own criteria.
func TestSavingARuleChecksWhatItReadsThroughARelationship(t *testing.T) {
	t.Parallel()
	r := newDrawRig(t)
	all := scope.Set{All: true}
	for name, c := range map[string]struct{ fire, want string }{
		"a type that is none":      {`upstream.powr["outlet-current"] < 1`, "powr"},
		"a type not read through":  {`upstream.signal["outlet-current"] < 1`, "signal"},
		"a key that is none":       {`upstream.power["outlet-curent"] < 1`, `"outlet-curent" is not a registered property or metric`},
		"the health of a PDU":      {`upstream.power["health"] == "ok"`, `"health"`},
		"a number read as a text":  {`upstream.power["outlet-current"] == "low"`, "mismatched types"},
		"a key that is no literal": {`upstream.power[key] == 1`, "upstream"},
	} {
		_, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "refused", SampleKey: "power-state",
			Fire: rules.Criteria{Expr: c.fire}, FireEventType: "rule-fired"}, all)
		var at *rules.CriteriaError
		if !errors.Is(err, storage.ErrEventRuleInvalid) || !errors.As(err, &at) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want a refusal of the criteria naming %q", name, err, c.want)
		}
	}
	typo := rules.Criteria{Expr: `upstream.power["outlet-curent"] < 1`}
	if _, err := r.gw.UpdateEventRule(r.ctx, "", drawsNothing, storage.EventRulePatch{Fire: &typo}, all); !errors.Is(err, storage.ErrEventRuleInvalid) {
		t.Errorf("an edit to a key that is none: %v, want a refusal", err)
	}
	if _, err := r.gw.CreateEventRuleBinding(r.ctx, "", drawsNothing, storage.EventRuleBindingSpec{Component: "display-1",
		Overrides: storage.EventRuleOverrides{Fire: &typo}, VariableRead: all}, all, all); !errors.Is(err, storage.ErrEventRuleBindingInvalid) {
		t.Errorf("a binding reading a key that is none: %v, want a refusal", err)
	}
}

// A binding's own criteria read through a relationship though its rule's do
// not, on create and on edit, and an edit that stops reading stops the read.
func TestABindingsOwnCriteriaReadThroughARelationship(t *testing.T) {
	t.Parallel()
	r := newDrawRig(t)
	all := scope.Set{All: true}
	relate(t, r.gw, "power", "display-1", "server-1", "3")
	r.draws(t, "server-1", "3", 0.05)
	r.is(t, "display-1", "on")
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "never", SampleKey: "power-state",
		Fire: rules.Criteria{Expr: `value == "nothing says this"`}, Severity: "average", FireEventType: "rule-fired"}, all); err != nil {
		t.Fatal(err)
	}
	fire := rules.Criteria{Expr: drawFire}
	b, err := r.gw.CreateEventRuleBinding(r.ctx, "", "never", storage.EventRuleBindingSpec{Component: "display-1",
		Overrides: storage.EventRuleOverrides{Fire: &fire}, VariableRead: all}, all, all)
	if err != nil {
		t.Fatal(err)
	}
	if !r.holds(t, "never", "display-1") {
		t.Fatal("the binding's criteria hold for display-1's outlet, and raised nothing")
	}
	high := rules.Criteria{Expr: `upstream.power["outlet-current"] > 10`}
	if _, err := r.gw.UpdateEventRuleBinding(r.ctx, "", "never", b.ID, storage.EventRuleBindingPatch{
		Fire: storage.PatchField[rules.Criteria]{Set: true, Value: &high}, VariableRead: all}, all, all); err != nil {
		t.Fatal(err)
	}
	if r.holds(t, "never", "display-1") {
		t.Error("the binding's new criteria do not hold, and the alarm stays")
	}
}
