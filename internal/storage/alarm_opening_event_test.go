package storage_test

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Every alarm has an event (#4196): the alarm names the one that opened it.

// openedBy is every alarm with the event that opened it, oldest first: "<type>"
// and, when the event names an alarm, " +own" for this one or " +other" for
// another. An alarm with no opening event reads "none".
const openedBySQL = `select coalesce(t.name || case when e.alarm_id is null then '' when e.alarm_id = a.id then ' +own' else ' +other' end, 'none')
	from alarm a left join event e on e.id = a.opening_event_id left join event_type t on t.id = e.event_type_id order by a.created_at, a.id`

func openedBy(t *testing.T, conn *pgx.Conn) string {
	t.Helper()
	rows, err := conn.Query(context.Background(), openedBySQL)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(got, ", ")
}

func wantOpenedBy(t *testing.T, conn *pgx.Conn, when, want string) {
	t.Helper()
	if got := openedBy(t, conn); got != want {
		t.Fatalf("%s: the alarms were opened by [%s], want [%s]", when, got, want)
	}
}

// A person's raise writes one event that says who raised it, and clearing that
// alarm writes the event that closes it. A second raise of the open alarm, and a
// second clear, write nothing.
func TestAHandRaiseAndClearEachWriteAnEvent(t *testing.T) {
	t.Parallel()
	r := newTransitionRig(t)
	editor := r.editor()
	spec := storage.AlarmSpec{Severity: "high", Message: "the lamp is cracked"}
	a, err := r.f.gw.RaiseAlarm(r.ctx, editor, "bar-1", spec)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := r.f.gw.RaiseAlarm(r.ctx, editor, "bar-1", spec); err != nil || again.ID != a.ID {
		t.Fatalf("raise it again = %+v, %v; want the same alarm", again, err)
	}
	wantOpenedBy(t, r.f.conn, "after the raise", "alarm-raised +own")
	if err := r.f.gw.ClearAlarm(r.ctx, editor, "bar-1", a.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.f.gw.ClearAlarm(r.ctx, editor, "bar-1", a.ID); err == nil {
		t.Fatal("a second clear was not refused")
	}
	got := scalar(t, r.f.conn, `select string_agg(concat_ws(' | ', t.name, e.origin, e.source, e.message, e.attributes ->> 'by', e.alarm_id::text = '`+a.ID+`'), E'\n' order by e.id)
		from event e join event_type t on t.id = e.event_type_id where e.component_id = (select id from component where name = 'bar-1')`)
	want := "alarm-raised | caused | operator | root raised an alarm: the lamp is cracked | root | t\n" +
		"alarm-cleared | caused | operator | root cleared an alarm: the lamp is cracked | root | t"
	if got != want {
		t.Fatalf("events:\n%s\nwant:\n%s", got, want)
	}
}

// An operator's own alarm-raised type, made before the name was reserved, takes
// neither the event nor the raise down with it.
func TestAHandRaiseWithAnOperatorsTypeOfTheSameName(t *testing.T) {
	t.Parallel()
	r := newTransitionRig(t)
	mustExec(t, r.f.conn, `delete from event_type where name = 'alarm-raised'`)
	mustExec(t, r.f.conn, `insert into event_type (name, namespace) values ('alarm-raised', 'local')`)
	if err := seed.Run(r.ctx, r.f.gw); err != nil {
		t.Fatal(err)
	}
	if _, err := r.f.gw.RaiseAlarm(r.ctx, "", "bar-1", storage.AlarmSpec{Severity: "high", Message: "m"}); err != nil {
		t.Fatal(err)
	}
	if got := scalar(t, r.f.conn, `select t.namespace from event e join event_type t on t.id = e.event_type_id`); got != "builtin" {
		t.Fatalf("the event is of the %s type, want the platform's", got)
	}
}

// A rule's alarm keeps the rule's own events: a person clearing it writes
// neither of the hand pair, and nor does the rule.
func TestARulesAlarmGetsNoHandEvent(t *testing.T) {
	t.Parallel()
	r := newTransitionRig(t)
	r.rule(storage.EventRuleSpec{Name: "edge", Severity: "high", ClearEventType: "rule-cleared"})
	r.observe("tcp", "down")
	if err := r.f.gw.ClearAlarm(r.ctx, r.editor(), "bar-1", r.openAlarm("tcp")); err != nil {
		t.Fatal(err)
	}
	r.observe("tcp", "up")
	r.observe("tcp", "down")
	wantOpenedBy(t, r.f.conn, "a rule fired twice", "rule-fired +own, rule-fired +own")
	if n := count(t, r.f.conn, `select count(*) from event e join event_type t on t.id = e.event_type_id where t.name in ('alarm-raised', 'alarm-cleared')`); n != 0 {
		t.Fatalf("a rule's alarm wrote %d hand events, want none", n)
	}
}

// An alarm open from before the upgrade names no event. Clearing it by hand
// writes no end to an episode that has no start.
func TestAnAlarmFromBeforeTheUpgradeClearsWithNoEvent(t *testing.T) {
	t.Parallel()
	r := newTransitionRig(t)
	mustExec(t, r.f.conn, `insert into alarm (component_id, severity, message, dedup_key) select id, 'high', 'old', 'old' from component where name = 'bar-1'`)
	id := scalar(t, r.f.conn, `select id::text from alarm`)
	bar := scalar(t, r.f.conn, `select id::text from component where name = 'bar-1'`)
	if _, err := r.f.gw.AlarmTimeline(r.ctx, bar, id, storage.RecipientView{All: true}); err != nil {
		t.Fatalf("its timeline: %v", err)
	}
	if err := r.f.gw.ClearAlarm(r.ctx, r.editor(), "bar-1", id); err != nil {
		t.Fatal(err)
	}
	if n := count(t, r.f.conn, `select count(*) from event`); n != 0 {
		t.Fatalf("the clear wrote %d events, want none", n)
	}
}

// A severity turned on for a rule that already fired opens an alarm that names
// the event from when the rule fired, however it is turned on, and writes no
// second event.
func TestAnAlarmOpenedLateNamesTheEventFromWhenItsRuleFired(t *testing.T) {
	t.Parallel()
	for name, on := range map[string]func(r *transitionRig, severity string){
		"on the rule": func(r *transitionRig, severity string) { r.patch(storage.EventRulePatch{Severity: &severity}) },
		"on a binding": func(r *transitionRig, severity string) {
			r.t.Helper()
			ref := scalar(r.t, r.f.conn, `select b.id::text from component_event_rule_binding b join component_event_rule e on e.id = b.rule_id where e.name = '`+r.name+`'`)
			value := &severity
			if severity == "" {
				value = nil // the rule's own, which is none
			}
			if _, err := r.f.gw.UpdateEventRuleBinding(r.ctx, "", r.name, ref,
				storage.EventRuleBindingPatch{Severity: storage.PatchField[string]{Set: true, Value: value}}, r.f.all, r.f.all); err != nil {
				r.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newTransitionRig(t)
			r.rule(storage.EventRuleSpec{Name: "toggle", ClearEventType: "rule-cleared"})
			r.observe("tcp", "down")
			fired := scalar(t, r.f.conn, `select id::text from event`)
			on(r, "high")
			if got := scalar(t, r.f.conn, `select opening_event_id::text from alarm`); got != fired {
				t.Fatalf("the late alarm names event %q, want %s, the rule's fire", got, fired)
			}
			on(r, "")
			on(r, "high")
			if n := count(t, r.f.conn, `select count(*) from alarm where opening_event_id = `+fired); n != 2 {
				t.Fatalf("%d alarms name the fire event, want both the firing opened", n)
			}
			if n := len(r.events()); n != 1 {
				t.Fatalf("the severity wrote events: %d, want the fire alone", n)
			}
		})
	}
}

// One binding edit can turn a severity on and change the criteria so the firing
// ends. The firing is over, so no alarm opens, and the edit goes through.
func TestASeverityTurnedOnAsItsFiringEndsOpensNoAlarm(t *testing.T) {
	t.Parallel()
	r := newTransitionRig(t)
	r.rule(storage.EventRuleSpec{Name: "toggle", ClearEventType: "rule-cleared"})
	r.observe("tcp", "down")
	ref := scalar(t, r.f.conn, `select b.id::text from component_event_rule_binding b join component_event_rule e on e.id = b.rule_id where e.name = 'toggle'`)
	severity, fire, clear := "high", criteria("eq", "up"), criteria("eq", "down")
	if _, err := r.f.gw.UpdateEventRuleBinding(r.ctx, "", "toggle", ref, storage.EventRuleBindingPatch{
		Severity: storage.PatchField[string]{Set: true, Value: &severity},
		Fire:     storage.PatchField[rules.Criteria]{Set: true, Value: &fire},
		Clear:    storage.PatchField[rules.Criteria]{Set: true, Value: &clear},
	}, r.f.all, r.f.all); err != nil {
		t.Fatal(err)
	}
	if n := count(t, r.f.conn, `select count(*) from component_event_rule_firing`); n != 0 {
		t.Fatalf("%d firings held, want none: the edit ended it", n)
	}
	if n := count(t, r.f.conn, `select count(*) from alarm where cleared_at is null`); n != 0 {
		t.Fatalf("%d alarms open with no firing behind them", n)
	}
}

// A firing from before the upgrade kept no event id. Its event is found by its
// rule and its time; one that never had an event is given its fire event, at the
// time it fired.
func TestALateAlarmOnAFiringFromBeforeTheUpgrade(t *testing.T) {
	t.Parallel()
	r := newTransitionRig(t)
	r.rule(storage.EventRuleSpec{Name: "toggle", ClearEventType: "rule-cleared"})
	r.observe("tcp", "down")
	fired := scalar(t, r.f.conn, `select id::text from event`)
	mustExec(t, r.f.conn, `update component_event_rule_firing set fire_event_id = null`)
	r.patch(storage.EventRulePatch{Severity: ptrString("high")})
	if got := scalar(t, r.f.conn, `select opening_event_id::text from alarm`); got != fired || len(r.events()) != 1 {
		t.Fatalf("the late alarm names event %q of %d, want %s, found by its rule and time", got, len(r.events()), fired)
	}

	r.patch(storage.EventRulePatch{Severity: ptrString("")})
	mustExec(t, r.f.conn, `delete from event`)
	mustExec(t, r.f.conn, `update component_event_rule_firing set fire_event_id = null, since = '2026-10-01T00:00:00Z'`)
	r.patch(storage.EventRulePatch{Severity: ptrString("high")})
	got := scalar(t, r.f.conn, `select t.name || ' ' || to_char(e.ts at time zone 'UTC', 'YYYY-MM-DD') || ' ' || (f.fire_event_id = e.id)
		from alarm a join event e on e.id = a.opening_event_id join event_type t on t.id = e.event_type_id, component_event_rule_firing f where a.cleared_at is null`)
	if got != "rule-fired 2026-10-01 true" {
		t.Fatalf("a firing with no event: its alarm was opened by %q, want its fire event at the time it fired, kept on the firing", got)
	}
}

// sysConn is a connection to the fixture's database.
func (f *sysAlarmFixture) sysConn(t *testing.T) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(f.ctx) })
	return conn
}

