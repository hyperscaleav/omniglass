package storage_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycount"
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
		Fire: rules.Criteria{Expr: fire}, Severity: "average", FireEventType: "rule-fired", ComponentRead: r.all}, r.all)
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
	// Waiting is not clearing: an alarm the rule raised stays while the outlet
	// it now reads has no value.
	r.draws(t, "server-1", "3", 0)
	r.want(t, "display-1", true, "outlet 3 draws nothing")
	r.gw.EventKicks() // one pass sees the move whole
	unrelate(t, r.gw, "power", "display-1", "server-1")
	relate(t, r.gw, "power", "display-1", "server-1", "5")
	r.is(t, "display-1", "on")
	if err := r.gw.EventTick(r.ctx); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := r.conn.QueryRow(r.ctx, `select count(*) from component_event_due`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("marks left after the pass: %d (%v)", left, err)
	}
	r.want(t, "display-1", true, "outlet 5 has no value yet: the rule waits and the alarm stays")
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
			Fire: rules.Criteria{Expr: c.fire}, FireEventType: "rule-fired", ComponentRead: all}, all)
		var at *rules.CriteriaError
		if !errors.Is(err, storage.ErrEventRuleInvalid) || !errors.As(err, &at) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want a refusal of the criteria naming %q", name, err, c.want)
		}
	}
	typo := rules.Criteria{Expr: `upstream.power["outlet-curent"] < 1`}
	if _, err := r.gw.UpdateEventRule(r.ctx, "", drawsNothing, storage.EventRulePatch{Fire: &typo, ComponentRead: all}, all); !errors.Is(err, storage.ErrEventRuleInvalid) {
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

// A new value on the PDU evaluates the rule on what that outlet powers, though
// nothing new came from the display.
func TestANewValueOnTheOutletEvaluatesWhatItPowers(t *testing.T) {
	t.Parallel()
	r := newDrawRig(t)
	relate(t, r.gw, "power", "display-1", "server-1", "3")
	relate(t, r.gw, "power", "display-2", "server-1", "4")
	r.is(t, "display-1", "on")
	r.is(t, "display-2", "on")
	r.draws(t, "server-1", "3", 1.2)
	r.draws(t, "server-1", "4", 1.2)
	r.want(t, "display-1", false, "outlet 3 draws 1.2 A")
	r.draws(t, "server-1", "3", 0.01)
	r.want(t, "display-1", true, "outlet 3 fell to 0.01 A")
	r.want(t, "display-2", false, "outlet 4 still draws 1.2 A")
	r.draws(t, "server-1", "3", 1.1)
	r.want(t, "display-1", false, "outlet 3 draws again")
}

// Only what the changed outlet powers is marked, only for rules that read it,
// and a reading with the value it had marks nothing.
func TestALandingMarksOnlyWhatReadsTheChangedOutlet(t *testing.T) {
	t.Parallel()
	r := newDrawRig(t)
	relate(t, r.gw, "power", "display-1", "server-1", "3")
	relate(t, r.gw, "power", "display-2", "server-1", "4")
	relate(t, r.gw, "power", "decoder-1", "amp-1", "3")
	r.draws(t, "server-1", "3", 1.2)
	r.draws(t, "server-1", "4", 1.2)
	for _, c := range []string{"display-1", "display-2", "decoder-1"} {
		r.is(t, c, "on")
	}
	r.gw.EventKicks() // the test runs the passes from here
	marked := func() string {
		t.Helper()
		var got string
		if err := r.conn.QueryRow(r.ctx, `select coalesce(string_agg(c.name || ' ' || d.key, ', ' order by c.name), '')
			from component_event_due d join component c on c.id = d.component_id where d.upstream_moved`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	r.draws(t, "server-1", "3", 1.2)
	if got := marked(); got != "" {
		t.Errorf("a reading with the value before it marked %q, want nothing", got)
	}
	r.draws(t, "server-1", "3", 0.1)
	if got := marked(); got != "display-1 power-state" {
		t.Errorf("a new value on outlet 3 marked %q, want display-1's power-state alone", got)
	}
	r.want(t, "display-1", false, "no pass has run")
	if err := r.gw.EventTick(r.ctx); err != nil {
		t.Fatal(err)
	}
	r.want(t, "display-1", true, "the pass read outlet 3 at 0.1 A")
	if got := marked(); got != "" {
		t.Errorf("the pass left %q marked", got)
	}
}

// A landing pays for readers only when a rule reads what it lands: a batch none
// reads runs the statements it ran before, and one that is read runs a single
// read for all its outlets, and one write of the marks.
func TestALandingNoRuleReadsThroughRunsNoMoreStatements(t *testing.T) {
	t.Parallel()
	r := newPortRig(t)
	relate(t, r.gw, "power", "display-1", "server-1", "3")
	relate(t, r.gw, "power", "display-2", "server-1", "4")
	d := &drawRig{r}
	d.is(t, "display-1", "on")
	d.is(t, "display-2", "on")
	counter := querycount.New()
	lander, err := storage.NewPG(r.ctx, r.dsn, storage.WithQueryTracer(counter))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lander.Close)
	lander.EventKicks() // the landing alone, no pass after it
	at := time.Now().UTC().Add(-time.Minute)
	var pdu string
	if err := r.conn.QueryRow(r.ctx, `select id::text from component where name = 'server-1'`).Scan(&pdu); err != nil {
		t.Fatal(err)
	}
	land := func(amps float64) (all, readers int) {
		t.Helper()
		at = at.Add(time.Second)
		w := storage.PushWriter()
		var ms []storage.MetricSampleWrite
		for _, outlet := range []string{"1", "2", "3", "4"} {
			ms = append(ms, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: pdu, Key: "outlet-current", Instance: outlet, Value: amps, Source: "poll", TS: at})
		}
		counter.Reset()
		res, err := lander.LandBatch(r.ctx, storage.IngestBatch{BatchID: fmt.Sprintf("draws-%v", amps), Writer: w,
			Groups: []storage.IngestGroup{{Writer: w, Metrics: ms}}})
		if err != nil || !res.Landed || len(res.Refused) != 0 {
			t.Fatalf("land: %+v, %v", res, err)
		}
		for _, s := range counter.Statements() {
			if strings.Contains(s, "with landed as") {
				readers++
			}
		}
		return len(counter.Statements()), readers
	}
	land(1.2) // makes the series and warms what the server caches
	before, n := land(1.1)
	if n != 0 {
		t.Errorf("with no rule reading through a relationship, a landing looked for readers %d times", n)
	}
	d.rule(t, drawsNothing, drawFire)
	after, n := land(1.0)
	if n != 1 {
		t.Errorf("a landing of four outlets that are read looked for readers %d times, want once", n)
	}
	// The read, two settings it runs with, and the write of the marks.
	if after != before+4 {
		t.Errorf("a landing that is read ran %d statements and one that is not ran %d, want four more", after, before)
	}
}

// The mark is in the database, so a pass on another server, which evaluated the
// display's last reading itself, evaluates it again.
func TestAnotherServerEvaluatesTheMark(t *testing.T) {
	t.Parallel()
	r := newDrawRig(t)
	relate(t, r.gw, "power", "display-1", "server-1", "3")
	r.draws(t, "server-1", "3", 1.2)
	r.is(t, "display-1", "on")
	lander, err := storage.NewPG(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lander.Close)
	lander.EventKicks() // it never runs a pass
	if err := insertMetrics(r.ctx, lander, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: "server-1",
		Key: "outlet-current", Instance: "3", Value: 0.1, TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	r.want(t, "display-1", false, "no pass has run")
	if err := r.gw.EventTick(r.ctx); err != nil {
		t.Fatal(err)
	}
	r.want(t, "display-1", true, "the server that evaluates display-1 read the mark")
}

// A relationship made, moved or ended evaluates the rule on its downstream.
func TestMovingADisplayToAnotherOutletReadsTheNewOne(t *testing.T) {
	t.Parallel()
	r := newDrawRig(t)
	r.draws(t, "server-1", "3", 0.01)
	r.draws(t, "server-1", "4", 1.5)
	r.is(t, "display-1", "on")
	relate(t, r.gw, "power", "display-1", "server-1", "3")
	r.want(t, "display-1", true, "it was put on outlet 3, which draws nothing")
	unrelate(t, r.gw, "power", "display-1", "server-1")
	r.want(t, "display-1", false, "it is on no outlet")
	relate(t, r.gw, "power", "display-1", "server-1", "4")
	r.want(t, "display-1", false, "it is on outlet 4, which draws 1.5 A")

	r.draws(t, "server-1", "3", 0.02)
	r.want(t, "display-1", false, "it left outlet 3, whose value is read no more")
	r.draws(t, "server-1", "4", 0.02)
	r.want(t, "display-1", true, "outlet 4 fell to 0.02 A")

	// A second supply: no one of them is picked, and the alarm ends.
	second := relate(t, r.gw, "power", "display-1", "amp-1", "1")
	r.want(t, "display-1", false, "it has two supplies")
	if err := r.gw.EndRelationship(r.ctx, "", second.ID, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	r.want(t, "display-1", true, "it is on outlet 4 alone again")
}

// Deleting the PDU ends what the rule read, so what it held on the display
// clears.
func TestDeletingTheUpstreamEndsTheRead(t *testing.T) {
	t.Parallel()
	r := newDrawRig(t)
	relate(t, r.gw, "power", "display-1", "amp-1", "1")
	r.draws(t, "amp-1", "1", 0.01)
	r.is(t, "display-1", "on")
	r.want(t, "display-1", true, "outlet 1 draws nothing")
	if err := r.gw.DeleteComponent(r.ctx, "", "amp-1", r.all, r.all); err != nil {
		t.Fatal(err)
	}
	r.want(t, "display-1", false, "its PDU is gone")
}

// A rule that could fire on the display's own value alone, with the outlet's
// current read beside it under ||, is refused when it is saved: a second power
// supply would make it clear, and so clear a real alarm.
func TestARuleThatFiresWithoutItsUpstreamIsRefused(t *testing.T) {
	t.Parallel()
	r := newDrawRig(t)
	_, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "off-or-overdraw", SampleKey: "power-state",
		Fire: rules.Criteria{Expr: `value == "off" || upstream.power["outlet-current"] > 5`}, Severity: "average", FireEventType: "rule-fired",
		ComponentRead: r.all}, r.all)
	if !errors.Is(err, storage.ErrEventRuleInvalid) || !strings.Contains(err.Error(), "&&") {
		t.Errorf("a rule reading the outlet under || was saved, or refused for another reason: %v", err)
	}
}

// A rule that reads a value through a relationship can read any component, and
// which one changes whenever the relationship does, so writing one takes an
// all-scope component read. A check of today's upstream would go stale.
func TestARuleReadingThroughARelationshipTakesAnAllScopeRead(t *testing.T) {
	t.Parallel()
	r := newDrawRig(t)
	narrow := scope.Set{IDs: []string{r.comps["display-1"]}}
	spec := storage.EventRuleSpec{Name: "reads-a-pdu", SampleKey: "power-state", Fire: rules.Criteria{Expr: drawFire},
		Severity: "average", FireEventType: "rule-fired", ComponentRead: narrow}
	if _, err := r.gw.CreateEventRule(r.ctx, "", spec, r.all); !errors.Is(err, storage.ErrCriteriaUpstreamForbidden) {
		t.Errorf("a rule reading a PDU, saved under a narrow read: %v, want forbidden", err)
	}
	reads := rules.Criteria{Expr: drawFire}
	if _, err := r.gw.UpdateEventRule(r.ctx, "", drawsNothing, storage.EventRulePatch{Fire: &reads, ComponentRead: narrow}, r.all); err != nil {
		t.Errorf("an edit that leaves the criteria as they are: %v, want it saved", err)
	}
	other := rules.Criteria{Expr: `value == "on" && upstream.power["outlet-current"] < 0.3`}
	if _, err := r.gw.UpdateEventRule(r.ctx, "", drawsNothing, storage.EventRulePatch{Fire: &other, ComponentRead: narrow}, r.all); !errors.Is(err, storage.ErrCriteriaUpstreamForbidden) {
		t.Errorf("an edit of the criteria under a narrow read: %v, want forbidden", err)
	}
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "own-only", SampleKey: "power-state",
		Fire: rules.Criteria{Expr: `value == "off"`}, Severity: "average", FireEventType: "rule-fired", ComponentRead: narrow}, r.all); err != nil {
		t.Errorf("a rule that reads no relationship under a narrow read: %v, want it saved", err)
	}
	fire := rules.Criteria{Expr: drawFire}
	if _, err := r.gw.CreateEventRuleBinding(r.ctx, "", "own-only", storage.EventRuleBindingSpec{Component: "display-1",
		Overrides: storage.EventRuleOverrides{Fire: &fire}, VariableRead: r.all}, narrow, narrow); !errors.Is(err, storage.ErrCriteriaUpstreamForbidden) {
		t.Errorf("a binding reading a PDU by someone who reads only the display: %v, want forbidden", err)
	}
}

