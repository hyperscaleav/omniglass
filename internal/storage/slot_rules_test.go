package storage_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Three shipped rules read every system, and a system's health is the worst of
// its open alarms (#3697).

// The boot seed writes five rules, each official, with zero sustains and bound at
// the platform: component-outage at high, component-degraded and the two a
// service has at average, and system-incomplete at warning. A fresh install starts switched.
func TestTheBootSeedShipsTheRulesBoundAtThePlatform(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	got := f.rows(t, `select r.namespace || '/' || r.name || ' ' || r.official || ' ' || coalesce(r.severity, '') || ' '
			|| extract(epoch from r.fire_sustain)::int || ' ' || extract(epoch from r.clear_sustain)::int || ' '
			|| exists (select 1 from system_event_rule_binding b where b.rule_id = r.id and b.platform and b.official)
		from system_event_rule r where r.namespace = 'builtin' order by r.name`)
	want := []string{"builtin/component-degraded true average 0 0 true", "builtin/component-outage true high 0 0 true",
		"builtin/not-listed-by-needed-service true average 0 0 true", "builtin/service-outage true average 0 0 true", "builtin/system-incomplete true warning 0 0 true"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("shipped system rules = %q, want %q", got, want)
	}
	if rows := f.rows(t, `select mode from system_health_switch`); len(rows) != 1 || rows[0] != "alarms" {
		t.Fatalf("a fresh install's switch rows = %v, want [alarms] (it starts switched)", rows)
	}
}

// A system overrides a slot's quorum beside its expected input, each set and
// withdrawn on its own: setting one keeps the other, and withdrawing one
// leaves the other. Each write is audited.
func TestASlotOverrideSetsAndWithdrawsEachFieldOnItsOwn(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	set := func(ov storage.SlotOverrideSpec) {
		t.Helper()
		if err := f.gw.SetSlotOverride(f.ctx, "", "room-101", "projection", ov, f.all, f.all); err != nil {
			t.Fatal(err)
		}
	}
	set(storage.SlotOverrideSpec{ExpectedInput: new("hdmi3")})
	set(storage.SlotOverrideSpec{Quorum: new(0)})
	got := effectiveSlot(t, f, "projection")
	if got.ExpectedInput != "hdmi3" || !got.ExpectedInputOverridden || got.Quorum != 0 || !got.QuorumOverridden || got.QuorumDefault != 1 {
		t.Fatalf("after setting the quorum: expected input %q (%v), quorum %d (%v, default %d), want hdmi3 kept and quorum 0 over 1",
			got.ExpectedInput, got.ExpectedInputOverridden, got.Quorum, got.QuorumOverridden, got.QuorumDefault)
	}
	set(storage.SlotOverrideSpec{Withdraw: []string{"expected_input"}})
	got = effectiveSlot(t, f, "projection")
	if got.ExpectedInputOverridden || got.Quorum != 0 || !got.QuorumOverridden {
		t.Fatalf("after withdrawing the expected input: expected input overridden %v, quorum %d (%v), want quorum 0 kept",
			got.ExpectedInputOverridden, got.Quorum, got.QuorumOverridden)
	}
	set(storage.SlotOverrideSpec{Withdraw: []string{"quorum"}})
	if got := effectiveSlot(t, f, "projection"); got.QuorumOverridden || got.Quorum != 1 {
		t.Fatalf("after withdrawing the quorum: %d (%v), want the standard's 1", got.Quorum, got.QuorumOverridden)
	}
	if n := f.rows(t, `select count(*)::text from audit_log where resource = 'system_slot_override'`); n[0] != "4" {
		t.Fatalf("audit rows for the four override writes = %s, want 4", n[0])
	}
}