func (f *sysAlarmFixture) darkRule(t *testing.T, severity string) {
	t.Helper()
	f.catalogRule(t, storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "dark",
		FireCriteria: sp(darkFire), ClearCriteria: sp(darkClear), Severity: sp(severity), ClearEventType: sp("rule-cleared")})
	f.bind(t, "dark", storage.SystemEventRuleBindingSpec{Standard: "classroom-std"})
}

// A system rule's alarm names its fire event whichever path evaluates it: a
// batch, or one system at a time.
func TestASystemRulesAlarmNamesItsFireEvent(t *testing.T) {
	t.Parallel()
	for name, evaluate := range map[string]func(f *sysAlarmFixture, t *testing.T){
		"in a batch": func(f *sysAlarmFixture, t *testing.T) { f.sweep(t) },
		"one system at a time": func(f *sysAlarmFixture, t *testing.T) {
			if err := f.gw.ExportEvaluateSystem(f.ctx, f.sysID); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRuleFixture(t)
			conn := f.sysConn(t)
			f.darkRule(t, "high")
			f.report(t, f.projectorN, "signal-state", "absent")
			evaluate(f, t)
			wantOpenedBy(t, conn, "the rule fired", "rule-fired +own")
			f.report(t, f.projectorN, "signal-state", "present")
			evaluate(f, t)
			if got := strings.Join(f.ruleEvents(t, "room-101"), ", "); got != "rule-fired +alarm, rule-cleared +alarm" {
				t.Fatalf("events = %s, want one fire and one clear", got)
			}
		})
	}
}

