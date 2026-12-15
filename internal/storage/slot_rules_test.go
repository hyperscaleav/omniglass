package storage_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Two shipped rules check every slot, and a system's health comes from its
// alarms (#3656).

// The boot seed writes builtin/slot-outage and builtin/slot-degraded: official,
// per slot, at high and warning, with zero sustains, each bound at the
// platform. A fresh install starts switched: it keeps no switch row.
func TestTheBootSeedShipsTheTwoSlotRulesBoundAtThePlatform(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	got := f.rows(t, `select r.namespace || '/' || r.name || ' ' || r.official || ' ' || r.per_slot || ' ' || coalesce(r.severity, '') || ' '
			|| extract(epoch from r.fire_sustain)::int || ' ' || extract(epoch from r.clear_sustain)::int || ' '
			|| exists (select 1 from system_event_rule_binding b where b.rule_id = r.id and b.platform and b.official)
		from system_event_rule r where r.namespace = 'builtin' and r.name like 'slot-%' order by r.name`)
	want := []string{"builtin/slot-degraded true true warning 0 0 true", "builtin/slot-outage true true high 0 0 true"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("shipped slot rules = %q, want %q", got, want)
	}
	if rows := f.rows(t, `select mode from system_health_switch`); len(rows) != 1 || rows[0] != "alarms" {
		t.Fatalf("a fresh install's switch rows = %v, want [alarms] (it starts switched)", rows)
	}
}

// A system overrides a slot's impact and quorum beside its expected input,
// each set and withdrawn on its own: setting one keeps the others, and
// withdrawing one leaves the others. Each write is audited.
func TestASlotOverrideSetsAndWithdrawsEachFieldOnItsOwn(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	hdmi3, none := "hdmi3", "none"
	set := func(ov storage.SlotOverrideSpec) {
		t.Helper()
		if err := f.gw.SetSlotOverride(f.ctx, "", "room-101", "projection", ov, f.all, f.all); err != nil {
			t.Fatal(err)
		}
	}
	set(storage.SlotOverrideSpec{ExpectedInput: &hdmi3})
	set(storage.SlotOverrideSpec{Impact: &none})
	got := effectiveSlot(t, f, "projection")
	if got.ExpectedInput != "hdmi3" || !got.ExpectedInputOverridden || got.Impact != "none" || !got.ImpactOverridden || got.ImpactDefault != "outage" {
		t.Fatalf("after setting impact: expected input %q (%v), impact %q (%v, default %q), want hdmi3 kept and impact none over outage",
			got.ExpectedInput, got.ExpectedInputOverridden, got.Impact, got.ImpactOverridden, got.ImpactDefault)
	}
	set(storage.SlotOverrideSpec{Withdraw: []string{"expected_input"}})
	got = effectiveSlot(t, f, "projection")
	if got.ExpectedInputOverridden || got.Impact != "none" || !got.ImpactOverridden {
		t.Fatalf("after withdrawing the expected input: expected input overridden %v, impact %q (%v), want impact none kept",
			got.ExpectedInputOverridden, got.Impact, got.ImpactOverridden)
	}
	set(storage.SlotOverrideSpec{Withdraw: []string{"impact"}})
	if got := effectiveSlot(t, f, "projection"); got.ImpactOverridden || got.Impact != "outage" {
		t.Fatalf("after withdrawing the impact: %q (%v), want the standard's outage", got.Impact, got.ImpactOverridden)
	}
	if n := f.rows(t, `select count(*)::text from audit_log where resource = 'system_slot_override'`); n[0] != "4" {
		t.Fatalf("audit rows for the four override writes = %s, want 4", n[0])
	}
}

// A quorum override above the slot's capacity, or below 1, is refused.
func TestAQuorumOverrideOutsideTheSlotsBoundsIsRefused(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "projection", Capacity: intp(2)}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []int{0, 3} {
		err := f.gw.SetSlotOverride(f.ctx, "", "room-101", "projection", storage.SlotOverrideSpec{Quorum: intp(q)}, f.all, f.all)
		if !errors.Is(err, storage.ErrSlotOverrideInvalid) {
			t.Errorf("a quorum override of %d on a slot of capacity 2 = %v, want refused", q, err)
		}
	}
	if err := f.gw.SetSlotOverride(f.ctx, "", "room-101", "projection", storage.SlotOverrideSpec{Quorum: intp(2)}, f.all, f.all); err != nil {
		t.Fatalf("a quorum override of 2 on a slot of capacity 2 = %v, want it set", err)
	}
	if got := effectiveSlot(t, f, "projection"); got.Quorum != 2 || !got.QuorumOverridden || got.QuorumDefault != 1 {
		t.Fatalf("quorum %d (%v, default %d), want 2 over 1", got.Quorum, got.QuorumOverridden, got.QuorumDefault)
	}
}

