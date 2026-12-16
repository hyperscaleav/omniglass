package storage_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// sweep is one tick of the pipeline's system event pass (#3356), the way the
// server evaluates the rules.
func (f *sysAlarmFixture) sweep(t *testing.T) {
	t.Helper()
	if _, err := f.gw.CalcTick(f.ctx); err != nil {
		t.Fatal(err)
	}
}

// open is the system's open alarms raised by its standard rules.
func (f *sysAlarmFixture) open(t *testing.T) []storage.Alarm {
	t.Helper()
	got, err := f.gw.ListSystemAlarms(f.ctx, f.sysID, storage.AlarmRange{Window: time.Hour}, 50, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	var out []storage.Alarm
	for _, a := range got {
		if a.OwnerKind == "system" && a.ClearedAt == nil {
			out = append(out, a)
		}
	}
	return out
}

func (f *sysAlarmFixture) rule(t *testing.T, name, fire, clear string) {
	t.Helper()
	if _, err := createBoundRule(f.ctx, f.gw, "classroom-std", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: name, Label: sp(name),
		FireCriteria: sp(fire), ClearCriteria: sp(clear), Severity: sp("high")}); err != nil {
		t.Fatal(err)
	}
}

// clearReason reads the reason an alarm's clear audited.
func clearReason(t *testing.T, ctx context.Context, dsn, alarmID string) string {
	t.Helper()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var reason string
	// The evaluator's clear writes no audit row (#3357); the rule's clear
	// event carries the reason, and none means the condition resolved.
	if err := conn.QueryRow(ctx, `select coalesce(nullif(e.attributes->>'reason', ''), 'resolved') from event e
		join event_type ty on ty.id = e.event_type_id
		where e.alarm_id = $1::uuid and e.system_id is not null and ty.name = 'rule-cleared'`, alarmID).Scan(&reason); err != nil {
		t.Fatal(err)
	}
	return reason
}

// No picture on the expected input raises one alarm on the system naming
// the projection slot and the projector; it holds when the projector powers
// off with the signal still absent, and clears only when the signal returns
// (#3207, clear means resolved).
func TestNoPictureRaisesOnTheSystemAndClearsOnlyWhenResolved(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.rule(t, "no-picture", noPictureFire, noPictureClear)
	f.report(t, f.projectorN, "power-state", "on", "video-input", "hdmi1", "signal-state", "absent")
	f.sweep(t)
	open := f.open(t)
	if len(open) != 1 || len(open[0].Slots) != 1 || open[0].Slots[0].Slot != "projection" || open[0].Slots[0].ComponentName != f.projectorN {
		t.Fatalf("open system alarms = %+v, want one naming projection and %s", open, f.projectorN)
	}
	if open[0].RaisedByRule == nil || *open[0].RaisedByRule != "no-picture" || open[0].RaisedByRuleKind != "system_event_rule" {
		t.Fatalf("raised by %v (%s), want the standard rule no-picture", open[0].RaisedByRule, open[0].RaisedByRuleKind)
	}
	if v := f.healthReport(t, f.all).Verdict; v != "outage" {
		t.Fatalf("the room reads %s, want outage under a high system alarm", v)
	}
	f.report(t, f.projectorN, "power-state", "standby")
	f.sweep(t)
	if len(f.open(t)) != 1 {
		t.Fatal("the alarm cleared when the projector powered off; it must hold until the signal returns")
	}
	f.report(t, f.projectorN, "power-state", "on", "signal-state", "present")
	f.sweep(t)
	if len(f.open(t)) != 0 {
		t.Fatal("the alarm held after the signal returned")
	}
	if r := clearReason(t, f.ctx, f.dsn, open[0].ID); r != storage.ClearReasonResolved {
		t.Fatalf("clear reason = %q, want resolved", r)
	}
}

// Routing mismatch reads the processor's selection for the projector's
// output against the projector's input, and raises on the system.
func TestRoutingMismatchRaisesOnTheSystem(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.rule(t, "routing", routingFire, routingClear)
	f.report(t, f.projectorN, "video-input", "hdmi3")
	f.report(t, "core-1", "selected-source#out1", "hdmi1")
	f.sweep(t)
	open := f.open(t)
	if len(open) != 1 || len(open[0].Slots) != 2 {
		t.Fatalf("open = %+v, want one alarm naming both slots", open)
	}
	f.report(t, "core-1", "selected-source#out1", "hdmi3")
	f.sweep(t)
	if len(f.open(t)) != 0 {
		t.Fatal("routes agree and the alarm held")
	}
}

