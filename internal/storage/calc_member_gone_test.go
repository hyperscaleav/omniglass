package storage_test

// A system's calculated value ends when the only component that feeds it leaves
// the system or is deleted, and the rules that read it are evaluated again
// (#4546). A component that only stopped reporting ends nothing.

import (
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// feeds is a system calculated value and the system rule that reads it.
type feeds struct{ name, key, reduce, fire, out string }

var feedCases = []feeds{
	{"property in, metric out", "power-state", `any(n, # == "off") ? 1.0 : 0.0`, `system["trouble"] > 0`, "metric"},
	{"metric in, metric out", "participant-count", `max(n) > 50 ? 1.0 : 0.0`, `system["trouble"] > 0`, "metric"},
	{"metric in, property out", "participant-count", `max(n) > 50 ? "bad" : "fine"`, `system["trouble"] == "bad"`, "property"},
}

// fed gives the room a slot, fills it with codec-2, works a value out of it and
// opens the system's alarm on that value.
func fed(t *testing.T, c feeds) *endedRig {
	t.Helper()
	r := newEndedRig(t)
	var err error
	if c.out == "metric" {
		_, err = r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "trouble", DataType: "float"})
	} else {
		_, err = r.gw.CreatePropertyType(r.ctx, "", storage.PropertyTypeSpec{Name: "trouble", DataType: "string"})
	}
	r.must(err)
	_, err = r.gw.SetSystemSlot(r.ctx, "", "system", "room", storage.SystemSlotSpec{Name: "seat", Label: "Seat", Quorum: new(0)})
	r.must(err)
	r.inSeat("room", "codec-2")
	_, err = r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: all, Name: "trouble", OwnerKind: rules.OwnerSystem,
		Inputs: []rules.CalcInput{{Alias: "n", Key: c.key}}, Reduce: rules.CalcReduce{Expr: c.reduce}, OutputKey: "trouble"}, all)
	r.must(err)
	_, err = r.gw.BindCalcRuleUnfit(r.ctx, "system", "trouble", storage.CalcRulePoint{System: "room"}, storage.CalcRuleOverrides{})
	r.must(err)
	r.systemAlarm("room", c.fire)
	r.reports("codec-2", "off", 90)
	r.alarmOpen("the component said so", "room", true)
	return r
}

// inSeat puts a component that is a member, or becomes one, in the room's slot.
func (r *endedRig) inSeat(system, component string) {
	r.t.Helper()
	if r.count(`select count(*) from membership_relationship where downstream_system_id = $1 and upstream_component_id = $2`, r.ids[system], r.ids[component]) == 0 {
		r.must(r.gw.AddMember(r.ctx, "", system, component, all, all, all, all))
	}
	r.must(r.gw.AssignSlot(r.ctx, "", system, "seat", component, all, all, all, all))
}

// outOfSeat takes a component out of the slot and out of the system.
func (r *endedRig) outOfSeat(system, component string) {
	r.t.Helper()
	r.must(r.gw.UnassignSlot(r.ctx, "", system, "seat", component, all, all, all, all))
	r.must(r.gw.RemoveMember(r.ctx, "", system, component, all, all, all, all))
	r.settled()
}

func (r *endedRig) reports(component, power string, count float64) {
	r.t.Helper()
	r.soon()
	_, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: r.next(), Writer: storage.PushWriter(),
		Properties: []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: r.ids[component], Key: "power-state", Value: power, Source: "feed", TS: r.at}},
		Metrics:    []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.ids[component], Key: "participant-count", Value: count, Source: "feed", TS: r.at}}})
	r.must(err)
	r.settled()
}

// quiet ages everything a component reported past the staleness bound, and has
// the calculated value worked out again.
func (r *endedRig) quiet(component string) {
	r.t.Helper()
	for _, sql := range []string{
		`update property set ts = ts - interval '2 hours' where component_id = $1`,
		`update property_observed set observed_at = observed_at - interval '2 hours' where component_id = $1`,
		`update metric set ts = ts - interval '2 hours' where series_id in (select id from metric_series where component_id = $1)`,
	} {
		_, err := r.conn.Exec(r.ctx, sql, r.ids[component])
		r.must(err)
	}
	r.again()
}