// A quorum above the slot's capacity, or below 0, is refused, on the slot and
// in a system's override. 0 is taken: the slot is optional.
func TestAQuorumOutsideTheSlotsBoundsIsRefused(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	slot := func(q int) error {
		_, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "projection", Quorum: &q, Capacity: new(2)})
		return err
	}
	if err := slot(-1); !errors.Is(err, storage.ErrSlotQuorum) {
		t.Errorf("a quorum of -1 = %v, want refused", err)
	}
	if err := slot(3); !errors.Is(err, storage.ErrCapacityBelowQuorum) {
		t.Errorf("a quorum of 3 on a slot of capacity 2 = %v, want refused", err)
	}
	if err := slot(1); err != nil {
		t.Fatal(err)
	}
	for _, q := range []int{-1, 3} {
		err := f.gw.SetSlotOverride(f.ctx, "", "room-101", "projection", storage.SlotOverrideSpec{Quorum: &q}, f.all, f.all)
		if !errors.Is(err, storage.ErrSlotOverrideInvalid) {
			t.Errorf("a quorum override of %d on a slot of capacity 2 = %v, want refused", q, err)
		}
	}
	for _, q := range []int{0, 2} {
		if err := f.gw.SetSlotOverride(f.ctx, "", "room-101", "projection", storage.SlotOverrideSpec{Quorum: &q}, f.all, f.all); err != nil {
			t.Fatalf("a quorum override of %d on a slot of capacity 2 = %v, want it set", q, err)
		}
		if got := effectiveSlot(t, f, "projection"); got.Quorum != q || !got.QuorumOverridden || got.QuorumDefault != 1 {
			t.Fatalf("quorum %d (%v, default %d), want %d over 1", got.Quorum, got.QuorumOverridden, got.QuorumDefault, q)
		}
	}
}

// shipped is the open alarms of the shipped rules on a system, each as
// "<rule>[<slot>/<member>,...]": the slot empty for a member in none, the
// member empty for a slot named alone.
func (f *sysAlarmFixture) shipped(t *testing.T, system string) string {
	t.Helper()
	return strings.Join(f.rows(t, `select r.name || '[' || coalesce((select string_agg(x.slot_name || '/' || coalesce(c.name, k.name, ''), ',' order by x.slot_name, coalesce(c.name, k.name, ''))
			from alarm_slot x left join component c on c.id = x.component_id left join system k on k.id = x.child_system_id where x.alarm_id = a.id), '') || ']'
		from alarm a join system_event_rule r on r.id = a.system_event_rule_id join system s on s.id = a.system_id
		where s.name = $1 and a.cleared_at is null and r.namespace = 'builtin' order by 1`, system), " ")
}

// alarmAt raises an alarm on a component at a severity, returning it.
func (f *sysAlarmFixture) alarmAt(t *testing.T, component, severity string) *storage.Alarm {
	t.Helper()
	a, err := f.gw.RaiseAlarm(f.ctx, "", component, storage.AlarmSpec{Severity: severity, Message: severity, DedupKey: severity})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// down has a component stop answering, and returns the outage-level alarm that
// opens.
func (f *sysAlarmFixture) down(t *testing.T, component string) *storage.Alarm {
	t.Helper()
	return stopAnswering(t, f.ctx, f.gw, component)
}

// clear clears a component's alarm.
func (f *sysAlarmFixture) clear(t *testing.T, component string, a *storage.Alarm) {
	t.Helper()
	if err := f.gw.ClearAlarm(f.ctx, "", component, a.ID); err != nil {
		t.Fatal(err)
	}
}

// slot declares a slot on the fixture's standard.
func (f *sysAlarmFixture) slot(t *testing.T, name string, quorum int) {
	t.Helper()
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: name, Quorum: &quorum}); err != nil {
		t.Fatal(err)
	}
}

// fill makes a component of no particular product and puts it in a slot.
func (f *sysAlarmFixture) fill(t *testing.T, system, slot, name string) {
	t.Helper()
	f.component(t, name)
	if err := f.gw.AssignSlot(f.ctx, "", system, slot, name, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
}

// A component in a slot with no spare passes its alarm up: High opens one
// High alarm on the system, which reads outage, Average one Average alarm and
// degraded. Each names the component and its slot, the cause is own, and the
// root is the component's alarm. A Warning changes neither health and stays on
// the system's list of its members' alarms.
func TestAComponentsAlarmIsPassedUpAtItsEffect(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ severity, alarm, systemSeverity, health string }{
		{"disaster", "component-outage[projection/proj-1]", "high", "outage"},
		{"high", "component-outage[projection/proj-1]", "high", "outage"},
		{"average", "component-degraded[projection/proj-1]", "average", "degraded"},
		{"warning", "", "", "healthy"},
	} {
		t.Run(c.severity, func(t *testing.T) {
			t.Parallel()
			f := newSysAlarmFixture(t)
			f.pager(t)
			f.sweep(t)
			a := f.alarmAt(t, f.projectorN, c.severity)
			f.sweep(t)
			if got := f.shipped(t, "room-101"); got != c.alarm {
				t.Fatalf("shipped alarms = %q, want %q", got, c.alarm)
			}
			rep := f.healthReport(t, f.all)
			if rep.Verdict != c.health {
				t.Fatalf("the system reads %s, want %s", rep.Verdict, c.health)
			}
			if len(rep.Members) != 1 || rep.Members[0].Health != c.health || len(rep.Members[0].Alarms) != 1 {
				t.Fatalf("members = %+v, want the projector %s with its alarm listed", rep.Members, c.health)
			}
			if n := f.paged(t); n != 0 {
				t.Fatalf("%d raises paged on the system, want none: the projector's alarm is the page", n)
			}
			if c.alarm == "" {
				return
			}
			if rep.Cause != "own" || rep.RootAlarmID != a.ID {
				t.Fatalf("cause %s, root %s, want own and the projector's alarm %s", rep.Cause, rep.RootAlarmID, a.ID)
			}
			if len(rep.Alarms) != 1 || rep.Alarms[0].Severity != c.systemSeverity {
				t.Fatalf("system alarms = %+v, want one at %s", rep.Alarms, c.systemSeverity)
			}
		})
	}
}

