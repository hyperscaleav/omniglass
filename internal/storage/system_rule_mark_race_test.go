package storage_test

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Two servers share the system rule work (#3650, #3590). These tests hold one
// server's landing open on a connection of their own, so the order of the
// two servers' statements is fixed by the test and not by a race.

// openLanding begins a transaction on a connection of its own and writes a
// property row in it: a copy of the projector's newest signal-state row with
// the value given, as a landing does. It returns the open transaction and the
// row's id; the row is seen by no one until the transaction commits.
func (f *sysAlarmFixture) openLanding(t *testing.T, value string) (pgx.Tx, int64) {
	t.Helper()
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(f.ctx) })
	tx, err := conn.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(f.ctx) })
	var id int64
	if err := tx.QueryRow(f.ctx, `insert into property overriding system value
		select (jsonb_populate_record(null::property, to_jsonb(p) || jsonb_build_object(
			'id', nextval(pg_get_serial_sequence('public.property', 'id')), 'ts', clock_timestamp(), 'value', to_jsonb($2::text)))).*
		from property p join property_type t on t.id = p.property_type_id
		where p.component_id = $1::uuid and t.name = 'signal-state'
		order by p.id desc limit 1
		returning id`, f.projector, value).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return tx, id
}

// newestPropertyID is the highest property id any committed row has.
func (f *sysAlarmFixture) newestPropertyID(t *testing.T) int64 {
	t.Helper()
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	var id int64
	if err := conn.QueryRow(f.ctx, `select max(id) from property`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// A row whose transaction is still open when a higher id commits is read by
// the reconcile once it commits. A row's id is taken when its insert runs but
// the row is seen only at its commit, so a reconcile that moved its watermark
// to the highest id it saw skipped the open row for good, and the system it
// marks was never evaluated (#3650, hole 1). The landing here writes no mark
// at all, as a landing whose mark was lost: only the reconcile can find it.
func TestTheReconcileReadsARowThatCommitsAfterAHigherOne(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.gw.ExportSetHousekeepingEvery(0) // every pass reconciles
	f.rule(t, "no-picture", noPictureFire, noPictureClear)
	f.report(t, f.projectorN, "power-state", "on", "video-input", "hdmi1", "signal-state", "present")
	f.sweep(t)
	if len(f.open(t)) != 0 {
		t.Fatal("the alarm raised with the signal present")
	}

	landing, lowID := f.openLanding(t, "absent")
	// A higher id commits while the landing is open.
	f.report(t, f.projectorN, "power-state", "on")
	if hi := f.newestPropertyID(t); hi <= lowID {
		t.Fatalf("the committed row's id %d is not above the open row's %d", hi, lowID)
	}
	f.sweep(t) // the reconcile reads past the open row's id
	f.sweep(t)
	if err := landing.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	_, before := f.gw.ExportReconcileCounts()
	for range 3 {
		f.sweep(t)
	}
	if len(f.open(t)) != 1 {
		t.Fatal("the row that committed after a higher id was never read: its system was not evaluated and the alarm is lost")
	}
	if _, after := f.gw.ExportReconcileCounts(); after == before {
		t.Fatal("the alarm raised but the reconcile marked nothing; the late row was not what raised it")
	}
}

// A due mark written while another server's evaluation of the system has
// already spent its old mark, and before that evaluation commits, is not lost
// (#3650, hole 2). Server A lands a sample for a system server B holds and
// writes the system's durable mark; B spends the system's mark and reads the
// members' values before A commits, so B cannot see A's value. A's mark must
// survive B's commit, so the next tick evaluates A's value.
func TestAMarkWrittenDuringAnEvaluationOutlivesIt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		evaluate func(f *sysAlarmFixture) error
	}{
		{"serial", func(f *sysAlarmFixture) error { return f.gw.ExportEvaluateSystemRules(f.ctx, f.sysID, time.Now()) }},
		{"batch", func(f *sysAlarmFixture) error {
			return f.gw.ExportEvaluateSystemBatch(f.ctx, []string{f.sysID}, time.Now())
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newRuleFixture(t)
			f.rule(t, "no-picture", noPictureFire, noPictureClear)
			f.report(t, f.projectorN, "power-state", "on", "video-input", "hdmi1", "signal-state", "present")
			f.sweep(t)
			// From here no pass reconciles: the durable mark alone carries
			// server A's sample.
			f.gw.ExportSetHousekeepingEvery(time.Hour)
			f.sweep(t)
			if len(f.open(t)) != 0 {
				t.Fatal("the alarm raised with the signal present")
			}
			// An older mark is still there, unspent.
			if err := f.gw.ExportMarkStandardRulesDue(f.ctx, poolOf(t, f), f.sysID); err != nil {
				t.Fatal(err)
			}

			// Server A lands the fault and marks the system, not yet committed.
			landing, _ := f.openLanding(t, "absent")
			if err := f.gw.ExportMarkStandardRulesDue(f.ctx, landing, f.sysID); err != nil {
				t.Fatal(err)
			}
			// Server B evaluates the system: it spends the mark and reads the
			// members' values before A commits. Were it to wait on A instead,
			// A's commit lets it go on, and it then reads A's value.
			evaluated := make(chan error, 1)
			go func() { evaluated <- tc.evaluate(f) }()
			probe := poolOf(t, f)
			deadline := time.Now().Add(20 * time.Second)
			for done := false; !done; {
				select {
				case err := <-evaluated:
					if err != nil {
						t.Fatal(err)
					}
					if err := landing.Commit(f.ctx); err != nil {
						t.Fatal(err)
					}
					done = true
				default:
					var n int
					if err := probe.QueryRow(f.ctx, `select count(*) from pg_stat_activity
						where datname = current_database() and wait_event_type = 'Lock'`).Scan(&n); err != nil {
						t.Fatal(err)
					}
					if n > 0 {
						if err := landing.Commit(f.ctx); err != nil {
							t.Fatal(err)
						}
						if err := <-evaluated; err != nil {
							t.Fatal(err)
						}
						done = true
					}
					if time.Now().After(deadline) {
						t.Fatal("the evaluation neither finished nor waited on a lock")
					}
					time.Sleep(10 * time.Millisecond)
				}
			}

			f.sweep(t)
			if len(f.open(t)) != 1 {
				t.Fatal("server A's sample was never evaluated: its mark was spent by an evaluation that could not see it")
			}
		})
	}
}

// poolOf is a connection of the test's own, outside any transaction.
func poolOf(t *testing.T, f *sysAlarmFixture) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(f.ctx) })
	return conn
}