// The same for a severity turned on for a system rule that already fired: by the
// rule, by a binding, for a firing from before the upgrade, and for one the
// upgrade made from an alarm, which never had an event.
func TestASystemAlarmOpenedLateNamesTheEventFromWhenItsRuleFired(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	conn := f.sysConn(t)
	f.darkRule(t, "")
	f.report(t, f.projectorN, "signal-state", "absent")
	f.sweep(t)
	fired := scalar(t, conn, `select id::text from event where source = 'rule'`)
	rule := func(severity string) {
		t.Helper()
		if _, err := f.gw.UpdateSystemEventRule(f.ctx, "", "dark", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Severity: &severity}, f.all); err != nil {
			t.Fatal(err)
		}
	}
	opening := func(when string) {
		t.Helper()
		if got := scalar(t, conn, `select coalesce(opening_event_id::text, 'none') from alarm where cleared_at is null`); got != fired {
			t.Fatalf("%s: the late alarm names event %s, want %s", when, got, fired)
		}
		if got := f.ruleEvents(t, "room-101"); len(got) != 1 {
			t.Fatalf("%s: events = %v, want the fire alone", when, got)
		}
	}
	rule("high")
	opening("on the rule")
	rule("")
	b := f.bind(t, "dark", storage.SystemEventRuleBindingSpec{System: "room-101", Overrides: storage.SystemEventRuleOverrides{Severity: sp("warning")}})
	opening("on a binding")
	if err := f.gw.DeleteSystemEventRuleBinding(f.ctx, "", "dark", b.ID, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	mustExec(t, conn, `update system_event_rule_firing set fire_event_id = null`)
	rule("high")
	opening("on a firing from before the upgrade")

	rule("")
	mustExec(t, conn, `delete from event where source = 'rule'`)
	mustExec(t, conn, `update system_event_rule_firing set fire_event_id = null, from_alarm = true, since = '2026-10-01T00:00:00Z'`)
	rule("high")
	if got := scalar(t, conn, `select t.name || ' ' || to_char(e.ts at time zone 'UTC', 'YYYY-MM-DD') from alarm a join event e on e.id = a.opening_event_id
		join event_type t on t.id = e.event_type_id where a.cleared_at is null`); got != "rule-fired 2026-10-01" {
		t.Fatalf("a firing with no event: its alarm was opened by %q, want its fire event at the time it fired", got)
	}
	f.report(t, f.projectorN, "signal-state", "present")
	f.sweep(t)
	if got := strings.Join(f.ruleEvents(t, "room-101"), ", "); got != "rule-fired, rule-cleared +alarm" {
		t.Fatalf("events = %s, want the start it was given and its end", got)
	}
}

