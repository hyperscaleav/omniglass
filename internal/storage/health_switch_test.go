package storage_test

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
)

// The switch to health from alarms alone (#3656): an upgraded install keeps
// counting slots until every system its upgrade marked has been evaluated,
// then flips once and recomputes every system and location.

// upgraded puts the fixture's database where an upgrade leaves it: the
// switch row in mode slots, the slot rules bound now, and room-101 marked
// due before that.
func (f *sysAlarmFixture) upgraded(t *testing.T) {
	t.Helper()
	f.slotsMode(t, `clock_timestamp()`)
	f.exec(t, `insert into system_event_rule_due (system_id, marked_at) values ($1::uuid, clock_timestamp() - interval '1 minute')
		on conflict (system_id) do update set marked_at = excluded.marked_at`, f.sysID)
}

// slotsMode sets the switch back to slots, the slot rules bound at boundAt
// (SQL, "null" for not yet), and has the gateway read it again.
func (f *sysAlarmFixture) slotsMode(t *testing.T, boundAt string) {
	t.Helper()
	f.exec(t, `update system_health_switch set mode = 'slots', switched_at = null, slot_rules_bound_at = `+boundAt)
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

// Health keeps counting slots while a mark the upgrade made is left, and
// flips to alarms once it drains: the projector's own alarm is named as the
// root only after the flip (listed change 5), on the system and on its
// location (listed change 6).
func TestHealthCountsSlotsUntilTheUpgradeMarksDrain(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.sweep(t)
	f.upgraded(t)
	dead := f.down(t, f.projectorN)
	if err := f.gw.SwitchHealthWhenDrained(f.ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.switchMode(t); got != "slots" {
		t.Fatalf("switch with the upgrade's mark left = %q, want slots", got)
	}
	if got, want := f.health(t), "outage own "; got != want {
		t.Fatalf("before the flip: health = %q, want %q: slots counted, no root named", got, want)
	}
	f.sweep(t)
	if got := f.switchMode(t); got != "alarms" {
		t.Fatalf("switch once the marks drained = %q, want alarms", got)
	}
	if got, want := f.health(t), "outage own "+dead.ID; got != want {
		t.Fatalf("after the flip: health = %q, want %q", got, want)
	}
	loc := f.rows(t, `select coalesce(p.root_alarm_id::text, '') from property p join location l on l.id = p.location_id
		where l.name = 'hq' and p.property_type_id = (select id from property_type where name = 'health') order by p.id desc limit 1`)
	if len(loc) != 1 || loc[0] != dead.ID {
		t.Fatalf("location root after the flip = %v, want %s", loc, dead.ID)
	}
}

// A system marked again after the rules were bound counts as drained: its
// newer mark does not hold the flip up.
func TestANewerMarkDoesNotHoldTheSwitchUp(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.sweep(t)
	f.slotsMode(t, `clock_timestamp() - interval '1 minute'`)
	f.exec(t, `insert into system_event_rule_due (system_id) values ($1::uuid) on conflict (system_id) do update set marked_at = clock_timestamp()`, f.sysID)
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

// Until the boot seed has bound the slot rules, the switch waits.
func TestTheSwitchWaitsForTheSlotRulesToBeBound(t *testing.T) {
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

// A flip that fails after its recompute leaves the gateway counting slots,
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