// Reassigning a member re-evaluates at once: the old member's alarm clears as
// replaced, not resolved.
func TestAReassignedMembersAlarmClearsAsReplaced(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.rule(t, "no-picture", noPictureFire, noPictureClear)
	f.report(t, f.projectorN, "power-state", "on", "video-input", "hdmi1", "signal-state", "absent")
	f.sweep(t)
	open := f.open(t)
	if len(open) != 1 {
		t.Fatalf("open = %d, want 1", len(open))
	}
	if err := f.gw.UnassignSlot(f.ctx, "", "room-101", "projection", f.projectorN, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if len(f.open(t)) != 0 {
		t.Fatal("the alarm on the member that left its slot stayed open")
	}
	if r := clearReason(t, f.ctx, f.dsn, open[0].ID); r != storage.ClearReasonReplaced {
		t.Fatalf("clear reason = %q, want replaced", r)
	}
}

// A member unassigned and assigned back before the sweep, its fault still
// holding, raises again (#3253 review): the unassign ends the rule's firing
// on it with its alarm, so the same fill fires afresh rather than reading as
// still fired with no alarm open.
func TestAMemberReassignedBeforeTheSweepRaisesAgain(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.rule(t, "no-picture", noPictureFire, noPictureClear)
	f.report(t, f.projectorN, "power-state", "on", "video-input", "hdmi1", "signal-state", "absent")
	f.sweep(t)
	if len(f.open(t)) != 1 {
		t.Fatal("no alarm before the unassign")
	}
	if err := f.gw.UnassignSlot(f.ctx, "", "room-101", "projection", f.projectorN, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.AssignSlot(f.ctx, "", "room-101", "projection", f.projectorN, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	if n := len(f.open(t)); n != 1 {
		t.Fatalf("the member back in its slot, still dark: %d alarms open, want 1", n)
	}
	if got := strings.Join(f.ruleEvents(t, "room-101"), ","); got != "rule-fired +alarm,rule-cleared +alarm,rule-fired +alarm" {
		t.Fatalf("events = %s, want the replaced firing ended and a new one", got)
	}
}

// A slot with two members is evaluated once per member: one dark display, one
// alarm naming it; fixing it clears that alarm only.
func TestAMultiMemberSlotIsEvaluatedPerMember(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "projection", Quorum: new(2), Capacity: intp(2)}); err != nil {
		t.Fatal(err)
	}
	prod := storagetest.MintProduct(t, f.ctx, f.gw, "projector").Name
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "proj-2", ProductName: &prod}, f.all, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.AssignSlot(f.ctx, "", "room-101", "projection", "proj-2", f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.rule(t, "no-picture", noPictureFire, noPictureClear)
	f.report(t, f.projectorN, "power-state", "on", "video-input", "hdmi1", "signal-state", "absent")
	f.report(t, "proj-2", "power-state", "on", "video-input", "hdmi1", "signal-state", "present")
	f.sweep(t)
	open := f.open(t)
	if len(open) != 1 || open[0].Slots[0].ComponentName != f.projectorN {
		t.Fatalf("open = %+v, want one alarm naming %s", open, f.projectorN)
	}
	f.report(t, "proj-2", "signal-state", "absent")
	f.sweep(t)
	if n := len(f.open(t)); n != 2 {
		t.Fatalf("two dark projectors = %d alarms, want 2", n)
	}
	f.report(t, f.projectorN, "signal-state", "present")
	f.sweep(t)
	if open := f.open(t); len(open) != 1 || open[0].Slots[0].ComponentName != "proj-2" {
		t.Fatalf("after fixing %s, open = %+v, want proj-2's alone", f.projectorN, open)
	}
}

// A rule reading an empty slot neither fires nor clears.
func TestARuleOverAnEmptySlotDoesNotApply(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "room-mic"}); err != nil {
		t.Fatal(err)
	}
	f.rule(t, "mic-off", `slot["room-mic"]["power-state"] == "off" || slot.projection["power-state"] == "on"`, `false`)
	f.report(t, f.projectorN, "power-state", "on")
	f.sweep(t)
	for _, a := range f.open(t) {
		if *a.RaisedByRule == "mic-off" {
			t.Fatalf("a rule over an empty slot raised %+v", a)
		}
	}
}