// Two members of one rule fire at one instant. A late alarm on each names its
// own member's event, before the upgrade as after.
func TestALateSystemAlarmNamesItsOwnMembersEvent(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	conn := f.sysConn(t)
	prod := scalar(t, conn, `select p.name from component c join product p on p.id = c.product_id where c.name = 'proj-1'`)
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "proj-2", ProductName: &prod}, f.all, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.AssignSlot(f.ctx, "", "room-101", "projection", "proj-2", f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.darkRule(t, "")
	f.report(t, "proj-1", "signal-state", "absent")
	f.report(t, "proj-2", "signal-state", "absent")
	f.sweep(t)
	for _, kept := range []bool{true, false} {
		if !kept {
			mustExec(t, conn, `update system_event_rule_firing set fire_event_id = null`)
		}
		for _, severity := range []string{"high", ""} {
			if _, err := f.gw.UpdateSystemEventRule(f.ctx, "", "dark", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Severity: &severity}, f.all); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got := scalar(t, conn, `select string_agg(c.name || '=' || (e.attributes -> 'slots' ->> 'projection'), ', ' order by a.created_at, c.name)
		from alarm a join alarm_slot s on s.alarm_id = a.id join component c on c.id = s.component_id join event e on e.id = a.opening_event_id`); got != "proj-1=proj-1, proj-2=proj-2, proj-1=proj-1, proj-2=proj-2" {
		t.Fatalf("alarm=event members: %s, want each alarm on its own member's event", got)
	}
}

// A system rule stored with a fire event type it may no longer write still opens
// its alarm (ADR-1100). The alarm's event is then the plain rule-fired one.
func TestAnAlarmWhoseRulesEventTypeIsRefusedIsOpenedByRuleFired(t *testing.T) {
	t.Parallel()
	for name, evaluate := range map[string]func(f *sysAlarmFixture) error{
		"in a batch":           func(f *sysAlarmFixture) error { _, err := f.gw.CalcTick(f.ctx); return err },
		"one system at a time": func(f *sysAlarmFixture) error { return f.gw.ExportEvaluateSystem(f.ctx, f.sysID) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRuleFixture(t)
			conn := f.sysConn(t)
			f.darkRule(t, "high")
			mustExec(t, conn, `update system_event_rule set fire_event_type_id = (select id from event_type where name = 'command-issued') where name = 'dark'`)
			f.report(t, f.projectorN, "signal-state", "absent")
			if err := evaluate(f); err != nil {
				t.Fatal(err)
			}
			wantOpenedBy(t, conn, "a refused type", "rule-fired +own")
		})
	}
}

