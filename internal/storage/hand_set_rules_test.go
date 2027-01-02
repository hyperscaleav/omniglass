package storage_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A value set by hand counts as data for every kind of rule (#4549, ADR-4549):
// setting it runs the rules that read it, clearing it runs them again on what
// is there then, and a reading that arrives while it stands does not take its
// place.

// set sets a property by hand on a component, or on the room.
func (r *endedRig) set(owner, value string) {
	r.t.Helper()
	kind := "component"
	if owner == "room" {
		kind = "system"
	}
	_, err := r.gw.SetProperty(r.ctx, "", kind, owner, "power-state", "", json.RawMessage(`"`+value+`"`), all, all)
	r.must(err)
	r.settled()
}

func (r *endedRig) unset(owner string) {
	r.t.Helper()
	kind := "component"
	if owner == "room" {
		kind = "system"
	}
	r.must(r.gw.ClearProperty(r.ctx, "", kind, owner, "power-state", "", all, all))
	r.settled()
}

// reportsPower has a component report its power state.
func (r *endedRig) reportsPower(component, value string) {
	r.t.Helper()
	r.soon()
	r.must(r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component",
		OwnerID: r.ids[component], Key: "power-state", Value: value, Source: "feed", TS: time.Now().UTC()}}))
	r.settled()
}

// handReaders are the rules that read a power state, one of each kind, each
// with an alarm open only while what it reads is off.
var handReaders = []struct {
	name, owner string
	arrange     func(r *endedRig)
}{
	{"event rule", "codec-2", func(r *endedRig) {
		_, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "off", SampleKey: "power-state",
			Fire: exprCriteria(`value == "off"`), Severity: "high", FireEventType: "rule-fired"}, all)
		r.must(err)
		bindComponents(r.t, r.gw, "off", "codec-2")
	}},
	{"component calc rule", "codec-1", func(r *endedRig) {
		r.calcAlarm(endedCase{key: "power-state", calc: `any(n, # == "off") ? 1.0 : 0.0`})
	}},
	{"system calc rule", "codec-2", func(r *endedRig) {
		r.seat()
		r.offCalc(`any(p, # == "off") ? 1.0 : 0.0`)
		r.systemAlarm("room", `system["trouble"] > 0`)
	}},
	{"system rule on a member", "codec-2", func(r *endedRig) {
		r.systemAlarm("room", `any(members, #["power-state"] == "off")`)
	}},
	{"system rule on the system", "room", func(r *endedRig) {
		r.systemAlarm("room", `system["power-state"] == "off"`)
	}},
}

func TestAValueSetByHandRunsEveryKindOfRule(t *testing.T) {
	t.Parallel()
	for _, c := range handReaders {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newEndedRig(t)
			c.arrange(r)
			r.settled()
			r.set(c.owner, "off")
			r.handAlarm("set off by hand", true)
			r.set(c.owner, "on")
			r.handAlarm("set on by hand", false)
			r.set(c.owner, "off")
			r.handAlarm("set off by hand again", true)
			r.unset(c.owner)
			r.handAlarm("cleared, with nothing else there", false)
			r.set(c.owner, "off")
			r.handAlarm("set off after a clear", true)
		})
	}
}

func TestAClearedValueRunsTheRulesOnWhatWasReported(t *testing.T) {
	t.Parallel()
	for _, c := range handReaders {
		if c.owner == "room" {
			continue // a system reports through a calc rule or a link
		}
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newEndedRig(t)
			c.arrange(r)
			r.reportsPower(c.owner, "off")
			r.handAlarm("reported off", true)
			r.set(c.owner, "on")
			r.handAlarm("set on by hand over a reported off", false)
			r.unset(c.owner)
			r.handAlarm("cleared, and the reported off is there", true)
			r.set(c.owner, "off")
			r.reportsPower(c.owner, "on")
			r.handAlarm("a reading of on while set off by hand", true)
			r.unset(c.owner)
			r.handAlarm("cleared, and the reported on is there", false)
		})
	}
}

