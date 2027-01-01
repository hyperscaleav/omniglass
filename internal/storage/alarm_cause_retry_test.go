package storage_test

import (
	"context"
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

// failed is how many checks wait to be run again and the most tries any has had.
func (r *causeRig) failed(t *testing.T) (marks, tries int) {
	t.Helper()
	if err := r.conn.QueryRow(r.ctx, `select count(*), coalesce(max(tries), 0) from alarm_root_recheck_due where failed_alarm_id is not null`).Scan(&marks, &tries); err != nil {
		t.Fatal(err)
	}
	return marks, tries
}

// nextTry is when the check of alarm a is next due, and its tries.
func nextTry(t *testing.T, ctx context.Context, q *pgx.Conn, a *storage.Alarm) (at time.Time, tries int) {
	t.Helper()
	if err := q.QueryRow(ctx, `select next_try_at, tries from alarm_root_recheck_due where failed_alarm_id = $1::uuid`, a.ID).Scan(&at, &tries); err != nil {
		t.Fatal(err)
	}
	return at, tries
}

// sweepAt runs the sweep as of at.
func (r *causeRig) sweepAt(t *testing.T, at time.Time) {
	t.Helper()
	if err := r.gw.SweepEventRules(r.ctx, at); err != nil {
		t.Fatal(err)
	}
}

// second is a connection of its own beside a rig's, to read and write marks
// while r.conn's transaction holds the lock that fails the checks.
func (r *causeRig) second(t *testing.T) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })
	return conn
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
			// Just inside the pause, by the mark's own time.
			next, _ := nextTry(t, r.ctx, r.conn, sw)
			r.sweepAt(t, next.Add(-time.Millisecond))
			if got := r.root(t, display); got != "" {
				t.Errorf("before the pause ran out the display is under %q, want it alone", got)
			}
			r.sweepIn(t, 6*time.Second)
			if got := r.root(t, display); got != "switch-1" {
				t.Errorf("after the sweep the display is under %q, want switch-1", got)
			}
			if marks, _ := r.failed(t); marks != 0 {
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
	sw := r.down(t, "switch-1")
	other := r.second(t)
	// The pause is counted from when the check gave up, not from when the raise
	// began: the mark is stamped with the latter.
	var after float64
	if err := other.QueryRow(r.ctx, `select extract(epoch from next_try_at - marked_at)::float8 from alarm_root_recheck_due where failed_alarm_id = $1::uuid`, sw.ID).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after < 5.1 {
		t.Errorf("the first try is due %.3f s after the raise began, want 5 s after its 100 ms check gave up", after)
	}
	// pause sweeps at from the raise and reports the pause then booked.
	start := time.Now()
	pause := func(from time.Duration) (time.Duration, int) {
		at := start.Add(from).Truncate(time.Microsecond)
		r.sweepAt(t, at)
		next, tries := nextTry(t, r.ctx, other, sw)
		return next.Sub(at), tries
	}
	if wait, tries := pause(time.Minute); tries != 1 || wait != 10*time.Second {
		t.Errorf("after one try: %d tries, %v; want 1, 10s", tries, wait)
	}
	if _, tries := pause(time.Minute + 5*time.Second); tries != 1 {
		t.Errorf("a sweep before the pause ran out tried again: %d tries", tries)
	}
	if wait, tries := pause(2 * time.Minute); tries != 2 || wait != 20*time.Second {
		t.Errorf("after two tries: %d tries, %v; want 2, 20s", tries, wait)
	}
	if _, err := other.Exec(r.ctx, `update alarm_root_recheck_due set tries = 40 where failed_alarm_id is not null`); err != nil {
		t.Fatal(err)
	}
	if wait, tries := pause(3 * time.Minute); tries != 41 || wait != 5*time.Minute {
		t.Errorf("after many tries: %d tries, %v; want 41, 5m", tries, wait)
	}
	lift()
	r.sweepIn(t, 9*time.Minute)
	if got := r.root(t, display); got != "switch-1" {
		t.Errorf("once the check works the display is under %q, want switch-1", got)
	}
}