// Past alarms seeded into a lab carry the events their rule would have written,
// at the times they opened and cleared.
func TestSeededAlarmsHaveTheirEvents(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	if _, err := f.gw.LandSeededAlarms(ctx, "devseed", []storage.SeededAlarm{{ComponentID: f.idOf(t, ctx, "component", "bar-1"),
		Rule: "reachability-lost", Instance: "snmp", Severity: "high", Message: "Reachability lost", RaisedAt: at, ClearedAt: at.Add(time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	if n := count(t, f.conn, `select count(*) from alarm a join event e on e.id = a.opening_event_id and e.alarm_id = a.id and e.ts = a.raised_at and e.source = 'devseed'
		and e.source_rule = 'reachability-lost' and e.instance = 'snmp'`); n != 1 {
		t.Fatalf("%d seeded alarms name an event at the time they opened, want 1", n)
	}
	if got := scalar(t, f.conn, `select string_agg(case when e.ts = a.raised_at then 'open' when e.ts = a.cleared_at then 'close' else 'other' end, ' ' order by e.ts)
		from event e join alarm a on a.id = e.alarm_id`); got != "open close" {
		t.Fatalf("the seeded alarm's events are at %q, want its open and its close", got)
	}
}

// The timeline tells a hand raise once: the audit line names the person, so the
// event that says the same is left out. With no audit row the event stands.
func TestAHandRaisedAlarmsTimelineTellsEachFactOnce(t *testing.T) {
	t.Parallel()
	r := newTransitionRig(t)
	bar := scalar(t, r.f.conn, `select id::text from component where name = 'bar-1'`)
	for _, c := range []struct{ actor, want string }{
		{r.editor(), "audit raise root, audit clear root"},
		{"", "event alarm-raised , event alarm-cleared "},
	} {
		a, err := r.f.gw.RaiseAlarm(r.ctx, c.actor, "bar-1", storage.AlarmSpec{Severity: "high", Message: "cracked"})
		if err != nil {
			t.Fatal(err)
		}
		if err := r.f.gw.ClearAlarm(r.ctx, c.actor, "bar-1", a.ID); err != nil {
			t.Fatal(err)
		}
		lines, err := r.f.gw.AlarmTimeline(r.ctx, bar, a.ID, storage.RecipientView{All: true})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, l := range lines {
			got = append(got, l.Kind+" "+l.What+" "+l.Actor)
		}
		if strings.Join(got, ", ") != c.want {
			t.Errorf("raised by %q: timeline %q, want %q", c.actor, strings.Join(got, ", "), c.want)
		}
	}
}

// An alarm cannot be saved naming an event nobody wrote, and one whose event is
// deleted stands, naming none.
func TestAnAlarmsOpeningEventIsHeldAtTheCommit(t *testing.T) {
	t.Parallel()
	r := newTransitionRig(t)
	if _, err := r.f.conn.Exec(r.ctx, `insert into alarm (component_id, severity, message, dedup_key, opening_event_id)
		select id, 'high', 'm', 'k', 999999 from component where name = 'bar-1'`); err == nil {
		t.Fatal("an alarm naming an event nobody wrote was saved")
	}
	if _, err := r.f.gw.RaiseAlarm(r.ctx, "", "bar-1", storage.AlarmSpec{Severity: "high", Message: "m"}); err != nil {
		t.Fatal(err)
	}
	mustExec(t, r.f.conn, `delete from event`)
	wantOpenedBy(t, r.f.conn, "its event deleted", "none")
}

// alarmOpeners is every function of the product that inserts an alarm, with the
// test above that opens one through it and finds its event. A new way to open an
// alarm fails the test below until it writes the event that opened it, names it
// in opening_event_id, and is listed here with its test.
var alarmOpeners = map[string]string{
	"internal/storage/alarms.go raiseAlarmTx":                  "TestAHandRaiseAndClearEachWriteAnEvent, TestAnAlarmOpenedLateNamesTheEventFromWhenItsRuleFired",
	"internal/storage/eval_transitions.go writeComponentRound": "TestARulesAlarmGetsNoHandEvent",
	"internal/storage/eval_transitions.go writeSystemRound":    "TestASystemRulesAlarmNamesItsFireEvent",
	"internal/storage/system_alarms.go raiseSystemAlarmTx":     "TestASystemRulesAlarmNamesItsFireEvent, TestASystemAlarmOpenedLateNamesTheEventFromWhenItsRuleFired",
	"internal/storage/seeded_history.go LandSeededAlarms":      "TestSeededAlarmsHaveTheirEvents",
}

var insertsAlarm = regexp.MustCompile(`(?is)\b(?:insert\s+into|merge\s+into|copy)\s+(?:"?public"?\s*\.\s*)?"?alarm"?(?:[^\w"]|$)`)

// TestEveryWayToOpenAnAlarmWritesItsEvent lists every place in the product that
// inserts an alarm: each names its opening event in the insert, and each is
// proven by a test. The key on opening_event_id then holds the event to exist.
func TestEveryWayToOpenAnAlarmWritesItsEvent(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..")
	found := map[string]bool{}
	fset := token.NewFileSet()
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			f, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			for _, decl := range f.Decls {
				where := filepath.ToSlash(rel) + " (package level)"
				if fn, ok := decl.(*ast.FuncDecl); ok {
					where = filepath.ToSlash(rel) + " " + fn.Name.Name
				}
				ast.Inspect(decl, func(n ast.Node) bool {
					lit, ok := n.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						return true
					}
					sql, err := strconv.Unquote(lit.Value)
					if err != nil || !insertsAlarm.MatchString(sql) {
						return true
					}
					found[where] = true
					if !strings.Contains(sql, "opening_event_id") {
						t.Errorf("%s opens an alarm that names no opening event: write the event and set opening_event_id (#4196)", where)
					}
					return true
				})
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, where := range slices.Sorted(maps.Keys(found)) {
		if alarmOpeners[where] == "" {
			t.Errorf("%s is a new way to open an alarm: add a test that finds its one opening event, and list it in alarmOpeners (#4196)", where)
		}
	}
	for _, where := range slices.Sorted(maps.Keys(alarmOpeners)) {
		if !found[where] {
			t.Errorf("%s opens no alarm any more: drop it from alarmOpeners", where)
		}
	}
	for _, sql := range []string{"insert into alarm (id) values ($1)", "INSERT INTO\n\tpublic.alarm select", `insert into "alarm" as a`, "copy alarm from stdin"} {
		if !insertsAlarm.MatchString(sql) {
			t.Errorf("the scan misses %q", sql)
		}
	}
	for _, sql := range []string{"insert into alarm_slot (alarm_id)", "storage: insert alarm on", "update alarm set"} {
		if insertsAlarm.MatchString(sql) {
			t.Errorf("the scan takes %q for an alarm's insert", sql)
		}
	}
}
