package storage_test

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A check for a cause that failed or took too long as an alarm opened is run
// again by the sweep (#4413).

// failingCheck makes every check for a cause fail until the function it
// returns is called.
type failingCheck func(t *testing.T, r *causeRig) func()

func tooSlow(t *testing.T, r *causeRig) func() {
	t.Helper()
	tx, err := r.conn.Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(r.ctx, `lock table correlation_rule_version in access exclusive mode`); err != nil {
		t.Fatal(err)
	}
	storage.ExportCorrelationWait(r.gw, 100*time.Millisecond)
	return func() {
		t.Helper()
		storage.ExportCorrelationWait(r.gw, 0)
		if err := tx.Rollback(r.ctx); err != nil {
			t.Fatal(err)
		}
	}
}

func anError(t *testing.T, r *causeRig) func() {
	t.Helper()
	r.exec(t, `alter table correlation_rule_version rename to gone`)
	return func() {
		t.Helper()
		r.exec(t, `alter table gone rename to correlation_rule_version`)
	}
}

func (r *causeRig) exec(t *testing.T, sql string) {
	t.Helper()
	if _, err := r.conn.Exec(r.ctx, sql); err != nil {
		t.Fatal(err)
	}
}

// sweepIn runs the sweep as it would run d from now.
func (r *causeRig) sweepIn(t *testing.T, d time.Duration) {
	t.Helper()
	if err := r.gw.SweepEventRules(r.ctx, time.Now().Add(d)); err != nil {
		t.Fatal(err)
	}
}

// failed is how many checks wait to be run again, the most tries any has had,
// and how long from now the latest of them waits.
func (r *causeRig) failed(t *testing.T) (marks, tries int, wait time.Duration) {
	t.Helper()
	var seconds float64
	if err := r.conn.QueryRow(r.ctx, `select count(*), coalesce(max(tries), 0), coalesce(extract(epoch from max(next_try_at) - clock_timestamp()), 0)::float8
		from alarm_root_recheck_due where failed_alarm_id is not null`).Scan(&marks, &tries, &seconds); err != nil {
		t.Fatal(err)
	}
	return marks, tries, time.Duration(seconds * float64(time.Second))
}

// outageWithNoCheck opens a display's alarm, tells people, and then opens the
// switch's while check fails.
func outageWithNoCheck(t *testing.T, r *causeRig, check failingCheck) (display, sw *storage.Alarm) {
	t.Helper()
	display = r.down(t, "display-1")
	if sent := r.sent(t); sent[display.ID] == 0 {
		t.Fatalf("sent %v, want the display's alarm told", sent)
	}
	lift := check(t, r)
	sw = r.down(t, "switch-1")
	lift()
	if got := r.root(t, display); got != "" {
		t.Fatalf("with no check the display is under %q, want it alone", got)
	}
	return display, sw
}

func TestAlarmsAreGroupedAfterACheckForACauseFailed(t *testing.T) {
	t.Parallel()
	for name, check := range map[string]failingCheck{"too slow": tooSlow, "an error": anError} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newCauseRig(t)
			display, sw := outageWithNoCheck(t, r, check)
			if sent := r.sent(t); sent[sw.ID] == 0 {
				t.Fatalf("sent %v, want the switch's alarm told", sent)
			}
			r.sweep(t)
			if got := r.root(t, display); got != "" {
				t.Errorf("before the pause ran out the display is under %q, want it alone", got)
			}
			r.sweepIn(t, 6*time.Second)
			if got := r.root(t, display); got != "switch-1" {
				t.Errorf("after the sweep the display is under %q, want switch-1", got)
			}
			if marks, _, _ := r.failed(t); marks != 0 {
				t.Errorf("%d checks still wait, want none", marks)
			}
			if sent := r.sent(t); len(sent) != 0 {
				t.Errorf("grouping sent %v again, want nothing", sent)
			}
		})
	}
}

