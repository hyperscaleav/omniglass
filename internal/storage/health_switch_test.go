package storage_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// The switch to health from alarms alone (#3697): every system of an upgraded
// install keeps the health it had until every system its upgrade marked has
// been evaluated, then the install flips once and recomputes every component,
// system and location.

// upgraded puts the fixture's database where an upgrade leaves it: the
// switch row in mode slots, the shipped rules bound now, and room-101 marked
// due before that.
func (f *sysAlarmFixture) upgraded(t *testing.T) {
	t.Helper()
	f.slotsMode(t, `clock_timestamp()`)
	f.exec(t, `insert into system_event_rule_due (system_id, marked_at) values ($1::uuid, clock_timestamp() - interval '1 minute')`, f.sysID)
}

// slotsMode sets the switch back to slots, the shipped rules bound at boundAt
// (SQL, "null" for not yet), and has the gateway read it again.
func (f *sysAlarmFixture) slotsMode(t *testing.T, boundAt string) {
	t.Helper()
	f.exec(t, `update system_health_switch set mode = 'slots', switched_at = null, rules_bound_at = `+boundAt)
	f.gw.ExportForgetHealthSwitch()
}

// exec runs one statement on the fixture's database.
func (f *sysAlarmFixture) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	if _, err := conn.Exec(f.ctx, sql, args...); err != nil {
		t.Fatal(err)
	}
}

// switchMode is the switch row's mode, "" with no row.
func (f *sysAlarmFixture) switchMode(t *testing.T) string {
	t.Helper()
	got := f.rows(t, `select mode from system_health_switch`)
	if len(got) == 0 {
		return ""
	}
	return got[0]
}

// A fresh install starts switched, so health comes from alarms.
func TestAFreshInstallStartsSwitched(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	if got := f.switchMode(t); got != "alarms" {
		t.Fatalf("switch on a fresh install = %q, want alarms", got)
	}
}