// A sample of a key no standard rule reads, or on a component in no
// conforming system, does no standard-rule work (a counter, as CompileCount
// is for event rules).
func TestASampleNoRuleReadsDoesNoStandardRuleWork(t *testing.T) {
	// Serial: the mark and evaluate counters are the process's, so a parallel test's marks would count.
	f := newRuleFixture(t)
	f.rule(t, "no-picture", noPictureFire, noPictureClear)
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "loose-1"}, f.all, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.sweep(t) // drain what the setup marked
	marks, evaluated := storage.StandardRuleMarkCount(), storage.StandardRuleEvaluationCount()
	f.report(t, "loose-1", "signal-state", "absent")
	f.report(t, f.projectorN, "lamp-state", "ok")
	f.sweep(t)
	if storage.StandardRuleMarkCount() != marks || storage.StandardRuleEvaluationCount() != evaluated {
		t.Fatalf("unread samples marked %d and evaluated %d systems, want none",
			storage.StandardRuleMarkCount()-marks, storage.StandardRuleEvaluationCount()-evaluated)
	}
}

// A metric a rule reads is evaluated too, however many samples land before the
// sweep: the system is marked once (Fred's ruling: coalesced per tick).
func TestAMetricRuleIsEvaluatedOncePerTick(t *testing.T) {
	// Serial: the mark and evaluate counters are the process's, so a parallel test's marks would count.
	f := newRuleFixture(t)
	f.rule(t, "lamp-hours", `slot.projection["light-source-hours"] > 20000`, `slot.projection["light-source-hours"] < 19000`)
	f.sweep(t)
	evaluated := storage.StandardRuleEvaluationCount()
	for i := range 3 {
		if err := insertMetrics(f.ctx, f.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: f.projectorN,
			Key: "light-source-hours", Value: float64(21000 + i), TS: time.Now().UTC().Add(time.Duration(i) * time.Millisecond)}}); err != nil {
			t.Fatal(err)
		}
	}
	f.sweep(t)
	if n := storage.StandardRuleEvaluationCount() - evaluated; n < 1 || n > 1 {
		t.Fatalf("three metric samples evaluated the system %d times in one tick, want once", n)
	}
	if len(f.open(t)) != 1 {
		t.Fatal("the lamp-hours rule did not raise on the metric")
	}
}

func intp(n int) *int { return &n }

// A mark lost between the sample's commit and the process noting it (a
// dropped hook) costs a tick, never an alarm: the next housekeeping pass's
// reconcile finds the row no landing noted and evaluates its system, so the
// alarm lands within one housekeeping interval and a tick (#3535).
func TestALostMarkIsCaughtWithinAHousekeepingPass(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	const every = time.Second
	f.gw.ExportSetHousekeepingEvery(every)
	f.rule(t, "no-picture", noPictureFire, noPictureClear)
	f.sweep(t)
	f.gw.ExportDropStandardMarks(true)
	f.report(t, f.projectorN, "power-state", "on", "video-input", "hdmi1", "signal-state", "absent")
	f.gw.ExportDropStandardMarks(false)
	start := time.Now()
	for len(f.open(t)) == 0 {
		if time.Since(start) > every+time.Second {
			t.Fatalf("a sample whose mark was lost raised nothing within %s", every+time.Second)
		}
		f.sweep(t)
		time.Sleep(50 * time.Millisecond)
	}
	if _, marks := f.gw.ExportReconcileCounts(); marks == 0 {
		t.Fatal("the alarm landed but the reconcile marked nothing; the lost mark was not what raised it")
	}
}