// Finding the rules on a landing's keys reads each rule row once, as it did
// before rules could read through relationships: what a rule reads that way is
// on its row, so the statement never looks in the read index for each rule, and
// its pages read stay near a plain read of the rules on those keys.
func TestALandingFindsItsRulesWithoutTheReadIndex(t *testing.T) {
	t.Parallel()
	r := newDrawRig(t)
	// An install with many rules of its own, on many keys.
	mustExec(t, r.conn, `insert into component_event_rule (name, sample_key, sample_lane, fire_criteria, fire_event_type_id, enabled)
		select 'op-' || g, t.name, 'metric', '{"expr":"value > 1"}', (select id from event_type where name = 'rule-fired'), true
		from generate_series(1, 2000) g cross join lateral (select name from metric_type order by md5(name || g) limit 1) t`)
	mustExec(t, r.conn, `analyze`)
	counter := querycount.New()
	lander, err := storage.NewPG(r.ctx, r.dsn, storage.WithQueryTracer(counter))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lander.Close)
	lander.EventKicks()
	if err := insertMetrics(r.ctx, lander, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: "server-1",
		Key: "outlet-current", Instance: "3", Value: 1, TS: time.Now().UTC()}, {OwnerKind: "component", OwnerID: "server-1",
		Key: "current", Value: 1, TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	var stmt string
	for _, s := range counter.Statements() {
		if strings.HasPrefix(strings.TrimSpace(s), "select exists (select 1 from component_event_rule_binding b") {
			stmt = s
		}
	}
	if stmt == "" {
		t.Fatal("the landing never read its rules")
	}
	keys := []string{"outlet-current", "current", "temperature", "endpoint-reachable", "link-state", "power-state"}
	type node struct {
		Relation string  `json:"Relation Name"`
		Loops    float64 `json:"Actual Loops"`
		Hit      int     `json:"Shared Hit Blocks"`
		Read     int     `json:"Shared Read Blocks"`
		Plans    []node  `json:"Plans"`
	}
	explain := func(sql string) (node, float64) {
		t.Helper()
		var raw []byte
		if err := r.conn.QueryRow(r.ctx, "explain (analyze, buffers, format json) "+sql, keys).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var out []struct {
			Plan     node    `json:"Plan"`
			Planning float64 `json:"Planning Time"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out[0].Plan, out[0].Planning
	}
	explain(stmt) // warm
	plan, planning := explain(stmt)
	var walk func(n node)
	walk = func(n node) {
		if n.Relation == "component_event_rule_upstream_read" {
			t.Errorf("finding the rules reads the read index (%v times)", n.Loops)
		}
		for _, c := range n.Plans {
			walk(c)
		}
	}
	walk(plan)
	// The read as it was before rules could read through a relationship: the
	// same columns, the rules found by their own key alone.
	at := strings.Index(stmt, "from (select r.*")
	if at < 0 {
		t.Fatalf("no rule source in %s", stmt)
	}
	before := strings.Replace(stmt[:at], "r.own, ", "", 1) + "from component_event_rule r where r.enabled and r.sample_key = any($1)"
	explain(before)
	plain, planningBefore := explain(before)
	pages, base := plan.Hit+plan.Read, plain.Hit+plain.Read
	t.Logf("pages read: %d, the read before %d; planning %.2f ms, before %.2f ms", pages, base, planning, planningBefore)
	if pages > base+base/4+10 {
		t.Errorf("finding the rules read %d pages, the read before %d", pages, base)
	}
	timeIt := func(sql string) time.Duration {
		start := time.Now()
		for range 200 {
			rows, err := r.conn.Query(r.ctx, sql, keys)
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next() {
			}
			rows.Close()
		}
		return time.Since(start) / 200
	}
	timeIt(stmt)
	t.Logf("time per read: %v, before %v", timeIt(stmt), timeIt(before))
}

// A key a rule reads through a relationship cannot be deleted from the catalog:
// the rule would no longer compile.
func TestAKeyARuleReadsThroughARelationshipIsNotDeleted(t *testing.T) {
	t.Parallel()
	r := newDrawRig(t)
	if _, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "outlet-volts", DataType: "float"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.CreatePropertyType(r.ctx, "", storage.PropertyTypeSpec{Name: "outlet-mode", DataType: "string"}); err != nil {
		t.Fatal(err)
	}
	r.rule(t, "low-volts", `value == "on" && upstream.power["outlet-volts"] < 100`)
	r.rule(t, "outlet-mode-off", `value == "on" && upstream.power["outlet-mode"] == "off"`)
	var inUse *storage.UpstreamKeyInUseError
	if err := r.gw.DeleteMetricType(r.ctx, "", "outlet-volts"); !errors.As(err, &inUse) || !strings.Contains(err.Error(), "low-volts") {
		t.Errorf("deleting a metric a rule reads through a relationship: %v, want it refused naming the rule", err)
	}
	if err := r.gw.DeletePropertyType(r.ctx, "", "outlet-mode"); !errors.As(err, &inUse) || !strings.Contains(err.Error(), "outlet-mode-off") {
		t.Errorf("deleting a property a rule reads through a relationship: %v, want it refused naming the rule", err)
	}
	if err := r.gw.DeleteEventRule(r.ctx, "", "low-volts", r.all); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.DeleteMetricType(r.ctx, "", "outlet-volts"); err != nil {
		t.Errorf("deleting the key once no rule reads it: %v", err)
	}
}

// A mark the landing left for what reads a value can be lost (a crash between
// the commit and the pass, a pass that gave up). The minute's reconcile pass
// finds the value among the samples it reads and evaluates what reads it, as
// it does for a series' own samples.
func TestTheReconcilePassEvaluatesWhatReadsAPropertyWhoseMarkWasLost(t *testing.T) {
	t.Parallel()
	r := newDrawRig(t)
	r.rule(t, "on-a-dead-port", `value == "on" && upstream.connection["link-state"] == "down"`)
	unrelate(t, r.gw, "connection", "display-1", "switch-1")
	relate(t, r.gw, "connection", "display-1", "switch-1", "ge1")
	r.link(t, "ge1", "up")
	r.is(t, "display-1", "on")
	if r.holds(t, "on-a-dead-port", "display-1") {
		t.Fatal("an alarm before the link went down")
	}
	r.gw.EventKicks() // the test drives the passes
	// Passes that read the display's own sample, and move past it.
	st := &storage.RuleReconcileState{}
	for range 3 {
		if err := r.gw.ReconcileEventRules(r.ctx, st); err != nil {
			t.Fatal(err)
		}
	}
	r.link(t, "ge1", "down")
	mustExec(t, r.conn, `delete from component_event_due`) // the lost mark
	if r.holds(t, "on-a-dead-port", "display-1") {
		t.Fatal("the landing evaluated the display itself: the mark was never lost")
	}
	for range 2 {
		if err := r.gw.ReconcileEventRules(r.ctx, st); err != nil {
			t.Fatal(err)
		}
		if err := r.gw.EventTick(r.ctx); err != nil {
			t.Fatal(err)
		}
	}
	if !r.holds(t, "on-a-dead-port", "display-1") {
		t.Error("the port went down and its mark was lost, and the reconcile pass never evaluated the display")
	}
}

// The same on the metric lane: the outlet's current drops, and its mark is lost.
func TestTheReconcilePassEvaluatesWhatReadsAMetricWhoseMarkWasLost(t *testing.T) {
	t.Parallel()
	r := newDrawRig(t)
	relate(t, r.gw, "power", "display-1", "server-1", "3")
	r.draws(t, "server-1", "3", 2)
	r.is(t, "display-1", "on")
	r.want(t, "display-1", false, "the outlet draws 2 A")
	r.gw.EventKicks()
	st := &storage.RuleReconcileState{}
	for range 3 {
		if err := r.gw.ReconcileEventRules(r.ctx, st); err != nil {
			t.Fatal(err)
		}
	}
	r.draws(t, "server-1", "3", 0)
	mustExec(t, r.conn, `delete from component_event_due`)
	r.want(t, "display-1", false, "the mark was lost, and nothing has evaluated the display yet")
	for range 2 {
		if err := r.gw.ReconcileEventRules(r.ctx, st); err != nil {
			t.Fatal(err)
		}
		if err := r.gw.EventTick(r.ctx); err != nil {
			t.Fatal(err)
		}
	}
	r.want(t, "display-1", true, "the outlet draws nothing and its mark was lost: the reconcile pass evaluates the display")
}