func TestACheckForACauseThatKeepsFailingWaitsLongerEachTime(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	display := r.down(t, "display-1")
	lift := tooSlow(t, r)
	r.down(t, "switch-1")
	if marks, tries, wait := r.failed(t); marks != 1 || tries != 0 || wait > 5*time.Second {
		t.Fatalf("after the raise: %d checks, %d tries, waiting %v; want one, none, 5s", marks, tries, wait)
	}
	r.sweepIn(t, 6*time.Second)
	if _, tries, wait := r.failed(t); tries != 1 || wait < 15*time.Second || wait > 16*time.Second {
		t.Errorf("after one try: %d tries, waiting %v; want 1, 10s after that sweep", tries, wait)
	}
	r.sweepIn(t, 11*time.Second)
	if _, tries, _ := r.failed(t); tries != 1 {
		t.Errorf("a sweep before the pause ran out tried again: %d tries", tries)
	}
	r.sweepIn(t, 17*time.Second)
	if _, tries, wait := r.failed(t); tries != 2 || wait < 36*time.Second || wait > 37*time.Second {
		t.Errorf("after two tries: %d tries, waiting %v; want 2, 20s after that sweep", tries, wait)
	}
	// Not on r.conn, whose transaction holds the lock and would hold the mark.
	other, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close(r.ctx)
	if _, err := other.Exec(r.ctx, `update alarm_root_recheck_due set tries = 40 where failed_alarm_id is not null`); err != nil {
		t.Fatal(err)
	}
	r.sweepIn(t, 40*time.Second)
	if _, tries, wait := r.failed(t); tries != 41 || wait < 339*time.Second || wait > 340*time.Second {
		t.Errorf("after many tries: %d tries, waiting %v; want 41, 5m after that sweep", tries, wait)
	}
	lift()
	r.sweepIn(t, 6*time.Minute)
	if got := r.root(t, display); got != "switch-1" {
		t.Errorf("once the check works the display is under %q, want switch-1", got)
	}
}

// A retry that fails in a write, not in its read, waits too.
func TestACheckForACauseThatCannotBeWrittenIsTriedLater(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	display, _ := outageWithNoCheck(t, r, tooSlow)
	r.exec(t, `create function refuse() returns trigger language plpgsql as $$ begin raise 'refused'; end $$`)
	r.exec(t, `create trigger refuse before update of root_alarm_id on alarm for each row execute function refuse()`)
	r.sweepIn(t, 6*time.Second)
	if marks, tries, _ := r.failed(t); marks != 1 || tries != 1 {
		t.Errorf("after a refused write: %d checks, %d tries; want one, tried once", marks, tries)
	}
	r.exec(t, `drop trigger refuse on alarm`)
	r.sweepIn(t, time.Minute)
	if got := r.root(t, display); got != "switch-1" {
		t.Errorf("once it can be written the display is under %q, want switch-1", got)
	}
}

func TestACheckForACauseIsDroppedWhenItsAlarmClosed(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	display, sw := outageWithNoCheck(t, r, tooSlow)
	if err := r.gw.ClearAlarm(r.ctx, "", "switch-1", sw.ID); err != nil {
		t.Fatal(err)
	}
	r.sweepIn(t, 6*time.Second)
	if marks, _, _ := r.failed(t); marks != 0 {
		t.Errorf("%d checks still wait for a closed alarm, want none", marks)
	}
	if a := r.alarm(t, "display-1", display.ID); a.RootAlarmID != "" {
		t.Errorf("the display's alarm names %s, want no root", a.RootAlarmID)
	}
}

// A check another server is running is not run again beside it.
func TestACheckForACauseAnotherServerHoldsIsLeftToIt(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	display, _ := outageWithNoCheck(t, r, tooSlow)
	tx, err := r.conn.Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(r.ctx) }()
	if _, err := tx.Exec(r.ctx, `select 1 from alarm_root_recheck_due where failed_alarm_id is not null for update`); err != nil {
		t.Fatal(err)
	}
	r.sweepIn(t, 6*time.Second)
	if got := r.root(t, display); got != "" {
		t.Errorf("a held check was run: the display is under %q", got)
	}
	if err := tx.Rollback(r.ctx); err != nil {
		t.Fatal(err)
	}
	r.sweepIn(t, 6*time.Second)
	if got := r.root(t, display); got != "switch-1" {
		t.Errorf("once let go the display is under %q, want switch-1", got)
	}
}