// The two-microphone table: what a fault does turns on the slot's quorum,
// set for one system alone. A spare covers a fault, and a slot with a quorum
// of 0 is optional. Each alarm names the faults behind it: with one High and
// one Average at a quorum of 1, fixing either microphone clears it, so it
// names both.
func TestASpareCoversAFault(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name           string
		one, two       string
		quorum         int
		health, alarms string
	}{
		{"one high", "high", "", 0, "healthy", ""},
		{"one high", "high", "", 1, "healthy", ""},
		{"one high", "high", "", 2, "outage", "component-outage[mics/mic-1]"},
		{"one average", "average", "", 0, "healthy", ""},
		{"one average", "average", "", 1, "healthy", ""},
		{"one average", "average", "", 2, "degraded", "component-degraded[mics/mic-1]"},
		{"one high, one average", "high", "average", 0, "healthy", ""},
		{"one high, one average", "high", "average", 1, "degraded", "component-degraded[mics/mic-1,mics/mic-2]"},
		{"one high, one average", "high", "average", 2, "outage", "component-degraded[mics/mic-2] component-outage[mics/mic-1]"},
		{"both high", "high", "high", 0, "healthy", ""},
		{"both high", "high", "high", 1, "outage", "component-outage[mics/mic-1,mics/mic-2]"},
		{"both high", "high", "high", 2, "outage", "component-outage[mics/mic-1,mics/mic-2]"},
	} {
		t.Run(fmt.Sprintf("%s at quorum %d", c.name, c.quorum), func(t *testing.T) {
			t.Parallel()
			f := newSysAlarmFixture(t)
			f.slot(t, "mics", 2)
			f.fill(t, "room-101", "mics", "mic-1")
			f.fill(t, "room-101", "mics", "mic-2")
			f.sweep(t)
			f.alarmAt(t, "mic-1", c.one)
			if c.two != "" {
				f.alarmAt(t, "mic-2", c.two)
			}
			f.sweep(t)
			// The quorum changes for room-101 alone, over the standard's 2.
			if err := f.gw.SetSlotOverride(f.ctx, "", "room-101", "mics", storage.SlotOverrideSpec{Quorum: &c.quorum}, f.all, f.all); err != nil {
				t.Fatal(err)
			}
			f.sweep(t)
			if got := f.shipped(t, "room-101"); got != c.alarms {
				t.Errorf("shipped alarms = %q, want %q", got, c.alarms)
			}
			if got := f.healthReport(t, f.all).Verdict; got != c.health {
				t.Errorf("the system reads %s, want %s", got, c.health)
			}
		})
	}
}

// A component with a High and an Average alarm counts once, as an outage.
func TestAComponentCountsOnceAtItsStrongestEffect(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.alarmAt(t, f.projectorN, "average")
	f.alarmAt(t, f.projectorN, "high")
	f.sweep(t)
	if got, want := f.shipped(t, "room-101"), "component-outage[projection/proj-1]"; got != want {
		t.Fatalf("shipped alarms = %q, want %q alone", got, want)
	}
}