// A mark lost to a crash is caught by the process after it: its first pass
// reads back over the newest property rows (#3535).
func TestALostMarkIsCaughtByTheNextProcess(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.rule(t, "no-picture", noPictureFire, noPictureClear)
	f.sweep(t)
	f.gw.ExportDropStandardMarks(true)
	f.report(t, f.projectorN, "power-state", "on", "video-input", "hdmi1", "signal-state", "absent")
	next, err := storage.NewPG(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(next.Close)
	if _, err := next.CalcTick(f.ctx); err != nil {
		t.Fatal(err)
	}
	if len(f.open(t)) != 1 {
		t.Fatal("the next process's first pass did not evaluate the system whose mark the crash lost")
	}
}

// A system the landing already marked is not marked again by the reconcile:
// the housekeeping pass costs what a plain pass costs (#3535).
func TestTheReconcileDoesNotRedoTheLandingsMarks(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.gw.ExportSetHousekeepingEvery(0)
	f.rule(t, "no-picture", noPictureFire, noPictureClear)
	f.sweep(t)
	_, before := f.gw.ExportReconcileCounts()
	f.report(t, f.projectorN, "power-state", "on", "video-input", "hdmi1", "signal-state", "absent")
	f.sweep(t)
	f.sweep(t)
	if len(f.open(t)) != 1 {
		t.Fatal("the landing's mark raised nothing")
	}
	if _, after := f.gw.ExportReconcileCounts(); after != before {
		t.Fatalf("the reconcile marked %d systems the landing had already marked, want none", after-before)
	}
}

// With no system rule reading any key, the reconcile reads no property rows,
// however many land (#3535).
func TestTheReconcileReadsNothingWhenNoSystemRuleReadsAKey(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.gw.ExportSetHousekeepingEvery(0)
	for _, v := range []string{"absent", "present", "absent"} {
		f.report(t, f.projectorN, "power-state", "on", "signal-state", v)
		f.sweep(t)
	}
	if reads, _ := f.gw.ExportReconcileCounts(); reads != 0 {
		t.Fatalf("the reconcile read the property rows %d times with no system rule, want none", reads)
	}
}

// Two evaluators sharing one database (two server processes) never leave a stale
// alarm, whichever evaluates which sample, and a raise both make lands once.
func TestTwoEvaluatorsNeverLeaveAStaleAlarm(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	other, err := storage.NewPG(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(other.Close)
	f.rule(t, "no-picture", noPictureFire, noPictureClear)
	sweepOn := func(gw *storage.PG) {
		t.Helper()
		if err := gw.SweepStandardRules(f.ctx, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	// H1 evaluated on A, H2 on B, H1 again on A.
	f.report(t, f.projectorN, "power-state", "on", "video-input", "hdmi1", "signal-state", "present")
	sweepOn(f.gw)
	if err := insertProperties(f.ctx, other, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: f.projectorN,
		Key: "signal-state", Value: "absent", TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	sweepOn(other)
	if len(f.open(t)) != 1 {
		t.Fatal("B evaluated H2 and raised nothing")
	}
	f.report(t, f.projectorN, "signal-state", "present")
	sweepOn(f.gw)
	if len(f.open(t)) != 0 {
		t.Fatal("A evaluated H1 again and left B's alarm open")
	}
	// Both evaluate the same failing state: one alarm.
	f.report(t, f.projectorN, "signal-state", "absent")
	sweepOn(other)
	sweepOn(f.gw)
	if err := f.gw.ExportEvaluateSystem(f.ctx, f.sysID); err != nil {
		t.Fatal(err)
	}
	if err := other.ExportEvaluateSystem(f.ctx, f.sysID); err != nil {
		t.Fatal(err)
	}
	if n := len(f.open(t)); n != 1 {
		t.Fatalf("two evaluators of one failing state = %d alarms, want 1", n)
	}
}

// A routing rule that declares it explains no-picture is the root of the
// no-picture alarm on the same slot and member (#3209): both open, the
// consequence names the root, and the room's cause reads impacted.
func TestARoutingAlarmExplainsTheNoPictureAlarm(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.rule(t, "no-picture", noPictureFire, noPictureClear)
	if _, err := createBoundRule(f.ctx, f.gw, "classroom-std", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "routing", Label: sp("Routing mismatch"),
		FireCriteria: sp(routingFire), ClearCriteria: sp(routingClear), Severity: sp("high"), Explains: []string{"no-picture"}}); err != nil {
		t.Fatal(err)
	}
	f.report(t, f.projectorN, "power-state", "on", "video-input", "hdmi1", "signal-state", "absent")
	f.report(t, "core-1", "selected-source#out1", "hdmi2")
	f.sweep(t)
	open := f.open(t)
	if len(open) != 2 {
		t.Fatalf("open = %d, want the routing alarm and the no-picture alarm", len(open))
	}
	var root, consequence storage.Alarm
	for _, a := range open {
		if *a.RaisedByRule == "routing" {
			root = a
		} else {
			consequence = a
		}
	}
	if root.RootAlarmID != "" || consequence.RootAlarmID != root.ID || !consequence.Consequential() {
		t.Fatalf("routing root %q, no-picture root %q (consequential %v), want no-picture under routing", root.RootAlarmID, consequence.RootAlarmID, consequence.Consequential())
	}
	// Routing fixed, the picture still missing: the consequence stands on its own.
	f.report(t, "core-1", "selected-source#out1", "hdmi1")
	f.sweep(t)
	open = f.open(t)
	if len(open) != 1 || open[0].Consequential() {
		t.Fatalf("after the route is fixed, open = %+v, want the no-picture alarm alone, promoted", open)
	}
}

// Deleting a rule whose alarm roots another's leaves no consequence rooted
// under a cleared root: the delete marks the standard's systems, so the next
// tick promotes the consequence and pages it (#3200 review, finding 4).
func TestDeletingARootsRulePromotesItsConsequence(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.rule(t, "no-picture", noPictureFire, noPictureClear)
	if _, err := createBoundRule(f.ctx, f.gw, "classroom-std", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "routing", Label: sp("Routing mismatch"),
		FireCriteria: sp(routingFire), ClearCriteria: sp(routingClear), Severity: sp("high"), Explains: []string{"no-picture"}}); err != nil {
		t.Fatal(err)
	}
	f.report(t, f.projectorN, "power-state", "on", "video-input", "hdmi1", "signal-state", "absent")
	f.report(t, "core-1", "selected-source#out1", "hdmi2")
	f.sweep(t)
	if open := f.open(t); len(open) != 2 {
		t.Fatalf("open = %d, want the routing alarm and its consequence", len(open))
	}
	if err := f.gw.DeleteSystemEventRule(f.ctx, "", "routing", f.all); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	open := f.open(t)
	if len(open) != 1 || open[0].Consequential() {
		t.Fatalf("after the root's rule is deleted, open = %+v, want the no-picture alarm alone, promoted", open)
	}
}

// In a chain (root explains mid, mid explains leaf) every consequence is
// rooted under the ultimate root, whichever order the rules are evaluated in
// (#3200 review, finding 8): the leaf never raises unexplained, and no
// consequence is left under a root that is itself a consequence.
func TestAChainOfExplainedRulesRootsUnderTheUltimateRoot(t *testing.T) {
	t.Parallel()
	for name, names := range map[string][3]string{
		"root evaluated first": {"a-root", "b-mid", "c-leaf"},
		"mid evaluated first":  {"z-root", "b-mid", "c-leaf"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRuleFixture(t)
			absent := `slot.projection["signal-state"] == "absent"`
			present := `slot.projection["signal-state"] == "present"`
			// The leaf first, so each rule's explains names a rule that exists.
			for i := 2; i >= 0; i-- {
				spec := storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: names[i], FireCriteria: sp(absent), ClearCriteria: sp(present), Severity: sp("high")}
				if i < 2 {
					spec.Explains = []string{names[i+1]}
				}
				if _, err := createBoundRule(f.ctx, f.gw, "classroom-std", spec); err != nil {
					t.Fatal(err)
				}
			}
			f.report(t, f.projectorN, "signal-state", "absent")
			f.sweep(t)
			open := f.open(t)
			if len(open) != 3 {
				t.Fatalf("open = %d, want three", len(open))
			}
			var rootID string
			for _, a := range open {
				if *a.RaisedByRule == names[0] {
					rootID = a.ID
				}
			}
			for _, a := range open {
				switch {
				case a.ID == rootID && a.RootAlarmID != "":
					t.Fatalf("the root %s is rooted under %s", names[0], a.RootAlarmID)
				case a.ID != rootID && a.RootAlarmID != rootID:
					t.Fatalf("%s is rooted under %q, want the ultimate root %s", *a.RaisedByRule, a.RootAlarmID, rootID)
				}
			}
		})
	}
}

// A chain's leaf, raised before the alarm that explains it, is never left
// under a root that has cleared (#3200 review, round 2): when the root
// clears, the leaf goes under the middle alarm that still explains it.
func TestALeafStaysUnderAnOpenRootWhenTheChainsRootClears(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	mk := func(name, fire, clear string, explains ...string) {
		t.Helper()
		if _, err := createBoundRule(f.ctx, f.gw, "classroom-std", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: name,
			FireCriteria: sp(fire), ClearCriteria: sp(clear), Severity: sp("high"), Explains: explains}); err != nil {
			t.Fatal(err)
		}
	}
	mk("c-leaf", `slot.projection["signal-state"] == "absent"`, `slot.projection["signal-state"] == "present"`)
	mk("b-mid", `slot.projection["power-state"] == "on"`, `slot.projection["power-state"] != "on"`, "c-leaf")
	mk("a-root", `slot.projection["video-input"] == "hdmi9"`, `slot.projection["video-input"] != "hdmi9"`, "b-mid")
	byRule := func() map[string]storage.Alarm {
		out := map[string]storage.Alarm{}
		for _, a := range f.open(t) {
			out[*a.RaisedByRule] = a
		}
		return out
	}
	// The leaf first, while nothing explains it.
	f.report(t, f.projectorN, "signal-state", "absent", "power-state", "standby", "video-input", "hdmi1")
	f.sweep(t)
	if o := byRule(); len(o) != 1 || o["c-leaf"].RootAlarmID != "" {
		t.Fatalf("open = %+v, want the leaf alone, unrooted", o)
	}
	// Then the root and the middle: the whole chain under the root.
	f.report(t, f.projectorN, "power-state", "on", "video-input", "hdmi9")
	f.sweep(t)
	o := byRule()
	if len(o) != 3 || o["b-mid"].RootAlarmID != o["a-root"].ID || o["c-leaf"].RootAlarmID != o["a-root"].ID {
		t.Fatalf("open = %+v, want the middle and the leaf under the root", o)
	}
	// The root clears: the middle stands on its own, and the leaf goes under it.
	f.report(t, f.projectorN, "video-input", "hdmi1")
	f.sweep(t)
	o = byRule()
	if len(o) != 2 {
		t.Fatalf("open = %d, want the middle and the leaf", len(o))
	}
	if o["c-leaf"].RootAlarmID != o["b-mid"].ID {
		t.Fatalf("the leaf is under %q (root cleared at %v), want the middle %s", o["c-leaf"].RootAlarmID, o["c-leaf"].RootClearedAt, o["b-mid"].ID)
	}
}