// A retry that outlasts its own pause still waits it out: the pause is counted
// from when the try ended, not from when the sweep began.
func TestARetryThatRunsLongStillPauses(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	lift := tooSlow(t, r)
	defer lift()
	sw := r.down(t, "switch-1")
	other := r.second(t)
	if _, err := other.Exec(r.ctx, `update alarm_root_recheck_due set next_try_at = now() - interval '2 hours' where failed_alarm_id is not null`); err != nil {
		t.Fatal(err)
	}
	var before time.Time
	if err := other.QueryRow(r.ctx, `select clock_timestamp()`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	// A sweep that began an hour before its retry ends.
	r.sweepAt(t, time.Now().Add(-time.Hour))
	if next, tries := nextTry(t, r.ctx, other, sw); tries != 1 || next.Sub(before) < 10*time.Second {
		t.Errorf("%d tries, next due %v after the try began, want 1 and 10s or more", tries, next.Sub(before))
	}
}

// A check that fails as another waits out a longer pause does not run that one
// early: they wait, and run together.
func TestANewFailedCheckDoesNotCutAPauseShort(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	lift := tooSlow(t, r)
	sw := r.down(t, "switch-1")
	other := r.second(t)
	start := time.Now()
	r.sweepAt(t, start.Add(time.Minute))
	amp := r.down(t, "amp-1")
	r.sweepAt(t, start.Add(time.Minute+7*time.Second))
	for name, c := range map[string]struct {
		a     *storage.Alarm
		tries int
	}{"switch": {sw, 1}, "amp": {amp, 0}} {
		if _, tries := nextTry(t, r.ctx, other, c.a); tries != c.tries {
			t.Errorf("inside the switch's pause the %s's check has %d tries, want %d", name, tries, c.tries)
		}
	}
	r.sweepAt(t, start.Add(2*time.Minute))
	_, swTries := nextTry(t, r.ctx, other, sw)
	_, ampTries := nextTry(t, r.ctx, other, amp)
	if swTries != 2 || ampTries != 1 {
		t.Errorf("after the pause the checks have %d and %d tries, want 2 and 1", swTries, ampTries)
	}
	lift()
}

// A retry that fails in a write, not in its read, waits too.
func TestACheckForACauseThatCannotBeWrittenIsTriedLater(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	display, _ := outageWithNoCheck(t, r, tooSlow)
	r.exec(t, `create function refuse() returns trigger language plpgsql as $$ begin raise 'refused'; end $$`)
	r.exec(t, `create trigger refuse before update of root_alarm_id on alarm for each row execute function refuse()`)
	r.sweepIn(t, 6*time.Second)
	if marks, tries := r.failed(t); marks != 1 || tries != 1 {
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
	if marks, _ := r.failed(t); marks != 0 {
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
	if marks, _ := r.failed(t); marks != 0 {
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
		// A loop of a host link and a network link: which is the root is told by
		// the order they opened in alone. (A loop through a power cord is not
		// such a one: the component that gives the power is the root, ADR-4578.)
		pdu, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "pdu-1"}, r.all, r.all, r.all, r.all, r.all)
		if err != nil {
			t.Fatal(err)
		}
		r.comps["pdu-1"] = pdu.ID
		for _, l := range []struct{ dep, up, kind string }{{"switch-1", "pdu-1", storage.DependencyHost}, {"pdu-1", "switch-1", connection.KindNetworkLink}} {
			if _, err := storagetest.Connect(r.ctx, r.gw, "", l.dep, storagetest.Link{Upstream: l.up, Kind: l.kind}, r.all); err != nil {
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

// A check that meets an alarm other work is writing is not a failed one: it
// is run again after the first pause, however often that happens.
func TestACheckForACauseThatMeetsABusyAlarmDoesNotBackOff(t *testing.T) {
	t.Parallel()
	for _, busyIsTheDisplay := range []bool{true, false} {
		r := newCauseRig(t)
		display, sw := outageWithNoCheck(t, r, tooSlow)
		busy := sw
		if busyIsTheDisplay {
			busy = display
		}
		other := r.second(t)
		tx, err := r.conn.Begin(r.ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(r.ctx, `select 1 from alarm where id = $1::uuid for no key update`, busy.ID); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		for i := 1; i <= 3; i++ {
			at := start.Add(time.Duration(i) * time.Minute).Truncate(time.Microsecond)
			r.sweepAt(t, at)
			if next, tries := nextTry(t, r.ctx, other, sw); tries != 0 || next.Sub(at) != 5*time.Second {
				t.Errorf("display busy %v, sweep %d: %d tries, %v; want none and 5s", busyIsTheDisplay, i, tries, next.Sub(at))
			}
		}
		if err := tx.Rollback(r.ctx); err != nil {
			t.Fatal(err)
		}
		r.sweepAt(t, start.Add(4*time.Minute))
		if got := r.root(t, display); got != "switch-1" {
			t.Errorf("display busy %v: once let go the display is under %q, want switch-1", busyIsTheDisplay, got)
		}
	}
}

// A check that fails as a raise is being told is run again too: it may be the
// only one left for an alarm that an earlier check skipped as busy.
func TestACheckForACauseThatFailsAsARaiseIsToldIsRunAgain(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	display := r.down(t, "display-1")
	tx, err := r.second(t).Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(r.ctx, `select 1 from alarm where id = $1::uuid for no key update`, display.ID); err != nil {
		t.Fatal(err)
	}
	r.down(t, "switch-1")
	if err := tx.Rollback(r.ctx); err != nil {
		t.Fatal(err)
	}
	if got := r.root(t, display); got != "" {
		t.Fatalf("with its row busy the display is under %q, want it alone", got)
	}
	lift := tooSlow(t, r)
	if sent := r.sent(t); sent[display.ID] == 0 {
		t.Fatalf("sent %v, want the display's alarm told", sent)
	}
	lift()
	r.sweepIn(t, 6*time.Second)
	if got := r.root(t, display); got != "switch-1" {
		t.Errorf("after the sweep the display is under %q, want switch-1", got)
	}
	if marks, _ := r.failed(t); marks != 0 {
		t.Errorf("%d checks still wait, want none", marks)
	}
	if sent := r.sent(t); len(sent) != 0 {
		t.Errorf("grouping sent %v again, want nothing", sent)
	}
}