func TestAReadingDoesNotTakeAHandSetValuesPlace(t *testing.T) {
	t.Parallel()
	for _, c := range handReaders {
		if c.owner == "room" {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newEndedRig(t)
			c.arrange(r)
			r.set(c.owner, "on")
			r.reportsPower(c.owner, "off")
			r.handAlarm("a reading of off while set on by hand", false)
		})
	}
}

// A rule changed after a value was set by hand judges that value at once: the
// read over every component's values.
func TestAChangedRuleReadsAValueAlreadySetByHand(t *testing.T) {
	t.Parallel()
	r := newEndedRig(t)
	_, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "off", SampleKey: "power-state",
		Fire: exprCriteria(`value == "gone"`), Severity: "high", FireEventType: "rule-fired"}, all)
	r.must(err)
	bindComponents(t, r.gw, "off", "codec-2")
	r.set("codec-2", "off")
	r.handAlarm("the rule does not yet read off", false)
	fire := exprCriteria(`value == "off"`)
	_, err = r.gw.UpdateEventRule(r.ctx, "", "off", storage.EventRulePatch{Fire: &fire}, all)
	r.must(err)
	r.settled()
	r.handAlarm("changed to read off", true)
}

// A command's intended value is never read as truth: a rule bound over one
// alone opens nothing, and neither does clearing a value set by hand over it.
func TestAnIntendedValueIsNotWhatAClearLeaves(t *testing.T) {
	t.Parallel()
	for _, c := range handReaders {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newEndedRig(t)
			r.intends(c.owner, "off")
			c.arrange(r)
			r.settled()
			r.handAlarm("only an intended off there", false)
			r.set(c.owner, "on")
			r.unset(c.owner)
			r.handAlarm("cleared, with only the intended off there", false)
		})
	}
}

// intends writes the row a command opens for the power state a component, or
// the room, was told.
func (r *endedRig) intends(owner, value string) {
	r.t.Helper()
	kind, col, id := "component", "component_id", r.ids[owner]
	if owner == "room" {
		kind, col = "system", "system_id"
		r.must(r.conn.QueryRow(r.ctx, `select id::text from system where name = 'room'`).Scan(&id))
	}
	_, err := r.conn.Exec(r.ctx, `insert into property (owner_kind, `+col+`, property_type_id, instance, provenance, value, source)
		values ($1, $2::uuid, (select id from property_type_in_effect() where name = 'power-state'), '', 'intended', to_jsonb($3::text), 'command')`,
		kind, id, value)
	r.must(err)
}

// One rule that cannot be evaluated on a value does not stop the others, and a
// plan that sets values on many components opens every alarm.
func TestAPlanOfHandSetValuesRunsTheRules(t *testing.T) {
	t.Parallel()
	r := newEndedRig(t)
	for name, fire := range map[string]string{"off": `value == "off"`, "bad": `max(filter([1], # > len(value))) > 0`} {
		_, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: name, SampleKey: "power-state",
			Fire: exprCriteria(fire), Severity: "high", FireEventType: "rule-fired"}, all)
		r.must(err)
	}
	bindEverywhere(t, r.gw, "off")
	bindEverywhere(t, r.gw, "bad")
	var product string
	r.must(r.conn.QueryRow(r.ctx, `select name from product where id = (select product_id from component where id = $1::uuid)`, r.ids["codec-1"]).Scan(&product))
	var plan storage.Plan
	for _, name := range []string{"new-1", "new-2", "new-3"} {
		plan.Components = append(plan.Components, storage.PlannedComponent{
			Component:  storage.ComponentSpec{Name: name, ProductName: &product},
			Properties: []storage.PlannedValue{{Name: "power-state", Value: json.RawMessage(`"off"`)}},
		})
	}
	// The plan writes the work down and holds no rule's series lock: a large one
	// would fill Postgres' lock table.
	storage.ExportStopRecordValues(r.gw)
	_, err := r.gw.CreatePlan(r.ctx, "", plan, storage.NewPlanScopes(func(string, string, ...string) scope.Set { return all }))
	r.must(err)
	if got := r.handAlarms(); got != 0 {
		t.Errorf("%d alarms opened in the plan's own write, want none", got)
	}
	if got := r.count(`select count(*) from record_value_move where lane = 'rules' and component_id is not null`); got != 3 {
		t.Errorf("%d components written down to look again, want 3", got)
	}
	r.settled()
	if got := r.handAlarms(); got != 3 {
		t.Errorf("%d open alarms, want one for each planned component", got)
	}
}