// A system whose evaluation fails is evaluated again on the next tick (#3248
// review): its mark, a sample's in memory or a rule write's in
// system_event_rule_due, is spent only by an evaluation that commits.
func TestAFailedEvaluationIsEvaluatedAgainOnTheNextTick(t *testing.T) {
	t.Parallel()
	failOnce := func(f *sysAlarmFixture) {
		// The batch fails, and so does the per-system retry it falls back to:
		// the system is left for the next tick.
		var calls atomic.Int32
		f.gw.ExportSetEvaluationHook(func(string) error {
			if calls.Add(1) <= 2 {
				return errors.New("injected evaluation failure")
			}
			return nil
		})
	}
	t.Run("a sample's mark", func(t *testing.T) {
		t.Parallel()
		f := newRuleFixture(t)
		f.rule(t, "dark", `slot.projection["signal-state"] == "absent"`, `slot.projection["signal-state"] == "present"`)
		f.sweep(t)
		failOnce(f)
		f.report(t, f.projectorN, "signal-state", "absent")
		f.sweep(t)
		if n := len(f.open(t)); n != 0 {
			t.Fatalf("open = %d after the failed evaluation, want none", n)
		}
		f.sweep(t)
		if n := len(f.open(t)); n != 1 {
			t.Fatalf("open = %d on the next tick, want the alarm the failed evaluation owed", n)
		}
	})
	t.Run("a rule write's mark", func(t *testing.T) {
		t.Parallel()
		f := newRuleFixture(t)
		f.report(t, f.projectorN, "signal-state", "absent")
		f.sweep(t)
		failOnce(f)
		f.rule(t, "dark", `slot.projection["signal-state"] == "absent"`, `slot.projection["signal-state"] == "present"`)
		f.sweep(t)
		if n := len(f.open(t)); n != 0 {
			t.Fatalf("open = %d after the failed evaluation, want none", n)
		}
		f.sweep(t)
		if n := len(f.open(t)); n != 1 {
			t.Fatalf("open = %d on the next tick, want the alarm the failed evaluation owed", n)
		}
	})
}
