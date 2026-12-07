package storage_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// An alarm on a table instance (#2888, ADR-2877 point 5): an open alarm on
// an instance that goes missing is held and annotated, never resolved by the
// absence, and clears with a reason when the instance ends (its table's
// expiry, an operator's end, its table gone, or its endpoint deleted).

// hot is the rig's rule: a fan over 1300 rpm raises an alarm on its row.
func (r *tableRig) hot(t *testing.T) { r.hotClearing(t, "rule-cleared") }

// hotClearing is hot with the rule's clear event type named, "" for none.
func (r *tableRig) hotClearing(t *testing.T, clearType string) {
	t.Helper()
	if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "fan-hot", SampleKey: "fan-speed",
		Fire: criteria("gt", 1300), Severity: "high", FireEventType: "rule-fired", ClearEventType: clearType},
		scope.Set{All: true}); err != nil {
		t.Fatalf("create the fan-hot rule: %v", err)
	}
	bindEverywhere(t, r.gw, "fan-hot")
}

// alarm is the rig's rule alarm on instance, the newest (open or not).
func (r *tableRig) alarm(t *testing.T, instance string) storage.Alarm {
	t.Helper()
	all, err := r.gw.ListAlarms(r.ctx, "rack-t", storage.AlarmFilter{IncludeCleared: true})
	if err != nil {
		t.Fatalf("list alarms: %v", err)
	}
	for _, a := range all {
		if a.RaisedByRule != nil && *a.RaisedByRule == "fan-hot" && a.Instance() == instance {
			return a
		}
	}
	t.Fatalf("no fan-hot alarm on %s among %+v", instance, all)
	return storage.Alarm{}
}

// firing reports whether the rule holds a firing on instance.
func (r *tableRig) firing(t *testing.T, instance string) bool {
	t.Helper()
	return r.count(t, `select count(*) from component_event_rule_firing f join component_event_rule x on x.id = f.rule_id
		where x.name = 'fan-hot' and f.component_id = $1::uuid and f.instance = '`+instance+`'`) == 1
}

// clearAudit is the reason the alarm's clear audit row carries, and its
// actor, failing when the alarm has no clear row.
func (r *tableRig) clearAudit(t *testing.T, alarmID string) (reason string, actor *string) {
	t.Helper()
	// The evaluator's clear writes no audit row (#3357): its cause rides the
	// rule's clear event, which the alarm's timeline reads.
	var n int
	if err := r.conn.QueryRow(r.ctx, `select count(*) from audit_log where resource = 'alarm' and resource_id = $1 and verb in ('create', 'update')`, alarmID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("the evaluator's clear wrote %d audit rows (%v), want none", n, err)
	}
	var raw []byte
	if err := r.conn.QueryRow(r.ctx, `select e.attributes from event e join event_type ty on ty.id = e.event_type_id
		where ty.name = 'rule-cleared' and e.alarm_id = $1::uuid order by e.id desc limit 1`, alarmID).Scan(&raw); err != nil {
		t.Fatalf("the alarm's clear event: %v", err)
	}
	var img map[string]any
	_ = json.Unmarshal(raw, &img)
	reason, _ = img["reason"].(string)
	return reason, nil
}

// timeline is the alarm's timeline lines as what plus message.
func (r *tableRig) timeline(t *testing.T, a storage.Alarm) []string {
	t.Helper()
	entries, err := r.gw.AlarmTimeline(r.ctx, a.ComponentID, a.ID, storage.RecipientView{All: true})
	if err != nil {
		t.Fatalf("alarm timeline: %v", err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.What+": "+e.Message)
	}
	return out
}

func hasLine(lines []string, prefix, contains string) bool {
	for _, l := range lines {
		if strings.HasPrefix(l, prefix) && strings.Contains(l, contains) {
			return true
		}
	}
	return false
}