// A value that exists only by hand is still a series a link change evaluates.
func TestACableRunsAPortRuleOnAValueSetByHand(t *testing.T) {
	t.Parallel()
	r := &busyRig{connRig: newConnRig(t, "sw", "tv")}
	r.sc = storagetest.LinkScopes(r.all)
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "unplugged", SampleKey: "power-state",
		Fire: exprCriteria(`value == "off" && len(component.connection_ports.network.source) == 0`), Severity: "high", FireEventType: "rule-fired"}, all); err != nil {
		t.Fatal(err)
	}
	bindComponents(t, r.gw, "unplugged", "sw")
	if _, err := r.gw.SetProperty(r.ctx, "", "component", "sw", "power-state", "", []byte(`"off"`), all, all); err != nil {
		t.Fatal(err)
	}
	openBy(t, r, "unplugged", "set off with no cable", 1)
	id := r.connect(t)
	openBy(t, r, "unplugged", "cabled", 0)
	if err := r.gw.EndRelationship(r.ctx, r.actor, id, r.sc); err != nil {
		t.Fatal(err)
	}
	openBy(t, r, "unplugged", "uncabled", 1)
}

// handAlarms is the open alarms of the rules under test: not the one the seeded
// component-outage rule opens on the room for a member's alarm.
func (r *endedRig) handAlarms() int {
	return r.count(`select count(*) from alarm a where a.cleared_at is null and not exists
		(select 1 from system_event_rule s where s.id = a.system_event_rule_id and s.name = 'component-outage')`)
}

func (r *endedRig) handAlarm(when string, open bool) {
	r.t.Helper()
	want := 0
	if open {
		want = 1
	}
	if got := r.handAlarms(); got != want {
		r.t.Errorf("%s: %d open alarms, want %d", when, got, want)
	}
}

func openBy(t *testing.T, r *busyRig, rule, when string, want int) {
	t.Helper()
	var n int
	if err := r.conn.QueryRow(r.ctx, `select count(*) from alarm a join component_event_rule e on e.id = a.raised_by_rule_id
		where e.name = $1 and a.cleared_at is null`, rule).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != want {
		t.Errorf("%s: %d open, want %d", when, n, want)
	}
}

// A reading whose evaluation fails does not leave a retry that forgets the
// value set by hand: the streak the hand-set value started stays.
func TestAFailedEvaluationKeepsTheHandSetValuesStreak(t *testing.T) {
	// Serial: the fault it injects is every evaluation of instance "", in the
	// whole process.
	r := newEndedRig(t)
	hour := time.Hour
	_, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "off", SampleKey: "power-state",
		Fire: exprCriteria(`value == "off"`), FireSustain: hour, Severity: "high", FireEventType: "rule-fired"}, all)
	r.must(err)
	bindComponents(t, r.gw, "off", "codec-2")
	r.set("codec-2", "off")
	const pending = `select count(*) from component_event_rule_state where pending = 'fire'`
	if n := r.count(pending); n != 1 {
		t.Fatalf("%d fire streaks after the set, want 1", n)
	}
	release := storage.ExportFailEvaluation("")
	defer release()
	r.soon()
	r.must(r.gw.InsertPropertySamples(r.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component",
		OwnerID: r.ids["codec-2"], Key: "power-state", Value: "on", Source: "feed", TS: time.Now().UTC()}}))
	if failed, _ := r.gw.RuleEvaluationFailures(); failed == 0 {
		t.Fatal("setup: the reading's evaluation was meant to fail")
	}
	if n := r.count(pending); n != 1 {
		t.Errorf("%d fire streaks after a reading whose evaluation failed, want 1", n)
	}
}
