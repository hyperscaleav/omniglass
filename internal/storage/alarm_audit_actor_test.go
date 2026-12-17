package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The audit log records what people (and their tokens) change (#3357, amending
// ADR-0145). An alarm the evaluator opens or clears writes the alarm row and
// its events and no audit row; every change a person makes still writes one,
// naming them.

func alarmAudit(t *testing.T, r *transitionRig, alarm, verb string) int {
	t.Helper()
	return count(t, r.f.conn, `select count(*) from audit_log where resource = 'alarm' and resource_id = '`+alarm+`' and verb = '`+verb+`'`)
}

func TestEvaluatorAlarmTransitionsWriteNoAuditRow(t *testing.T) {
	t.Parallel()
	r := newTransitionRig(t)
	r.rule(storage.EventRuleSpec{Name: "quiet", Severity: "high", Message: "bar unreachable", ClearEventType: "rule-cleared"})
	r.observe("tcp", "down")
	alarm := r.openAlarm("tcp")
	if alarm == "" {
		t.Fatal("the evaluator opened no alarm")
	}
	if n := count(t, r.f.conn, `select count(*) from audit_log where resource = 'alarm' and resource_id = '`+alarm+`'`); n != 0 {
		t.Fatalf("the evaluator's raise wrote %d audit rows, want none", n)
	}
	r.observe("tcp", "up")
	if r.openAlarm("tcp") != "" {
		t.Fatal("the alarm did not clear")
	}
	if n := count(t, r.f.conn, `select count(*) from audit_log where resource = 'alarm' and resource_id = '`+alarm+`'`); n != 0 {
		t.Fatalf("the evaluator's clear wrote %d audit rows, want none", n)
	}
	if evs := r.events(); len(evs) != 2 || evs[0].key != "rule-fired" || evs[1].key != "rule-cleared" {
		t.Fatalf("events %+v, want fired then cleared", evs)
	}
	if got := scalar(t, r.f.conn, `select (cleared_at is not null)::text from alarm where id = '`+alarm+`'`); got != "true" {
		t.Fatalf("alarm row cleared = %s, want true", got)
	}

	// The timeline of that transition reads its events alone.
	bar := scalar(t, r.f.conn, `select id::text from component where name = 'bar-1'`)
	got, err := r.f.gw.AlarmTimeline(r.ctx, bar, alarm, storage.RecipientView{All: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Kind != "event" || got[0].What != "rule-fired" || got[0].Rule != "quiet" ||
		got[1].Kind != "event" || got[1].What != "rule-cleared" || got[1].Rule != "quiet" {
		t.Fatalf("timeline = %+v, want the fire and clear events naming the rule", got)
	}
	if got[0].Message != "bar unreachable" || got[0].Instance != "tcp" {
		t.Errorf("fire entry = %+v, want the rule's message on tcp", got[0])
	}
}

func TestPeoplesAlarmChangesStillWriteAnAuditRow(t *testing.T) {
	t.Parallel()
	r := newTransitionRig(t)
	editor := r.editor()
	r.rule(storage.EventRuleSpec{Name: "people", Severity: "high", ClearEventType: "rule-cleared"})
	r.observe("tcp", "down")
	ruled := r.openAlarm("tcp")

	if _, err := r.f.gw.AcknowledgeAlarm(r.ctx, editor, "bar-1", ruled); err != nil {
		t.Fatal(err)
	}
	if n := alarmAudit(t, r, ruled, "acknowledge"); n != 1 {
		t.Fatalf("acknowledge wrote %d audit rows, want 1", n)
	}

	hand, err := r.f.gw.RaiseAlarm(r.ctx, editor, "bar-1", storage.AlarmSpec{Severity: "high", Message: "by hand", DedupKey: "hand"})
	if err != nil {
		t.Fatal(err)
	}
	if got := scalar(t, r.f.conn, `select actor_username from audit_log where resource = 'alarm' and verb = 'create' and resource_id = '`+hand.ID+`'`); got != "root" {
		t.Fatalf("the hand raise is audited as %q, want root", got)
	}
	if err := r.f.gw.ClearAlarm(r.ctx, editor, "bar-1", hand.ID); err != nil {
		t.Fatal(err)
	}
	if got := scalar(t, r.f.conn, `select actor_username from audit_log where resource = 'alarm' and verb = 'update' and resource_id = '`+hand.ID+`'`); got != "root" {
		t.Fatalf("the manual clear is audited as %q, want root", got)
	}

	// A rule edit that turns the severity off clears the rule's alarm as the editor.
	if _, err := r.f.gw.UpdateEventRule(r.ctx, editor, r.name, storage.EventRulePatch{Severity: ptrString("")}, r.f.all); err != nil {
		t.Fatal(err)
	}
	if got := scalar(t, r.f.conn, `select actor_username from audit_log where resource = 'alarm' and verb = 'update' and resource_id = '`+ruled+`'`); got != "root" {
		t.Fatalf("the edit-caused clear is audited as %q, want root", got)
	}
	// And turning it back on opens one as the editor (covered by TestRuleEdgeSeverityToggle too).
	if _, err := r.f.gw.UpdateEventRule(r.ctx, editor, r.name, storage.EventRulePatch{Severity: ptrString("high")}, r.f.all); err != nil {
		t.Fatal(err)
	}
	again := r.openAlarm("tcp")
	if got := scalar(t, r.f.conn, `select actor_username from audit_log where resource = 'alarm' and verb = 'create' and resource_id = '`+again+`'`); got != "root" {
		t.Fatalf("the edit-caused open is audited as %q, want root", got)
	}
}

func TestSystemAlarmAuditFollowsTheActor(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	conn, err := pgx.Connect(context.Background(), f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	auditRows := func(id string) int {
		t.Helper()
		var n int
		if err := conn.QueryRow(f.ctx, `select count(*) from audit_log where resource = 'alarm' and resource_id = $1`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	a := f.raise(t, "high")
	if n := auditRows(a.ID); n != 0 {
		t.Fatalf("the evaluator's system raise wrote %d audit rows, want none", n)
	}
	if ok, err := f.gw.ExportClearSystemAlarm(f.ctx, f.sysID, a.ID, storage.ClearReasonResolved); err != nil || !ok {
		t.Fatalf("clear = %v, %v", ok, err)
	}
	if n := auditRows(a.ID); n != 0 {
		t.Fatalf("the evaluator's system clear wrote %d audit rows, want none", n)
	}

	person := ackActor(t, f.dsn, "editor-1")
	b, _, err := f.gw.ExportRaiseSystemAlarmAs(f.ctx, person, f.sysID, storage.SystemAlarmSpec{Severity: "high", Message: "m", DedupKey: "edit-raise"})
	if err != nil {
		t.Fatal(err)
	}
	if n := auditRows(b.ID); n != 1 {
		t.Fatalf("a person's system raise wrote %d audit rows, want 1", n)
	}
	if _, err := f.gw.AcknowledgeSystemAlarm(f.ctx, person, f.sysID, b.ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := f.gw.ExportClearSystemAlarmAs(f.ctx, person, f.sysID, b.ID, storage.ClearReasonRule); err != nil || !ok {
		t.Fatalf("clear as person = %v, %v", ok, err)
	}
	if n := auditRows(b.ID); n != 3 {
		t.Fatalf("a person's raise, acknowledge and clear wrote %d audit rows, want 3", n)
	}
}

// A snooze ending at its deadline is the platform's, and writes no audit row;
// a person's unsnooze still does.
func TestASnoozeEndingAtItsDeadlineWritesNoAuditRow(t *testing.T) {
	t.Parallel()
	f := newNotifyFixture(t)
	a, err := f.gw.RaiseAlarm(f.ctx, "", "display-1", storage.AlarmSpec{Severity: "high", Message: "no video", DedupKey: "video"})
	if err != nil {
		t.Fatal(err)
	}
	person := ackActor(t, f.dsn, "snoozer")
	f.snoozeAndExpire(t, "display-1", a.ID)
	if n, err := f.gw.EndExpiredSnoozes(f.ctx, 10); err != nil || n != 1 {
		t.Fatalf("the sweep ended %d (%v), want the one expired snooze", n, err)
	}
	if n := auditRows(t, f.dsn, "snooze-end", a.ID); n != 0 {
		t.Fatalf("the deadline's snooze-end wrote %d audit rows, want none", n)
	}
	if _, err := f.gw.SnoozeAlarm(f.ctx, person, "display-1", a.ID, time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.UnsnoozeAlarm(f.ctx, person, "display-1", a.ID); err != nil {
		t.Fatal(err)
	}
	if n := auditRows(t, f.dsn, "unsnooze", a.ID); n != 1 {
		t.Fatalf("a person's unsnooze wrote %d audit rows, want 1", n)
	}
}