// slotAlarms is the open alarms of the shipped slot rules on a system, as
// "<rule> <dedup suffix>".
func (f *sysAlarmFixture) slotAlarms(t *testing.T, system string) []string {
	t.Helper()
	return f.rows(t, `select r.name || ' ' || substr(a.dedup_key, length('standard-rule:' || r.id::text || ':') + 1)
		from alarm a join system_event_rule r on r.id = a.system_event_rule_id join system s on s.id = a.system_id
		where s.name = $1 and a.cleared_at is null and r.namespace = 'builtin' order by 1`, system)
}

// down raises an outage-level alarm on a component, returning it.
func (f *sysAlarmFixture) down(t *testing.T, component string) *storage.Alarm {
	t.Helper()
	a, err := f.gw.RaiseAlarm(f.ctx, "", component, storage.AlarmSpec{Severity: "high", Message: "down", DedupKey: "down"})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// A slot with impact outage whose only member dies opens one alarm on the
// system from slot-outage: the system reads outage, cause own, and names the
// member's alarm as its root.
func TestASlotWhoseOnlyMemberDiesOpensOneSlotOutageAlarm(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.sweep(t)
	dead := f.down(t, f.projectorN)
	f.sweep(t)
	if got := f.slotAlarms(t, "room-101"); strings.Join(got, ",") != "slot-outage slot:projection" {
		t.Fatalf("open slot alarms = %v, want slot-outage's one about the projection slot", got)
	}
	rep := f.healthReport(t, f.all)
	if rep.Verdict != "outage" || rep.Cause != "own" || rep.RootAlarmID != dead.ID {
		t.Fatalf("health %s, cause %s, root %s, want outage, own, the projector's alarm %s", rep.Verdict, rep.Cause, rep.RootAlarmID, dead.ID)
	}
}

// A slot with quorum 1 and two members, one dead, opens no alarm.
func TestASlotAtQuorumWithOneDeadMemberOpensNoAlarm(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.sensors(t, 2)
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "sensors", Impact: "degraded"}); err != nil {
		t.Fatal(err)
	}
	f.down(t, "sensor-1")
	f.sweep(t)
	if got := f.slotAlarms(t, "room-101"); len(got) != 0 {
		t.Fatalf("open slot alarms = %v, want none: one member still meets the quorum of 1", got)
	}
	if rep := f.healthReport(t, f.all); rep.Verdict != "healthy" {
		t.Fatalf("health %s, want healthy", rep.Verdict)
	}
}

// A slot short because nothing was put in reads incomplete and opens no
// alarm; a slot with impact none reads neither.
func TestAnEmptySlotReadsIncompleteAndOpensNoAlarm(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "mics", Quorum: 1, Impact: "degraded"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "classroom-std", storage.SystemSlotSpec{Name: "monitor", Quorum: 1, Impact: "none"}); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	if got := f.slotAlarms(t, "room-101"); len(got) != 0 {
		t.Fatalf("open slot alarms = %v, want none for slots short of parts never put in", got)
	}
	rep := f.healthReport(t, f.all)
	if rep.Verdict != "incomplete" || !strings.Contains(rep.Reason, "slot mics is short 1") || strings.Contains(rep.Reason, "monitor") {
		t.Fatalf("health %s (%q), want incomplete for mics alone", rep.Verdict, rep.Reason)
	}
	// impact none on mics, for room-101 alone, drops it from incomplete.
	none := "none"
	if err := f.gw.SetSlotOverride(f.ctx, "", "room-101", "mics", storage.SlotOverrideSpec{Impact: &none}, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if rep := f.healthReport(t, f.all); rep.Verdict != "healthy" {
		t.Fatalf("after mics' impact override to none, health %s (%q), want healthy", rep.Verdict, rep.Reason)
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

// A standard lists the shipped slot rules among its rules, bound at the
// platform: they are its health model.
func TestAStandardListsTheShippedSlotRules(t *testing.T) {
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
	if want := "slot-degraded@platform,slot-outage@platform"; strings.Join(names, ",") != want {
		t.Fatalf("classroom-std lists %v, want %s", names, want)
	}
}