// Each system keeps the health it had while a mark the upgrade made is left:
// a projector that fails meanwhile opens its alarm, and the system's health is
// written once, at the flip, on the system and on its location. Nothing reads
// healthy in between.
func TestHealthIsHeldUntilTheUpgradeMarksDrain(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.upgraded(t)
	// The old release recorded room-101 degraded, for a slot that degrades.
	f.exec(t, `insert into property (property_type_id, owner_kind, system_id, instance, provenance, source_rule, value, ts)
		select id, 'system', $1::uuid, '', 'calculated', 'health', '"degraded"', clock_timestamp() from property_type where name = 'health'`, f.sysID)
	dead := f.down(t, f.projectorN)
	if err := f.gw.SwitchHealthWhenDrained(f.ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.switchMode(t); got != "slots" {
		t.Fatalf("switch with the upgrade's mark left = %q, want slots", got)
	}
	// A write that recomputes the system meanwhile leaves its health alone.
	f.alarmAt(t, f.projectorN, "average")
	rep := f.healthReport(t, f.all)
	if rep.Verdict != "degraded" || !strings.Contains(rep.Reason, "kept from before the upgrade") {
		t.Fatalf("before the flip: health %s (%q), want the degraded it had, saying it was kept", rep.Verdict, rep.Reason)
	}
	f.sweep(t)
	if got := f.switchMode(t); got != "alarms" {
		t.Fatalf("switch once the marks drained = %q, want alarms", got)
	}
	if got, want := f.health(t), "outage own "+dead.ID; got != want {
		t.Fatalf("after the flip: health = %q, want %q", got, want)
	}
	for _, v := range f.rows(t, `select value #>> '{}' from property where system_id = $1::uuid
			and property_type_id = (select id from property_type where name = 'health') order by id desc limit 2`, f.sysID) {
		if v == "healthy" {
			t.Fatal("the system read healthy between the health it had and the one its alarms say")
		}
	}
	loc := f.rows(t, `select coalesce(p.root_alarm_id::text, '') from property p join location l on l.id = p.location_id
		where l.name = 'hq' and p.property_type_id = (select id from property_type where name = 'health') order by p.id desc limit 1`)
	if len(loc) != 1 || loc[0] != dead.ID {
		t.Fatalf("location root after the flip = %v, want %s", loc, dead.ID)
	}
}

// The flip recomputes each component too: a component an older release
// recorded degraded for a Warning reads healthy, as a Warning now means
// nothing to health, and old incomplete history reads as it did.
func TestTheFlipRecomputesComponentsAndKeepsOldHistory(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.alarmAt(t, f.projectorN, "warning")
	f.sweep(t)
	for _, o := range []struct{ kind, id, health string }{{"component", f.projector, "degraded"}, {"system", f.sysID, "incomplete"}} {
		f.exec(t, `insert into property (property_type_id, owner_kind, `+o.kind+`_id, instance, provenance, source_rule, value, ts)
			select id, $2, $1::uuid, '', 'calculated', 'health', to_jsonb($3::text), clock_timestamp() from property_type where name = 'health'`, o.id, o.kind, o.health)
	}
	f.upgraded(t)
	f.sweep(t)
	last := func(col, id string) string {
		return strings.Join(f.rows(t, `select value #>> '{}' from property where `+col+` = $1::uuid
			and property_type_id = (select id from property_type where name = 'health') order by id desc limit 2`, id), " ")
	}
	if got := last("component_id", f.projector); got != "healthy degraded" {
		t.Errorf("the projector's last health rows, newest first = %q, want healthy after the degraded it had", got)
	}
	if got := last("system_id", f.sysID); got != "healthy incomplete" {
		t.Errorf("the system's last health rows, newest first = %q, want healthy after the incomplete it had", got)
	}
	rep := f.healthReport(t, f.all)
	if n := len(rep.Transitions); n < 2 || rep.Transitions[n-2].Value != "incomplete" {
		t.Errorf("transitions = %+v, want the old incomplete kept in the history", rep.Transitions)
	}
}

// A system marked again after the rules were bound counts as drained: its
// newer mark does not hold the flip up.
func TestANewerMarkDoesNotHoldTheSwitchUp(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.sweep(t)
	f.slotsMode(t, `clock_timestamp() - interval '1 minute'`)
	f.exec(t, `insert into system_event_rule_due (system_id) values ($1::uuid)`, f.sysID)
	if err := f.gw.SwitchHealthWhenDrained(f.ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.switchMode(t); got != "alarms" {
		t.Fatalf("switch with only a newer mark = %q, want alarms", got)
	}
	if got := f.rows(t, `select (switched_at is not null)::text from system_health_switch`); got[0] != "true" {
		t.Fatalf("switched_at set = %v, want true", got)
	}
}

// Until the boot seed has bound the shipped rules, the switch waits.
func TestTheSwitchWaitsForTheRulesToBeBound(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.slotsMode(t, `null`)
	if err := f.gw.SwitchHealthWhenDrained(f.ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.switchMode(t); got != "slots" {
		t.Fatalf("switch before the rules were bound = %q, want slots", got)
	}
}

// A flip that fails after its recompute leaves the gateway holding health,
// as the database still says, and the next tick flips (#3656).
func TestAFailedFlipDoesNotLatchTheSwitch(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.sweep(t)
	f.slotsMode(t, `clock_timestamp()`)
	f.gw.ExportFailTheSwitchAfterItsRecompute(errors.New("the commit failed"))
	if err := f.gw.SwitchHealthWhenDrained(f.ctx); err == nil {
		t.Fatal("a flip made to fail = nil, want its error")
	}
	if got := f.switchMode(t); got != "slots" {
		t.Fatalf("switch after a failed flip = %q, want slots", got)
	}
	if f.gw.ExportHealthSwitched() {
		t.Fatal("the gateway holds health from alarms after a flip that did not commit")
	}
	f.gw.ExportFailTheSwitchAfterItsRecompute(nil)
	if err := f.gw.SwitchHealthWhenDrained(f.ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.switchMode(t); got != "alarms" || !f.gw.ExportHealthSwitched() {
		t.Fatalf("switch on the next tick = %q (held %v), want alarms", got, f.gw.ExportHealthSwitched())
	}
}
