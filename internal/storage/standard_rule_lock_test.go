package storage_test

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A evaluation that raises one rule's alarm and then clears another's takes the
// system's health lock before that second alarm row. An edit that clears the
// same alarm (disabling its rule, unassigning its member) must not hold that
// row while it waits for the health lock, or the two deadlock and one of them
// is lost: the operator's edit fails, or the evaluation, whose due mark is
// already spent, never lands (#3200 review, blocking finding 1).
//
// The race is made deterministic by holding the system's health lock from a
// third transaction: the evaluation blocks there after its first raise, the
// edit starts and blocks wherever it blocks, then the lock is let go. Both
// must finish, and the evaluation's raise must stand.
func TestEvaluatingAndAnEditThatClearsItsAlarmsNeverDeadlock(t *testing.T) {
	t.Parallel()
	edits := map[string]func(f *sysAlarmFixture) error{
		"disable the rule": func(f *sysAlarmFixture) error {
			off := false
			_, err := f.gw.UpdateStandardRule(f.ctx, "", "classroom-std", "b-held", storage.StandardRuleSpec{Enabled: &off})
			return err
		},
		"delete the rule": func(f *sysAlarmFixture) error {
			return f.gw.DeleteStandardRule(f.ctx, "", "classroom-std", "b-held")
		},
		"unassign the member": func(f *sysAlarmFixture) error {
			return f.gw.UnassignSlot(f.ctx, "", "room-101", "projection", f.projectorN, f.all, f.all, f.all, f.all)
		},
	}
	for name, edit := range edits {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRuleFixture(t)
			// a-raise is evaluated first (by name) and raises; b-held is open and
			// the same evaluation clears it.
			f.rule(t, "a-raise", `slot.projection["signal-state"] == "absent"`, `slot.projection["signal-state"] == "present"`)
			f.rule(t, "b-held", `slot.projection["signal-state"] == "present"`, `slot.projection["signal-state"] == "absent"`)
			f.report(t, f.projectorN, "signal-state", "present")
			f.sweep(t)
			if open := f.open(t); len(open) != 1 || *open[0].RaisedByRule != "b-held" {
				t.Fatalf("open = %+v, want b-held's alarm alone", open)
			}
			f.report(t, f.projectorN, "signal-state", "absent")

			conn, err := pgx.Connect(f.ctx, f.dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close(f.ctx)
			blocker, err := conn.Begin(f.ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = blocker.Rollback(f.ctx) }()
			if _, err := blocker.Exec(f.ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, storage.ExportHealthLockKey("system", f.sysID)); err != nil {
				t.Fatal(err)
			}
			// Waits are read on a connection of their own: pg_stat_activity is
			// snapshotted once per transaction, so the blocker's would go stale.
			probe, err := pgx.Connect(f.ctx, f.dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer probe.Close(f.ctx)
			waiters := func() int {
				var n int
				if err := probe.QueryRow(f.ctx, `select count(*) from pg_stat_activity where datname = current_database()
					and wait_event_type = 'Lock'`).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			waitFor := func(n int, what string) {
				t.Helper()
				deadline := time.Now().Add(10 * time.Second)
				for waiters() < n {
					if time.Now().After(deadline) {
						t.Fatalf("%s never waited on a lock", what)
					}
					time.Sleep(20 * time.Millisecond)
				}
			}

			evaluated := make(chan error, 1)
			go func() { evaluated <- f.gw.SweepStandardRules(f.ctx, time.Now()) }()
			waitFor(1, "the evaluation")
			edited := make(chan error, 1)
			go func() { edited <- edit(f) }()
			waitFor(2, "the edit")
			if err := blocker.Rollback(f.ctx); err != nil {
				t.Fatal(err)
			}
			for what, ch := range map[string]chan error{"the evaluation": evaluated, "the edit": edited} {
				select {
				case err := <-ch:
					if err != nil {
						t.Fatalf("%s failed: %v", what, err)
					}
				case <-time.After(20 * time.Second):
					t.Fatalf("%s never finished", what)
				}
			}
			// The sweep logs a lost evaluation rather than failing, so its raise
			// is the proof it landed: a-raise's alarm was raised by it, and
			// only the unassign may have cleared it since (as replaced).
			var raised int
			if err := conn.QueryRow(f.ctx, `select count(*) from alarm a join standard_rule r on r.id = a.standard_rule_id
				where a.system_id = $1::uuid and r.name = 'a-raise'`, f.sysID).Scan(&raised); err != nil {
				t.Fatal(err)
			}
			if raised != 1 {
				t.Fatalf("a-raise raised %d alarms, want 1: the evaluation was lost", raised)
			}
		})
	}
}