// The alarm whose check failed gets its own root on the retry too, and one
// that opened under it meanwhile follows it there.
func TestAnAlarmBelowARetriedAlarmFollowsItToItsRoot(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	core, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "core-1"}, r.all, r.all, r.all, r.all, r.all)
	if err != nil {
		t.Fatal(err)
	}
	r.comps["core-1"] = core.ID
	if _, err := storagetest.Connect(r.ctx, r.gw, "", "switch-1", storagetest.Link{Upstream: "core-1", Kind: connection.KindNetworkLink}, r.all); err != nil {
		t.Fatal(err)
	}
	r.down(t, "core-1")
	lift := tooSlow(t, r)
	sw := r.down(t, "switch-1")
	lift()
	display := r.down(t, "display-1")
	if got := r.root(t, display); got != "switch-1" {
		t.Fatalf("meanwhile the display is under %q, want switch-1", got)
	}
	r.sweepIn(t, 6*time.Second)
	if got := r.root(t, sw); got != "core-1" {
		t.Errorf("after the retry the switch is under %q, want core-1", got)
	}
	r.sweep(t)
	if got := r.root(t, display); got != "core-1" {
		t.Errorf("after the next sweep the display is under %q, want core-1", got)
	}
}

// An outage whose checks all work writes nothing to run again.
func TestAnOutageWhoseCheckWorkedLeavesNothingToRunAgain(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.down(t, "display-1")
	r.down(t, "switch-1")
	r.down(t, "display-2")
	if marks, _, _ := r.failed(t); marks != 0 {
		t.Errorf("%d checks wait to be run again, want none", marks)
	}
}

// Checks run again are judged in the order the alarms opened, not the order
// their ids sort, and together even when one comes due first: in a loop of
// connections the alarm that opened first stays the root.
func TestChecksRunAgainAreJudgedInTheOrderTheAlarmsOpened(t *testing.T) {
	t.Parallel()
	for _, switchOpenedFirst := range []bool{true, false} {
		r := newCauseRig(t)
		// The switch is powered by a strip whose network port is on the switch.
		pdu, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "pdu-1"}, r.all, r.all, r.all, r.all, r.all)
		if err != nil {
			t.Fatal(err)
		}
		r.comps["pdu-1"] = pdu.ID
		for _, l := range []struct{ dep, up, kind string }{{"switch-1", "pdu-1", connection.KindPowerCord}, {"pdu-1", "switch-1", connection.KindNetworkLink}} {
			port := ""
			if l.kind == connection.KindPowerCord {
				port = "1"
			}
			if _, err := storagetest.Connect(r.ctx, r.gw, "", l.dep, storagetest.Link{Upstream: l.up, Kind: l.kind, Port: port}, r.all); err != nil {
				t.Fatal(err)
			}
		}
		lift := tooSlow(t, r)
		sw, strip := r.down(t, "switch-1"), r.down(t, "pdu-1")
		lift()
		first, second := sw, strip
		if !switchOpenedFirst {
			first, second = strip, sw
		}
		r.opened(t, first, 2*time.Minute)
		r.opened(t, second, time.Minute)
		if _, err := r.conn.Exec(r.ctx, `update alarm_root_recheck_due set next_try_at = now() + interval '1 hour' where failed_alarm_id = $1::uuid`, second.ID); err != nil {
			t.Fatal(err)
		}
		r.sweepIn(t, 6*time.Second)
		if got, under := r.root(t, first), r.root(t, second); got != "" || under != first.ComponentName {
			t.Errorf("%s opened first: it is under %q and %s under %q, want it the root", first.ComponentName, got, second.ComponentName, under)
		}
	}
}

// A check that goes along early with one that is due, and fails, keeps its own
// pause.
func TestACheckForACauseNotYetDueKeepsItsPauseWhenItFails(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	lift := tooSlow(t, r)
	defer lift()
	r.down(t, "switch-1")
	later := r.down(t, "amp-1")
	// Not on r.conn, whose transaction holds the lock and would hold the mark.
	other, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close(r.ctx)
	if _, err := other.Exec(r.ctx, `update alarm_root_recheck_due set next_try_at = now() + interval '1 hour' where failed_alarm_id = $1::uuid`, later.ID); err != nil {
		t.Fatal(err)
	}
	r.sweepIn(t, 6*time.Second)
	var tries, waiting int
	if err := other.QueryRow(r.ctx, `select tries, extract(epoch from next_try_at - now())::int from alarm_root_recheck_due where failed_alarm_id = $1::uuid`, later.ID).Scan(&tries, &waiting); err != nil {
		t.Fatal(err)
	}
	if tries != 0 || waiting < 3000 {
		t.Errorf("the check not yet due has %d tries and waits %d s, want none and most of an hour", tries, waiting)
	}
}