func TestAnAlarmOnAnInstanceThatGoesMissingIsHeldAndAnnotated(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	r.hot(t)
	r.read(t, map[string]float64{"f1": 1200, "f2": 1400}, "f1", "f2")
	if a := r.alarm(t, "f2"); !a.Active() || a.InstanceMissingSince != nil {
		t.Fatalf("f2 over 1300: want its alarm open and not held, got %+v", a)
	}

	r.read(t, map[string]float64{"f1": 1210}, "f1")
	f2 := r.row(t, "f2")
	a := r.alarm(t, "f2")
	if !a.Active() || !r.firing(t, "f2") {
		t.Fatalf("f2 missing: want its alarm held open and its firing kept, got %+v", a)
	}
	if a.InstanceMissingSince == nil || !a.InstanceMissingSince.Equal(*f2.missingSince) {
		t.Fatalf("f2 missing since %v: want the alarm annotated with it, got %v", f2.missingSince, a.InstanceMissingSince)
	}
	if lines := r.timeline(t, a); !hasLine(lines, "hold: ", "instance f2 missing since") {
		t.Fatalf("the held alarm's timeline: want a hold line naming the instance, got %q", lines)
	}

	// A further read without it changes nothing: still held, one hold line.
	r.read(t, map[string]float64{"f1": 1220}, "f1")
	if a := r.alarm(t, "f2"); !a.Active() || a.InstanceMissingSince == nil || !a.InstanceMissingSince.Equal(*f2.missingSince) {
		t.Fatalf("f2 still missing: want the alarm held as it was, got %+v", a)
	}
	if n := r.count(t, `select count(*) from audit_log where resource = 'alarm' and verb = 'hold' and resource_id = '`+a.ID+`' and $1::uuid is not null`); n != 1 {
		t.Fatalf("a second read without f2: %d hold audit rows, want still one", n)
	}
	// The live row's alarm, had it one, is no business of the hold: f1 has none.
	if n := r.count(t, `select count(*) from alarm where component_id = $1::uuid and cleared_at is null`); n != 1 {
		t.Fatalf("%d open alarms, want f2's alone", n)
	}
}

func TestAReturningRowLeavesTheHeldAlarmOpenAndClearsItsAnnotation(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	r.hot(t)
	r.read(t, map[string]float64{"f1": 1200, "f2": 1400}, "f1", "f2")
	r.read(t, map[string]float64{"f1": 1210}, "f1")
	held := r.alarm(t, "f2")

	r.read(t, map[string]float64{"f1": 1220, "f2": 1500}, "f1", "f2")
	a := r.alarm(t, "f2")
	if a.ID != held.ID || !a.Active() || a.InstanceMissingSince != nil {
		t.Fatalf("f2 back, still hot: want the same alarm open with no annotation, got %+v (held %s)", a, held.ID)
	}
	if lines := r.timeline(t, a); !hasLine(lines, "resume: ", "instance f2 returned") {
		t.Fatalf("the alarm's timeline after f2 returned: want a resume line, got %q", lines)
	}
	// Back and cool: the rule clears it as any sample would.
	r.read(t, map[string]float64{"f1": 1230, "f2": 1250}, "f1", "f2")
	if a := r.alarm(t, "f2"); a.Active() {
		t.Fatalf("f2 back under 1300: want its alarm cleared by the rule, got %+v", a)
	}
}

// A row that ended is not a row that returned (the review of PR 2): the
// expiry sweep ends the row and releases its alarms in separate
// transactions, and a release can fail and wait for the next sweep. A
// complete read landing in between finds the alarm still open and no longer
// held (an ended row is neither missing nor live), and must not say the
// instance returned.
func TestAnEndedRowWritesNoResumeOnItsHeldAlarm(t *testing.T) {
	t.Parallel()
	r := newTableRig(t)
	r.hot(t)
	r.read(t, map[string]float64{"f1": 1200, "f2": 1400}, "f1", "f2")
	r.read(t, map[string]float64{"f1": 1210}, "f1")
	held := r.alarm(t, "f2")
	if _, err := r.conn.Exec(r.ctx, `update table_instance set ended_at = now(), end_reason = 'expired' where instance = 'f2'`); err != nil {
		t.Fatalf("end f2's row: %v", err)
	}
	r.read(t, map[string]float64{"f1": 1220}, "f1")
	if lines := r.timeline(t, held); hasLine(lines, "resume: ", "instance f2 returned") {
		t.Fatalf("f2 ended, its alarm not yet released: want no resume line, got %q", lines)
	}
}
