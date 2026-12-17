package storage_test

import (
	"errors"
	"strings"
	"testing"
	"time"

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

// recordOld records the health an older release had for a system.
func (f *sysAlarmFixture) recordOld(t *testing.T, systemID, health string) {
	t.Helper()
	f.exec(t, `insert into property (property_type_id, owner_kind, system_id, instance, provenance, source_rule, value, ts)
		select id, 'system', $1::uuid, '', 'calculated', 'health', to_jsonb($2::text), clock_timestamp() from property_type where name = 'health'`, systemID, health)
}

// markedBefore leaves the mark an upgrade made on a system, from long before
// its rules were bound.
func (f *sysAlarmFixture) markedBefore(t *testing.T, systemID string) {
	t.Helper()
	f.exec(t, `insert into system_event_rule_due (system_id, marked_at) values ($1::uuid, clock_timestamp() - interval '1 hour')`, systemID)
}

// systemHistory is every health recorded for a system since the old one, in
// order.
func (f *sysAlarmFixture) systemHistory(t *testing.T, systemID string) string {
	t.Helper()
	return strings.Join(f.rows(t, `select value #>> '{}' from property where system_id = $1::uuid
		and property_type_id = (select id from property_type where name = 'health') order by id`, systemID), " ")
}

// placeHealth is the newest health recorded for hq.
func (f *sysAlarmFixture) placeHealth(t *testing.T) string {
	t.Helper()
	return strings.Join(f.rows(t, `select p.value #>> '{}' from property p join location l on l.id = p.location_id
		where l.name = 'hq' and p.property_type_id = (select id from property_type where name = 'health') order by p.id desc limit 1`), "")
}

// One system whose evaluation always fails holds the switch up for the limit
// and no longer. Then every other system reads by its alarms, and the stuck
// one keeps the health it had, through any write that recomputes it, until it
// is evaluated.
func TestAStuckSystemDoesNotHoldTheFleet(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.roomTwo(t)
	two := f.rows(t, `select id::text from system where name = 'room-102'`)[0]
	f.sweep(t)
	f.recordOld(t, f.sysID, "degraded")
	f.recordOld(t, two, "degraded")
	f.slotsMode(t, `clock_timestamp() - interval '14 minutes'`)
	before := len(strings.Fields(f.systemHistory(t, f.sysID)))
	f.markedBefore(t, f.sysID)
	f.markedBefore(t, two)
	f.gw.ExportSetEvaluationHook(func(id string) error {
		if id == f.sysID {
			return errors.New("this system cannot be evaluated")
		}
		return nil
	})
	f.down(t, f.projectorN)

	f.sweep(t)
	if got := f.switchMode(t); got != "slots" {
		t.Fatalf("switch at 14 minutes with a system stuck = %q, want slots", got)
	}
	if got := f.healthOf(t, "room-102"); !strings.HasPrefix(got, "degraded") {
		t.Fatalf("room-102 while the switch waits = %q, want the degraded it had", got)
	}

	f.exec(t, `update system_health_switch set rules_bound_at = clock_timestamp() - interval '15 minutes'`)
	f.sweep(t)
	if got := f.switchMode(t); got != "alarms" {
		t.Fatalf("switch at 15 minutes with a system stuck = %q, want alarms", got)
	}
	if got := f.healthOf(t, "room-102"); got != "healthy " {
		t.Fatalf("room-102 after the late switch = %q, want healthy", got)
	}
	kept := func(when string) {
		t.Helper()
		rep := f.healthReport(t, f.all)
		if rep.Verdict != "degraded" || !strings.Contains(rep.Reason, "kept from before the upgrade") {
			t.Fatalf("the stuck system %s = %s (%q), want the degraded it had, saying it was kept", when, rep.Verdict, rep.Reason)
		}
		if got := f.placeHealth(t); got != "degraded" {
			t.Fatalf("its location %s = %q, want degraded, from the health the system kept", when, got)
		}
	}
	kept("after the late switch")
	f.alarmAt(t, f.projectorN, "average")
	kept("after a write that recomputes it")
	f.sweep(t)
	kept("after another tick")
	if f.gw.ExportHealthSwitched() {
		t.Fatal("the gateway stopped reading the switch while a system still keeps its old health")
	}

	f.gw.ExportSetEvaluationHook(nil)
	f.sweep(t)
	if got := f.healthOf(t, "room-101"); got != "outage own" {
		t.Fatalf("the stuck system once it is evaluated = %q, want outage own", got)
	}
	if got := strings.Join(strings.Fields(f.systemHistory(t, f.sysID))[before:], " "); got != "outage" {
		t.Fatalf("health recorded for the stuck system since the upgrade = %q, want only outage, never healthy", got)
	}
	if got := f.placeHealth(t); got != "outage" {
		t.Fatalf("its location once it is evaluated = %q, want outage", got)
	}
	if !f.gw.ExportHealthSwitched() {
		t.Fatal("the gateway still reads the switch with no system left keeping its old health")
	}
}

// A system left out of a late switch has its health worked out when it is
// evaluated, though no alarm of its moves: the degraded it kept would stay
// otherwise. Both ways of evaluating do it.
func TestAKeptHealthIsWorkedOutWhenNoAlarmMoves(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name     string
		evaluate func(f *sysAlarmFixture) error
	}{
		{"in a batch", func(f *sysAlarmFixture) error { _, err := f.gw.CalcTick(f.ctx); return err }},
		{"on its own", func(f *sysAlarmFixture) error { return f.gw.SweepStandardRules(f.ctx, time.Now()) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newSysAlarmFixture(t)
			f.sweep(t)
			f.recordOld(t, f.sysID, "degraded")
			f.slotsMode(t, `clock_timestamp() - interval '20 minutes'`)
			f.markedBefore(t, f.sysID)
			if err := f.gw.SwitchHealthWhenDrained(f.ctx); err != nil {
				t.Fatal(err)
			}
			if got, h := f.switchMode(t), f.healthOf(t, "room-101"); got != "alarms" || !strings.HasPrefix(h, "degraded") {
				t.Fatalf("after the late switch: mode %q, health %q, want alarms and the degraded it had", got, h)
			}
			if err := c.evaluate(f); err != nil {
				t.Fatal(err)
			}
			if got := f.healthOf(t, "room-101"); got != "healthy " {
				t.Fatalf("once evaluated with nothing wrong = %q, want healthy", got)
			}
			if got := f.placeHealth(t); got != "healthy" {
				t.Fatalf("its location once evaluated = %q, want healthy", got)
			}
		})
	}
}

