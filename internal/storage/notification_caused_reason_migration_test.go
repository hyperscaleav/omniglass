package storage_test

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The one-time backfill that moves a held-back notification's stored reason
// to the word the API and console use (#3730, ADR-3730): "caused by", where an
// earlier release wrote "a consequence of". A row that holds exactly the old
// sentence is rewritten, so it still names its root alarm; any other row is
// left as it is. Driven from the embedded migration text, so the test runs
// the statements the migration applies.

const causedReasonMigration = "migrations/20261217054050_notification_caused_reason.sql"

const oldCausedReason = "a consequence of an upstream outage: its root alarm notifies for it"

func TestCausedReasonBackfillRewritesOnlyTheOldSentence(t *testing.T) {
	t.Parallel()
	f := newCorrFixture(t)
	raw, err := db.FS.ReadFile(causedReasonMigration)
	if err != nil {
		t.Fatalf("read the migration: %v", err)
	}
	up, down, ok := strings.Cut(string(raw), "-- migrate:down")
	if !ok {
		t.Fatal("the migration has no -- migrate:down")
	}
	up = strings.TrimPrefix(up, "-- migrate:up")

	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(f.ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}

	root := f.raise(t, "switch-1", "high", "unreachable")
	kid := f.raise(t, "display-1", "high", "unreachable")
	// A row the way an earlier release wrote it.
	exec(`update notification set last_error = $2 where alarm_id = $1::uuid and status = 'suppressed'`, kid.ID, oldCausedReason)
	// A failed row and a snoozed row keep what they say.
	exec(`insert into notification (alarm_id, component_id, transition, rule_name, type_name, target_name, status, last_error)
		values ($1::uuid, $2::uuid, 'raised', 'r', 'webhook', 't', 'suppressed', 'its alarm was snoozed'),
		       ($1::uuid, $2::uuid, 'raised', 'r', 'webhook', 't', 'failed', $3)`, kid.ID, f.comps["display-1"], oldCausedReason+" (edited)")

	count := func(reason string) (n int) {
		t.Helper()
		if err := conn.QueryRow(f.ctx, `select count(*) from notification where last_error = $1`, reason).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := count(oldCausedReason)
	if before == 0 {
		t.Fatal("no row holds the old sentence before the migration")
	}
	for run := 0; run < 2; run++ {
		exec(up)
		if n := count(oldCausedReason); n != 0 {
			t.Fatalf("run %d: %d rows still hold the old sentence", run, n)
		}
		if n := count(storage.CausedSuppressed); n != before {
			t.Fatalf("run %d: %d rows hold the new sentence, want %d", run, n, before)
		}
		if n := count("its alarm was snoozed"); n != 1 {
			t.Fatalf("run %d: the snoozed row changed", run)
		}
		if n := count(oldCausedReason + " (edited)"); n != 1 {
			t.Fatalf("run %d: a row with other text changed", run)
		}
	}
	// The rewritten row still names its root alarm.
	for _, n := range f.rows(t, kid.ID) {
		if n.LastError == storage.CausedSuppressed && (n.RootComponentName != "switch-1" || n.RootAlarmID != root.ID) {
			t.Errorf("a rewritten row names root %q on %q, want %s on switch-1", n.RootAlarmID, n.RootComponentName, root.ID)
		}
	}
	exec(down)
	if n := count(oldCausedReason); n != before {
		t.Fatalf("down restored %d rows, want %d", n, before)
	}
	exec(up)
}
