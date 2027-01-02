package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// sysAlarmFixture is one room's classroom: a standard with a projection slot
// (outage impact) staffed by a projector, the system conforming to it.
type sysAlarmFixture struct {
	gw         *storage.PG
	dsn        string
	ctx        context.Context
	all        scope.Set
	sysID      string
	projector  string
	projectorN string
}

func newSysAlarmFixture(t *testing.T) *sysAlarmFixture {
	t.Helper()
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	f := &sysAlarmFixture{gw: gw, dsn: dsn, ctx: ctx, all: scope.Set{All: true}, projectorN: "proj-1"}
	if _, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: "hq", LocationType: "campus"}, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if err := gw.UpsertStandard(ctx, storage.Standard{Name: "classroom-std", Label: "Classroom"}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.SetSystemSlot(ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{
		Name: "projection", Quorum: new(1), AcceptedTypes: []string{"projector"},
	}); err != nil {
		t.Fatal(err)
	}
	std := "classroom-std"
	sys, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "room-101", StandardID: &std, LocationName: strptr("hq")}, f.all, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	f.sysID = sys.ID
	prod := storagetest.MintProduct(t, ctx, gw, "projector").Name
	c, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: f.projectorN, ProductName: &prod}, f.all, f.all, f.all, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	f.projector = c.ID
	if err := gw.AssignSlot(ctx, "", "room-101", "projection", f.projectorN, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *sysAlarmFixture) healthReport(t *testing.T, compRead scope.Set) *storage.HealthReport {
	t.Helper()
	rep, err := f.gw.SystemHealth(f.ctx, "room-101", storage.HealthRange{Window: time.Hour}, f.all, compRead)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func (f *sysAlarmFixture) raise(t *testing.T, severity string) *storage.Alarm {
	t.Helper()
	a, created, err := f.gw.ExportRaiseSystemAlarm(f.ctx, f.sysID, storage.SystemAlarmSpec{Severity: severity,
		Message: "No picture on the expected input", DedupKey: "standard-rule:test",
		Slots: []storage.AlarmSlot{{Slot: "projection", ComponentID: f.projector}}})
	if err != nil {
		t.Fatal(err)
	}
	if !created {
		t.Fatal("the first raise landed on an open alarm")
	}
	return a
}

// An open system alarm at an outage level takes a fully staffed system to
// outage, the report naming it beside the slots; clearing it returns the
// system to the worst of its slots, and both transitions are recorded (#3204).
func TestASystemAlarmMovesItsSystemsHealth(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	if got := f.healthReport(t, f.all).Verdict; got != "healthy" {
		t.Fatalf("staffed system before any alarm = %s, want healthy", got)
	}
	a := f.raise(t, "high")
	if a.OwnerKind != "system" || a.SystemID != f.sysID || a.ComponentID != "" {
		t.Fatalf("raised alarm owner = %q system %q component %q, want the system's", a.OwnerKind, a.SystemID, a.ComponentID)
	}
	rep := f.healthReport(t, f.all)
	if rep.Verdict != "outage" {
		t.Fatalf("with a high system alarm the system reads %s, want outage", rep.Verdict)
	}
	if rep.Cause != "own" {
		t.Errorf("cause = %q, want own", rep.Cause)
	}
	if len(rep.Alarms) != 1 || len(rep.Alarms[0].Slots) != 1 || rep.Alarms[0].Slots[0].ComponentName != f.projectorN {
		t.Fatalf("report alarms = %+v, want the system alarm naming projection and %s", rep.Alarms, f.projectorN)
	}
	if rep.Reason == "no slot is impaired" {
		t.Errorf("reason = %q, want the alarm named", rep.Reason)
	}
	// A second raise of the same identity lands on the open alarm.
	if _, created, err := f.gw.ExportRaiseSystemAlarm(f.ctx, f.sysID, storage.SystemAlarmSpec{Severity: "high", Message: "again", DedupKey: "standard-rule:test"}); err != nil || created {
		t.Fatalf("re-raise created=%v err=%v, want the open alarm back", created, err)
	}
	if ok, err := f.gw.ExportClearSystemAlarm(f.ctx, f.sysID, a.ID, storage.ClearReasonResolved); err != nil || !ok {
		t.Fatalf("clear = %v, %v", ok, err)
	}
	rep = f.healthReport(t, f.all)
	if rep.Verdict != "healthy" || len(rep.Alarms) != 0 {
		t.Fatalf("after clearing the system reads %s with %d alarms, want healthy and none", rep.Verdict, len(rep.Alarms))
	}
	var values []string
	for _, tr := range rep.Transitions {
		values = append(values, tr.Value)
	}
	if len(values) < 2 || values[len(values)-2] != "outage" || values[len(values)-1] != "healthy" {
		t.Fatalf("recorded transitions = %v, want ... outage, healthy", values)
	}
}

// A system alarm is read by whoever reads its system; the member it names is
// named only within the reader's component read (#3204, #3040's rule).
func TestASystemAlarmIsReadWithItsSystem(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	a := f.raise(t, "average")
	got, err := f.gw.ListSystemAlarms(f.ctx, f.sysID, storage.AlarmRange{Window: time.Hour}, 50, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != a.ID || got[0].Slots[0].ComponentName != f.projectorN {
		t.Fatalf("system alarms with full read = %+v, want the alarm naming the projector", got)
	}
	hidden, err := f.gw.ListSystemAlarms(f.ctx, f.sysID, storage.AlarmRange{Window: time.Hour}, 50, scope.Set{}, scope.Set{All: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(hidden) != 1 || hidden[0].Slots[0].Slot != "projection" || hidden[0].Slots[0].ComponentName != "" || hidden[0].Slots[0].ComponentID != "" {
		t.Fatalf("system alarms without the member's read = %+v, want the slot named and the member not", hidden)
	}
	// The fleet queue: in with the system's read, out without it.
	in, _, err := f.gw.ListFleetAlarms(f.ctx, scope.Set{All: true}, f.all, storage.AlarmFilter{}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(in) != 1 || in[0].SystemName != "room-101" || len(in[0].SystemIDs) != 1 {
		t.Fatalf("fleet queue with the system's read = %+v, want the system alarm", in)
	}
	other := scope.Set{IDs: []string{f.projector}}
	out, _, err := f.gw.ListFleetAlarms(f.ctx, scope.Set{All: true}, other, storage.AlarmFilter{}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 0 {
		t.Fatalf("fleet queue outside the system's read = %+v, want none", out)
	}
}

// An action rule matching a system alarm notifies once on its raise and once
// on its clear, its facts naming the system and the slots (#3204).
func TestAnActionRuleNotifiesOnASystemAlarm(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	if _, err := f.gw.CreateNotificationTarget(f.ctx, "", storage.NotificationTargetSpec{Name: "hook", Kind: storage.ChannelWebhook,
		URL: "https://hooks.example.com/ops"}, f.all, storage.SecretUse{}, storage.PeopleUse{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateActionRule(f.ctx, "", storage.ActionRuleSpec{Name: "page-rooms", On: []string{"raised", "cleared"},
		When: `system != "" && slots == "projection"`, Targets: []string{"hook"}}, f.all); err != nil {
		t.Fatal(err)
	}
	a := f.raise(t, "high")
	if _, err := f.gw.ExportClearSystemAlarm(f.ctx, f.sysID, a.ID, storage.ClearReasonResolved); err != nil {
		t.Fatal(err)
	}
	ns, err := f.gw.ListNotifications(f.ctx, storage.NotificationFilter{AlarmID: a.ID}, scope.Set{}, f.all, storage.RecipientView{All: true})
	if err != nil {
		t.Fatal(err)
	}
	var transitions []string
	for _, n := range ns {
		transitions = append(transitions, n.Transition)
		if n.SystemName != "room-101" || n.ComponentID != "" {
			t.Errorf("notification owner = system %q component %q, want the system's", n.SystemName, n.ComponentID)
		}
	}
	if len(transitions) != 2 {
		t.Fatalf("notifications = %v, want one raised and one cleared", transitions)
	}
	none, err := f.gw.ListNotifications(f.ctx, storage.NotificationFilter{AlarmID: a.ID}, f.all, scope.Set{}, storage.RecipientView{All: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(none) != 0 {
		t.Fatalf("notifications read without the system's read = %d, want none", len(none))
	}
}

// Changing what a level declares moves a system whose own alarm is open at it
// (#3204): the level's recompute reaches the system, not only components.
func TestALevelsEffectMovesASystemAlarmedAtIt(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	if _, err := f.gw.CreateSeverityLevel(f.ctx, "", storage.SeverityLevel{Name: "room-down", Rank: 45, Color: "darkred", HealthEffect: "outage"}, f.all); err != nil {
		t.Fatal(err)
	}
	f.raise(t, "room-down")
	if got := f.healthReport(t, f.all).Verdict; got != "outage" {
		t.Fatalf("at an outage level the system reads %s", got)
	}
	none := "none"
	if _, err := f.gw.UpdateSeverityLevel(f.ctx, "", "room-down", storage.SeverityLevelPatch{HealthEffect: &none}, f.all); err != nil {
		t.Fatalf("change the level's effect under an open system alarm: %v", err)
	}
	rep := f.healthReport(t, f.all)
	if rep.Verdict != "healthy" || rep.Transitions[len(rep.Transitions)-1].Value != "healthy" {
		t.Fatalf("after the level moved to none the system reads %s, recorded %v", rep.Verdict, rep.Transitions)
	}
}

// The fleet queue's location filter keeps a nested system's own alarm: it
// sits where its parent system does (#3204).
func TestTheQueuesLocationFilterKeepsANestedSystemsAlarm(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	parent := "room-101"
	sub, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: "room-101-sub", MemberOf: &parent, MemberOfWrite: everything}, f.all, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.gw.ExportRaiseSystemAlarm(f.ctx, sub.ID, storage.SystemAlarmSpec{Severity: "average", Message: "nested", DedupKey: "nested"}); err != nil {
		t.Fatal(err)
	}
	got, _, err := f.gw.ListFleetAlarms(f.ctx, f.all, f.all, storage.AlarmFilter{Location: "hq", LocationRead: f.all}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].SystemName != "room-101-sub" {
		t.Fatalf("queue filtered to hq = %+v, want the nested system's alarm", got)
	}
}

// A system's alarm is snoozed on its identity (Fred's ruling on #3200):
// while snoozed its notifications are written suppressed, and unsnoozing a
// still-raised alarm announces it again.
func TestASystemAlarmIsSnoozedOnItsIdentity(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	if _, err := f.gw.CreateNotificationTarget(f.ctx, "", storage.NotificationTargetSpec{Name: "hook", Kind: storage.ChannelWebhook,
		URL: "https://hooks.example.com/ops"}, f.all, storage.SecretUse{}, storage.PeopleUse{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateActionRule(f.ctx, "", storage.ActionRuleSpec{Name: "page-rooms", On: []string{"raised", "cleared"},
		When: `system != ""`, Targets: []string{"hook"}}, f.all); err != nil {
		t.Fatal(err)
	}
	a := f.raise(t, "high")
	snoozed, err := f.gw.SnoozeSystemAlarm(f.ctx, "", f.sysID, a.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if snoozed.SnoozedUntil == nil {
		t.Fatal("the snoozed system alarm reads no snooze")
	}
	if _, err := f.gw.ExportClearSystemAlarm(f.ctx, f.sysID, a.ID, storage.ClearReasonResolved); err != nil {
		t.Fatal(err)
	}
	status := func(alarmID string) map[string]string {
		t.Helper()
		ns, err := f.gw.ListNotifications(f.ctx, storage.NotificationFilter{AlarmID: alarmID}, scope.Set{}, f.all, storage.RecipientView{All: true})
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, n := range ns {
			out[n.Transition] = n.Status
		}
		return out
	}
	if got := status(a.ID); got["cleared"] != storage.NotificationSuppressed || got["raised"] == storage.NotificationSuppressed {
		t.Fatalf("notifications = %v, want the raise told and the clear suppressed under the snooze", got)
	}
	b := f.raise(t, "high")
	if got := status(b.ID); got["raised"] != storage.NotificationSuppressed {
		t.Fatalf("a re-raise under the snooze = %v, want suppressed", got)
	}
	if _, err := f.gw.UnsnoozeSystemAlarm(f.ctx, "", f.sysID, b.ID); err != nil {
		t.Fatal(err)
	}
	ns, err := f.gw.ListNotifications(f.ctx, storage.NotificationFilter{AlarmID: b.ID}, scope.Set{}, f.all, storage.RecipientView{All: true})
	if err != nil {
		t.Fatal(err)
	}
	told := 0
	for _, n := range ns {
		if n.Transition == "raised" && n.Status != storage.NotificationSuppressed {
			told++
		}
	}
	if told != 1 {
		t.Fatalf("after unsnoozing, %d raised rows told, want the alarm announced again once", told)
	}
}

// The official messages name the system on a system's alarm (#3923): the
// inbox shows them as written, so a blank name reads "[High] : ...".
func TestASystemAlarmsMessagesNameTheSystem(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	if _, err := f.gw.UpdateSystem(f.ctx, "", "room-101", storage.SystemPatch{Label: new("System 101")}, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateNotificationTarget(f.ctx, "", storage.NotificationTargetSpec{Name: "hook", Kind: storage.ChannelWebhook,
		URL: "https://hooks.example.com/ops"}, f.all, storage.SecretUse{}, storage.PeopleUse{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateActionRule(f.ctx, "", storage.ActionRuleSpec{Name: "page-systems", On: []string{"raised", "cleared"},
		When: `system != ""`, Targets: []string{"hook"}}, f.all); err != nil {
		t.Fatal(err)
	}
	a := f.raise(t, "high")
	if _, err := f.gw.ExportClearSystemAlarm(f.ctx, f.sysID, a.ID, storage.ClearReasonResolved); err != nil {
		t.Fatal(err)
	}
	ns, err := f.gw.ListNotifications(f.ctx, storage.NotificationFilter{AlarmID: a.ID}, scope.Set{}, f.all, storage.RecipientView{All: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(ns) != 2 {
		t.Fatalf("notifications = %d, want one raised and one cleared", len(ns))
	}
	for _, n := range ns {
		subject, verb := "[High] System 101: "+a.Message, "raised a"
		if n.Transition == "cleared" {
			subject, verb = "[Cleared] System 101: "+a.Message, "cleared its"
		}
		if n.Subject != subject {
			t.Errorf("%s subject = %q, want %q", n.Transition, n.Subject, subject)
		}
		if body := "System 101 at Hq " + verb + " High alarm: " + a.Message; n.Text != body {
			t.Errorf("%s text = %q, want %q", n.Transition, n.Text, body)
		}
	}
}

// A system's messages go with the system, so no list is left naming, or linking
// to, one that was deleted (#3989).
func TestADeletedSystemTakesItsMessagesWithIt(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	if _, err := f.gw.CreateNotificationTarget(f.ctx, "", storage.NotificationTargetSpec{Name: "hook", Kind: storage.ChannelWebhook,
		URL: "https://hooks.example.com/ops"}, f.all, storage.SecretUse{}, storage.PeopleUse{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateActionRule(f.ctx, "", storage.ActionRuleSpec{Name: "page-systems", On: []string{"raised"},
		When: `system != ""`, Targets: []string{"hook"}}, f.all); err != nil {
		t.Fatal(err)
	}
	f.raise(t, "high")
	count := func() int {
		ns, err := f.gw.ListNotifications(f.ctx, storage.NotificationFilter{Target: "hook"}, f.all, f.all, storage.RecipientView{All: true})
		if err != nil {
			t.Fatal(err)
		}
		return len(ns)
	}
	if got := count(); got != 1 {
		t.Fatalf("notifications before the delete = %d, want 1", got)
	}
	if err := f.gw.DeleteSystem(f.ctx, "", "room-101", f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if got := count(); got != 0 {
		t.Fatalf("notifications after the delete = %d, want none", got)
	}
}