// A large fleet on a slow server reaches the limit with systems it has not
// come to yet. Each keeps its health through the switch and reads by its
// alarms when its turn comes.
func TestALateSwitchIsSafeWhenTheServerIsOnlySlow(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.roomTwo(t)
	two := f.rows(t, `select id::text from system where name = 'room-102'`)[0]
	f.sweep(t)
	f.recordOld(t, f.sysID, "degraded")
	f.recordOld(t, two, "degraded")
	f.slotsMode(t, `clock_timestamp() - interval '20 minutes'`)
	f.markedBefore(t, f.sysID)
	f.markedBefore(t, two)
	f.down(t, f.projectorN)
	old, oldTwo := f.systemHistory(t, f.sysID), f.systemHistory(t, two)
	if err := f.gw.SwitchHealthWhenDrained(f.ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.switchMode(t); got != "alarms" {
		t.Fatalf("switch past the limit = %q, want alarms", got)
	}
	if got, gotTwo := f.systemHistory(t, f.sysID), f.systemHistory(t, two); got != old || gotTwo != oldTwo {
		t.Fatalf("health recorded at the late switch: %q and %q, want nothing new for systems not evaluated yet", got, gotTwo)
	}
	f.sweep(t)
	if got, want := f.systemHistory(t, f.sysID), old+" outage"; got != want {
		t.Errorf("room-101's health = %q, want %q, never healthy on the way", got, want)
	}
	if got, want := f.systemHistory(t, two), oldTwo+" healthy"; got != want {
		t.Errorf("room-102's health = %q, want %q", got, want)
	}
}

// A late switch and an evaluation meet on one system, two servers apart. The
// evaluation waits for the switch, then works the health out, so the system is
// never passed over by both.
func TestAnEvaluationWaitsForALateSwitch(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.sweep(t)
	f.recordOld(t, f.sysID, "degraded")
	f.slotsMode(t, `clock_timestamp() - interval '20 minutes'`)
	f.markedBefore(t, f.sysID)
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	// The other server's switch, written and not committed.
	tx, err := conn.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(f.ctx) }()
	if _, err := tx.Exec(f.ctx, `update system_health_switch set mode = 'alarms', switched_at = clock_timestamp()`); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := f.gw.CalcTick(f.ctx); done <- err }()
	deadline := time.Now().Add(20 * time.Second)
	for f.rows(t, `select count(*)::text from pg_stat_activity where datname = current_database() and wait_event_type = 'Lock'`)[0] == "0" {
		select {
		case err := <-done:
			t.Fatalf("the evaluation did not wait for the switch (err %v)", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("the evaluation never came to the switch")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := tx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := f.healthOf(t, "room-101"); got != "healthy " {
		t.Fatalf("health once both are done = %q, want healthy", got)
	}
}

// The other way round: a switch that comes while an evaluation is spending a
// system's old mark does not wait, and leaves the switch to a later tick.
func TestALateSwitchLeavesARunningEvaluationAlone(t *testing.T) {
	t.Parallel()
	f := newSysAlarmFixture(t)
	f.slotsMode(t, `clock_timestamp() - interval '20 minutes'`)
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	// What an evaluation spending an old mark holds.
	tx, err := conn.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(f.ctx) }()
	if _, err := tx.Exec(f.ctx, `select 1 from system_health_switch for share`); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.SwitchHealthWhenDrained(f.ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.switchMode(t); got != "slots" {
		t.Fatalf("switch during an evaluation = %q, want slots", got)
	}
	if err := tx.Rollback(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.SwitchHealthWhenDrained(f.ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.switchMode(t); got != "alarms" {
		t.Fatalf("switch on the next tick = %q, want alarms", got)
	}
}