// An alarm names only the faults that raise it: a dead spare in another slot,
// which its own slot still covers for, is not named.
func TestADeadSpareInAnotherSlotIsNotNamed(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.slot(t, "mics", 1)
	f.fill(t, "room-101", "mics", "mic-1")
	f.fill(t, "room-101", "mics", "mic-2")
	f.down(t, "mic-1")
	f.down(t, f.projectorN)
	f.sweep(t)
	if got, want := f.shipped(t, "room-101"), "component-outage[projection/proj-1]"; got != want {
		t.Fatalf("shipped alarms = %q, want %q: mic-2 covers for mic-1", got, want)
	}
}

// A component in no slot counts at once, since nothing covers for it: its
// alarm reaches the system named with no slot (ADR-2459 reversed). A component
// in no system moves nothing.
func TestAComponentInNoSlotCounts(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.component(t, "rack-fan")
	f.component(t, "loose")
	f.sweep(t)
	fan := f.down(t, "rack-fan")
	f.down(t, "loose")
	f.sweep(t)
	if got := f.shipped(t, "room-101"); got != "" {
		t.Fatalf("shipped alarms = %q before the fan joins, want none", got)
	}
	// Joining the system wakes its rules, with nothing else having moved.
	if err := f.gw.AddMember(f.ctx, "", "room-101", "rack-fan", f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	if got, want := f.shipped(t, "room-101"), "component-outage[/rack-fan]"; got != want {
		t.Fatalf("shipped alarms = %q once the dead fan joined, want %q", got, want)
	}
	if got, want := f.health(t), "outage own "+fan.ID; got != want {
		t.Fatalf("health = %q, want %q", got, want)
	}
	// So does leaving it.
	if err := f.gw.RemoveMember(f.ctx, "", "room-101", "rack-fan", f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	if got, h := f.shipped(t, "room-101"), f.health(t); got != "" || h != "healthy  " {
		t.Fatalf("with the fan gone: alarms %q, health %q, want none and healthy", got, h)
	}
}

// Deleting a component in no slot wakes the system it was in: its alarm
// clears and the system reads healthy again.
func TestDeletingAComponentInNoSlotWakesItsSystem(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "rack-fan", SystemName: new("room-101")}, f.all, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.down(t, "rack-fan")
	f.sweep(t)
	if got, want := f.shipped(t, "room-101"), "component-outage[/rack-fan]"; got != want {
		t.Fatalf("shipped alarms = %q, want %q", got, want)
	}
	if err := f.gw.DeleteComponent(f.ctx, "", "rack-fan", f.all, f.all, storage.Edits{Components: f.all, Systems: f.all}); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	if got, h := f.shipped(t, "room-101"), f.health(t); got != "" || h != "healthy  " {
		t.Fatalf("with the fan deleted: alarms %q, health %q, want none and healthy", got, h)
	}
}

// The rules read the effect of a level, not its name, so a level someone adds
// counts too, and changing a level's effect wakes every system a member's
// open alarm at that level is on.
func TestALevelSomeoneAddedCountsByItsEffect(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	if _, err := f.gw.CreateSeverityLevel(f.ctx, "", storage.SeverityLevel{Name: "critical", Label: "Critical", Color: "red", Rank: 45, HealthEffect: "outage"}, f.all); err != nil {
		t.Fatal(err)
	}
	f.alarmAt(t, f.projectorN, "critical")
	f.sweep(t)
	if got, want := f.shipped(t, "room-101"), "component-outage[projection/proj-1]"; got != want {
		t.Fatalf("shipped alarms = %q, want %q", got, want)
	}
	if _, err := f.gw.UpdateSeverityLevel(f.ctx, "", "critical", storage.SeverityLevelPatch{HealthEffect: new("degraded")}, f.all); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	if got, want := f.shipped(t, "room-101"), "component-degraded[projection/proj-1]"; got != want {
		t.Fatalf("shipped alarms = %q once the level means degraded, want %q", got, want)
	}
	if got := f.healthReport(t, f.all).Verdict; got != "degraded" {
		t.Fatalf("the system reads %s, want degraded", got)
	}
}

// A component in two systems counts in each by the slot it fills there: it is
// the only one in one and has a spare in the other.
func TestASharedComponentCountsInEachSystem(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.roomTwo(t)
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "system", "room-101", storage.SystemSlotSpec{Name: "dsp", Quorum: new(1)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "system", "room-102", storage.SystemSlotSpec{Name: "dsp", Quorum: new(1)}); err != nil {
		t.Fatal(err)
	}
	f.fill(t, "room-101", "dsp", "shared-dsp")
	if err := f.gw.AssignSlot(f.ctx, "", "room-102", "dsp", "shared-dsp", f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.fill(t, "room-102", "dsp", "spare-dsp")
	f.sweep(t)
	dead := f.down(t, "shared-dsp")
	f.sweep(t)
	if a, b := f.shipped(t, "room-101"), f.shipped(t, "room-102"); a != "component-outage[dsp/shared-dsp]" || b != "" {
		t.Fatalf("room-101 holds %q and room-102 %q, want the alarm on room-101 alone (room-102 has a spare)", a, b)
	}
	if got, want := f.health(t), "outage own "+dead.ID; got != want {
		t.Fatalf("room-101 = %q, want %q", got, want)
	}
	if got := f.healthOf(t, "room-102"); got != "healthy " {
		t.Fatalf("room-102 = %q, want healthy", got)
	}
}

// A slot with fewer components than its quorum opens one Warning listing every
// short slot. Health does not change, a broken component still fills its slot,
// and the alarm clears once the slots are filled. A slot with a quorum of 0 is
// never short.
func TestAShortSlotOpensOneWarning(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.slot(t, "mics", 2)
	f.slot(t, "speakers", 1)
	f.slot(t, "monitor", 0)
	f.fill(t, "room-101", "mics", "mic-1")
	f.sweep(t)
	if got, want := f.shipped(t, "room-101"), "system-incomplete[mics/,speakers/]"; got != want {
		t.Fatalf("shipped alarms = %q, want %q", got, want)
	}
	if got := f.health(t); got != "healthy  " {
		t.Fatalf("health = %q, want healthy: a Warning moves no health", got)
	}
	first := f.slotAlarmIDs(t, "room-101")[0]
	f.fill(t, "room-101", "speakers", "speaker-1")
	f.sweep(t)
	if got, ids := f.shipped(t, "room-101"), f.slotAlarmIDs(t, "room-101"); got != "system-incomplete[mics/]" || ids[0] != first {
		t.Fatalf("with the speakers in: %q (%v), want the same alarm %s about the mics alone", got, ids, first)
	}
	f.fill(t, "room-101", "mics", "mic-2")
	f.sweep(t)
	if got := f.shipped(t, "room-101"); got != "" {
		t.Fatalf("with every slot filled: %q, want none", got)
	}
	// A dead speaker still fills its slot: an outage, and not incomplete.
	f.down(t, "speaker-1")
	f.sweep(t)
	if got, want := f.shipped(t, "room-101"), "component-outage[speakers/speaker-1]"; got != want {
		t.Fatalf("with a dead speaker: %q, want %q", got, want)
	}
}

// A slot with a quorum of 0 raises nothing on the system, empty or with a dead
// component in it, set on the slot or for one system.
func TestAnOptionalSlotRaisesNothing(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.slot(t, "monitor", 0)
	f.sweep(t)
	if got := f.shipped(t, "room-101"); got != "" {
		t.Fatalf("with the optional slot empty: %q, want none", got)
	}
	f.fill(t, "room-101", "monitor", "monitor-1")
	f.down(t, "monitor-1")
	f.sweep(t)
	if got, h := f.shipped(t, "room-101"), f.health(t); got != "" || h != "healthy  " {
		t.Fatalf("with a dead component in it: alarms %q, health %q, want none and healthy", got, h)
	}
}

// local leaves out the shipped rules bound at the platform, which every
// standard and system lists beside its own (#3656).
func local(rs []storage.EffectiveSystemEventRule, err error) ([]storage.EffectiveSystemEventRule, error) {
	var out []storage.EffectiveSystemEventRule
	for _, r := range rs {
		if r.Rule.Namespace != storage.NamespaceBuiltin {
			out = append(out, r)
		}
	}
	return out, err
}

// A standard lists the shipped rules among its rules, bound at the platform:
// they are its health model.
func TestAStandardListsTheShippedRules(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	got, err := f.gw.EffectiveSystemEventRulesForStandard(f.ctx, "classroom-std")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range got {
		names = append(names, r.Rule.Name+"@"+strings.Join(r.BoundVia, ","))
	}
	if want := "component-degraded@platform,component-outage@platform,not-listed-by-needed-service@platform,service-outage@platform,system-incomplete@platform"; strings.Join(names, ",") != want {
		t.Fatalf("classroom-std lists %v, want %s", names, want)
	}
}