// again marks the calculated value due and drains what is due.
func (r *endedRig) again() {
	r.t.Helper()
	_, err := r.conn.Exec(r.ctx, `insert into system_calc_rule_pending (rule_id, system_id) select id, $1 from system_calc_rule on conflict do nothing`, r.ids["room"])
	r.must(err)
	r.settled()
}

func (r *endedRig) alarmOpen(when, system string, open bool) {
	r.t.Helper()
	got := r.count(`select count(*) from alarm where cleared_at is null and system_id = $1 and system_event_rule_id is not null`, r.ids[system])
	if want := map[bool]int{true: 1}[open]; got != want {
		r.t.Errorf("%s: %d alarms open on %s, want %d", when, got, system, want)
	}
}

// stored is how many samples of the calculated value the system keeps.
func (r *endedRig) stored(system string) int {
	r.t.Helper()
	return r.count(`select (select count(*) from metric m join metric_series s on s.id = m.series_id where s.system_id = $1 and s.provenance = 'calculated')
		+ (select count(*) from property where system_id = $1 and provenance = 'calculated' and property_type_id in (select id from property_type where name = 'trouble'))`, r.ids[system])
}

func eachFeed(t *testing.T, run func(t *testing.T, r *endedRig, c feeds)) {
	t.Helper()
	for _, c := range feedCases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			run(t, fed(t, c), c)
		})
	}
}

func TestTheOnlyComponentBehindASystemValueLeaves(t *testing.T) {
	t.Parallel()
	eachFeed(t, func(t *testing.T, r *endedRig, c feeds) {
		kept := r.stored("room")
		r.outOfSeat("room", "codec-2")
		r.alarmOpen("removed from the system", "room", false)
		if got := r.stored("room"); got < kept || kept == 0 {
			t.Errorf("the value's history is %d samples, was %d", got, kept)
		}
		r.inSeat("room", "codec-2")
		r.settled()
		r.alarmOpen("added back", "room", true)
	})
}

func TestTheOnlyComponentBehindASystemValueIsDeleted(t *testing.T) {
	t.Parallel()
	eachFeed(t, func(t *testing.T, r *endedRig, c feeds) {
		kept := r.stored("room")
		r.must(r.gw.DeleteComponent(r.ctx, "", "codec-2", all, all, storage.Edits{Components: all, Systems: all}))
		r.settled()
		r.alarmOpen("deleted", "room", false)
		if got := r.stored("room"); got < kept || kept == 0 {
			t.Errorf("the value's history is %d samples, was %d", got, kept)
		}
	})
}

// The component that stays never gave the value, so nothing gives it now.
func TestAComponentThatNeverGaveTheValueStays(t *testing.T) {
	t.Parallel()
	eachFeed(t, func(t *testing.T, r *endedRig, c feeds) {
		r.inSeat("room", "codec-1")
		r.settled()
		r.alarmOpen("a second component", "room", true)
		r.outOfSeat("room", "codec-2")
		r.alarmOpen("the one that gave it left", "room", false)
		r.reports("codec-1", "off", 90)
		r.alarmOpen("the other one now gives it", "room", true)
	})
}

func TestAnotherComponentStillGivesTheValue(t *testing.T) {
	t.Parallel()
	eachFeed(t, func(t *testing.T, r *endedRig, c feeds) {
		r.inSeat("room", "codec-1")
		r.reports("codec-1", "off", 90)
		r.outOfSeat("room", "codec-2")
		r.alarmOpen("the other one still says so", "room", true)
	})
}

func TestAComponentThatStopsReportingEndsNoSystemValue(t *testing.T) {
	t.Parallel()
	eachFeed(t, func(t *testing.T, r *endedRig, c feeds) {
		r.quiet("codec-2")
		r.alarmOpen("the only component went quiet", "room", true)
	})
}

// One went quiet and the other left: the quiet one still feeds the value, until
// it leaves too.
func TestAQuietComponentKeepsTheValueWhenAnotherLeaves(t *testing.T) {
	t.Parallel()
	eachFeed(t, func(t *testing.T, r *endedRig, c feeds) {
		r.inSeat("room", "codec-1")
		r.reports("codec-1", "off", 90)
		r.quiet("codec-1")
		r.outOfSeat("room", "codec-2")
		r.alarmOpen("a quiet component is left", "room", true)
		r.outOfSeat("room", "codec-1")
		r.alarmOpen("and it left", "room", false)
	})
}

// Deleting a component of one system ends that system's value and no other's.
func TestOneDeleteEndsOnlyItsOwnSystemsValue(t *testing.T) {
	t.Parallel()
	c := feedCases[1]
	r := fed(t, c)
	r.system("hall", "")
	_, err := r.gw.SetSystemSlot(r.ctx, "", "system", "hall", storage.SystemSlotSpec{Name: "seat", Label: "Seat", Quorum: new(0)})
	r.must(err)
	r.inSeat("hall", "codec-1")
	_, err = r.gw.BindCalcRuleUnfit(r.ctx, "system", "trouble", storage.CalcRulePoint{System: "hall"}, storage.CalcRuleOverrides{})
	r.must(err)
	_, err = r.gw.CreateSystemEventRule(r.ctx, "", storage.SystemEventRuleSpec{Name: "hall-in-trouble", FireCriteria: &c.fire,
		Severity: ptrStr("high"), FireEventType: ptrStr("rule-fired"), Message: ptrStr("Trouble"), BindSystem: "hall",
		ComponentRead: all, SystemRead: all, SystemUpdate: all, VariableRead: all}, all)
	r.must(err)
	r.reports("codec-1", "off", 90)
	r.alarmOpen("both", "hall", true)
	r.must(r.gw.DeleteComponent(r.ctx, "", "codec-2", all, all, storage.Edits{Components: all, Systems: all}))
	r.settled()
	r.alarmOpen("its component was deleted", "room", false)
	r.alarmOpen("another system's", "hall", true)
}

// A quiet component's value is worked out again by a state that has never seen a
// value from it. It still gave the value, and it ends when that component leaves.
func TestARuleEditedWhileItsComponentIsQuietStillEndsTheValue(t *testing.T) {
	t.Parallel()
	eachFeed(t, func(t *testing.T, r *endedRig, c feeds) {
		r.inSeat("room", "codec-1") // never reports
		r.quiet("codec-2")
		reduce := rules.CalcReduce{Expr: "(" + c.reduce + ")"}
		_, err := r.gw.UpdateCalcRule(r.ctx, "", rules.OwnerSystem, "trouble", storage.CalcRulePatch{Reduce: &reduce, ComponentRead: all, VariableRead: all}, all)
		r.must(err)
		r.settled()
		r.alarmOpen("edited, and the quiet component is still there", "room", true)
		r.outOfSeat("room", "codec-2")
		r.alarmOpen("the quiet one left", "room", false)
	})
}

// A row from before fed_by: the upgrade fills it from the components the system
// reads that hold a value of the input, quiet or not.
func TestTheUpgradeRemembersWhichComponentGaveASystemValue(t *testing.T) {
	t.Parallel()
	raw, err := db.FS.ReadFile("migrations/20270101153300_system_calc_input_feeders.sql")
	if err != nil {
		t.Fatalf("read the migration: %v", err)
	}
	up, _, _ := strings.Cut(string(raw), "-- migrate:down")
	eachFeed(t, func(t *testing.T, r *endedRig, c feeds) {
		r.inSeat("room", "codec-1") // never reports
		r.quiet("codec-2")
		_, err := r.conn.Exec(r.ctx, `update system_calc_rule_state set fed_by = null`)
		r.must(err)
		_, err = r.conn.Exec(r.ctx, up)
		r.must(err)
		r.alarmOpen("upgraded, and the quiet component is still there", "room", true)
		r.outOfSeat("room", "codec-2")
		r.alarmOpen("the quiet one left", "room", false)
	})
}
