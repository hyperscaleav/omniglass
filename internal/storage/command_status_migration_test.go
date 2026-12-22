package storage_test

import (
	"context"
	"io/fs"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// commandFixture stands up the minimal rows a command needs (an owner, both
// catalog lanes, a command_type, and a caused event) and returns their ids.
type commandFixture struct {
	compID, mtID, ptID, ctID, etID string
	evID                           int64
}

func newCommandFixture(t *testing.T, conn *pgx.Conn) commandFixture {
	t.Helper()
	ctx := context.Background()
	var f commandFixture
	if err := conn.QueryRow(ctx, `insert into component (name, product_id) values ('c1', (select id from product where name = 'generic-device')) returning id`).Scan(&f.compID); err != nil {
		t.Fatalf("component: %v", err)
	}
	if err := conn.QueryRow(ctx,
		`insert into metric_type (name, official, data_type) values ('t-metric', false, 'float') returning id`).Scan(&f.mtID); err != nil {
		t.Fatalf("metric_type: %v", err)
	}
	if err := conn.QueryRow(ctx,
		`insert into property_type (name, official, data_type) values ('t-prop', false, 'string') returning id`).Scan(&f.ptID); err != nil {
		t.Fatalf("property_type: %v", err)
	}
	if err := conn.QueryRow(ctx,
		`insert into command_type (name, target_property_type_id) values ('t-cmd', $1) returning id`, f.ptID).Scan(&f.ctID); err != nil {
		t.Fatalf("command_type: %v", err)
	}
	if err := conn.QueryRow(ctx, `insert into event_type (name) values ('t-ev') returning id`).Scan(&f.etID); err != nil {
		t.Fatalf("event_type: %v", err)
	}
	if err := conn.QueryRow(ctx,
		`insert into event (owner_kind, component_id, event_type_id) values ('component', $1, $2) returning id`,
		f.compID, f.etID).Scan(&f.evID); err != nil {
		t.Fatalf("event: %v", err)
	}
	return f
}

// TestCommandStatusMigration asserts the #590 command-status schema: a command
// records its status (default issued, a fixed terminal domain) and the moment
// it settled, with the two coupled (settled_at is null exactly while issued).
func TestCommandStatusMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	conn := connectMigrated(t)
	f := newCommandFixture(t, conn)

	var (
		cmdID     int64
		status    string
		settledAt *string
	)
	if err := conn.QueryRow(ctx,
		`insert into command (owner_kind, component_id, command_type_id, caused_event_id)
		 values ('component', $1, $2, $3) returning id, status, settled_at::text`,
		f.compID, f.ctID, f.evID).Scan(&cmdID, &status, &settledAt); err != nil {
		t.Fatalf("insert command: %v", err)
	}
	if status != "issued" || settledAt != nil {
		t.Errorf("fresh command: status=%q settled_at=%v, want issued with no settled_at", status, settledAt)
	}

	// The status domain is fixed (settled_at set so only the domain can refuse).
	if _, err := conn.Exec(ctx, `update command set status = 'bogus', settled_at = now() where id = $1`, cmdID); err == nil ||
		!strings.Contains(err.Error(), "command_status_check") {
		t.Errorf("bogus status error = %v, want command_status_check violation", err)
	}
	// A terminal status records when it settled; a terminal write without the
	// moment is refused.
	if _, err := conn.Exec(ctx, `update command set status = 'settled' where id = $1`, cmdID); err == nil {
		t.Error("terminal status without settled_at accepted, want refused")
	}
	for _, terminal := range []string{"settled", "failed", "timed-out"} {
		if _, err := conn.Exec(ctx,
			`update command set status = $1, settled_at = now() where id = $2`, terminal, cmdID); err != nil {
			t.Errorf("terminal status %q refused: %v", terminal, err)
		}
	}
}

// TestCommandTypeTargetArcMigration asserts the two-armed target: command_type
// may target a property or a metric, never both.
func TestCommandTypeTargetArcMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	conn := connectMigrated(t)
	f := newCommandFixture(t, conn)

	// A metric-only target is a valid arm.
	mustExec(t, conn, `insert into command_type (name, target_metric_type_id) values ('t-cmd-metric', $1)`, f.mtID)
	// Both arms at once are refused.
	if _, err := conn.Exec(ctx,
		`update command_type set target_metric_type_id = $1 where id = $2`, f.mtID, f.ctID); err == nil ||
		!strings.Contains(err.Error(), "command_type_target_arc_check") {
		t.Errorf("both-target error = %v, want command_type_target_arc_check violation", err)
	}
	// The metric arm is a real FK.
	if _, err := conn.Exec(ctx,
		`insert into command_type (name, target_metric_type_id) values ('t-cmd-dangling', gen_random_uuid())`); err == nil {
		t.Error("dangling target_metric_type_id accepted, want FK violation")
	}
}

// TestIntendedLineageNamesCommand asserts the repointed lineage CHECK on both
// series tables: an intended row must name the command that opened it
// (command_id), while the caused event stays a stamped-but-optional column.
// Every other provenance still refuses command lineage.
func TestIntendedLineageNamesCommand(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	conn := connectMigrated(t)
	f := newCommandFixture(t, conn)

	var cmdID int64
	if err := conn.QueryRow(ctx,
		`insert into command (owner_kind, component_id, command_type_id, caused_event_id)
		 values ('component', $1, $2, $3) returning id`, f.compID, f.ctID, f.evID).Scan(&cmdID); err != nil {
		t.Fatalf("insert command: %v", err)
	}

	// property: an intended row carries its command; the event is optional.
	mustExec(t, conn, `insert into property (owner_kind, component_id, property_type_id, provenance, value, command_id)
		values ('component', $1, $2, 'intended', to_jsonb('hdmi2'::text), $3)`, f.compID, f.ptID, cmdID)
	// An intended row may name no command: what is left once its command is
	// gone (#3633). Its value is history either way.
	mustExec(t, conn, `insert into property (owner_kind, component_id, property_type_id, provenance, value, event_id)
		values ('component', $1, $2, 'intended', to_jsonb('hdmi2'::text), $3)`, f.compID, f.ptID, f.evID)
	// Command lineage belongs to the intended arm only.
	if _, err := conn.Exec(ctx,
		`insert into property (owner_kind, component_id, property_type_id, provenance, value, command_id)
		 values ('component', $1, $2, 'observed', to_jsonb('hdmi2'::text), $3)`, f.compID, f.ptID, cmdID); err == nil ||
		!strings.Contains(err.Error(), "property_lineage_check") {
		t.Errorf("observed property with command lineage error = %v, want property_lineage_check violation", err)
	}
	// The FK is real: a command that does not exist cannot be named.
	if _, err := conn.Exec(ctx,
		`insert into property (owner_kind, component_id, property_type_id, provenance, value, command_id)
		 values ('component', $1, $2, 'intended', to_jsonb('hdmi2'::text), $3)`, f.compID, f.ptID, cmdID+999999); err == nil {
		t.Error("dangling property.command_id accepted, want FK violation")
	}

	// metric: the same lineage on the numeric lane, whose intended rows are
	// its declared tier (#1275): one names its command, or none once that
	// command is gone (#3633), and the hot tier, where observed samples live, has no
	// command lineage to carry at all.
	mustExec(t, conn, storagetest.WideMetricInsert(`owner_kind, component_id, metric_type_id, provenance, value, command_id`,
		`values ('component', $1::uuid, $2::uuid, 'intended', 50, $3::bigint)`), f.compID, f.mtID, cmdID)
	mustExec(t, conn, storagetest.WideMetricInsert(`owner_kind, component_id, metric_type_id, provenance, value, event_id`,
		`values ('component', $1::uuid, $2::uuid, 'intended', 50, $3::bigint)`), f.compID, f.mtID, f.evID)
	var hotLineage bool
	if err := conn.QueryRow(ctx, `select exists (select 1 from information_schema.columns
		where table_name = 'metric' and column_name in ('command_id', 'event_id'))`).Scan(&hotLineage); err != nil || hotLineage {
		t.Errorf("the metric hot tier carries command or event lineage (%v), want none", err)
	}
}

// A command's intended values outlive it (#3633): its row goes when its
// component is deleted, and a value it set on another owner stays on that
// owner, its command link cleared. A command outlives the component that sent
// it the same way, and what it held goes with it.
func TestACommandsValuesOutliveIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	conn := connectMigrated(t)
	f := newCommandFixture(t, conn)
	var sender, other string
	for name, id := range map[string]*string{"sender": &sender, "other": &other} {
		if err := conn.QueryRow(ctx, `insert into component (name, product_id) select $1, product_id from component where id = $2 returning id`, name, f.compID).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	var cmdID int64
	if err := conn.QueryRow(ctx, `insert into command (owner_kind, component_id, command_type_id, caused_event_id,
			relationship_type, relationship_id, target_kind, target_id, via_component_id)
		values ('component', $1, $2, $3, 'management', uuidv7(), 'component', $4, $5) returning id`, f.compID, f.ctID, f.evID, other, sender).Scan(&cmdID); err != nil {
		t.Fatal(err)
	}
	mustExec(t, conn, `insert into command_hold (command_id, component_id) values ($1, $2)`, cmdID, f.compID)
	mustExec(t, conn, `insert into property (owner_kind, component_id, property_type_id, provenance, value, command_id)
		values ('component', $1, $2, 'intended', to_jsonb('hdmi2'::text), $3)`, other, f.ptID, cmdID)
	mustExec(t, conn, storagetest.WideMetricInsert(`owner_kind, component_id, metric_type_id, provenance, value, command_id`,
		`values ('component', $1::uuid, $2::uuid, 'intended', 50, $3::bigint)`), other, f.mtID, cmdID)

	mustExec(t, conn, `delete from component where id = $1`, sender)
	var cleared bool
	if err := conn.QueryRow(ctx, `select via_component_id is null and relationship_id is not null from command where id = $1`, cmdID).Scan(&cleared); err != nil || !cleared {
		t.Fatalf("after the sender's delete the command reads cleared %v, %v; want it kept with no sender", cleared, err)
	}
	mustExec(t, conn, `delete from component where id = $1`, f.compID)
	for what, q := range map[string]struct {
		sql  string
		want int
	}{
		"the command":         {`select count(*) from command where id = $1`, 0},
		"its hold":            {`select count(*) from command_hold where command_id = $1`, 0},
		"the property it set": {`select count(*) from property where component_id = '` + other + `' and provenance = 'intended' and command_id is null and $1::bigint > 0`, 1},
		"the metric it set": {`select count(*) from metric_declared d join metric_series s on s.id = d.series_id
			where s.component_id = '` + other + `' and d.command_id is null and $1::bigint > 0`, 1},
	} {
		var n int
		if err := conn.QueryRow(ctx, q.sql, cmdID).Scan(&n); err != nil || n != q.want {
			t.Errorf("%s: %d rows, %v; want %d", what, n, err, q.want)
		}
	}
}

// The routed command migration re-adds the value history's key and CHECK
// without reading the history under their locks: the older, stricter ones it
// drops already proved every row, so the new ones are added NOT VALID and hold
// each row written from then on (#3633).
func TestTheRoutedCommandMigrationReadsNoHistoryUnderItsLock(t *testing.T) {
	t.Parallel()
	conn := connectMigrated(t)
	for _, name := range []string{"property_command_id_fkey", "property_lineage_check", "metric_declared_command_id_fkey"} {
		var validated bool
		if err := conn.QueryRow(context.Background(), `select convalidated from pg_constraint where conname = $1`, name).Scan(&validated); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if validated {
			t.Errorf("%s was validated, so adding it read every row of the history under its lock", name)
		}
	}
}

// The management and routed command migrations run a second time over rows
// written since change nothing (#3633).
func TestTheRoutedCommandMigrationsRunTwiceChangeNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	// Stood just before membership joined the relationship view (#3636), the
	// last view these migrations wrote.
	dsn := storagetest.NewDSN(t)
	if err := migrate.RollbackBelow(dsn, membershipMoveVersion); err != nil {
		t.Fatal(err)
	}
	conn := connectDSN(t, dsn)
	f := newCommandFixture(t, conn)
	var manager string
	if err := conn.QueryRow(ctx, `insert into component (name, product_id) select 'manager', product_id from component where id = $1 returning id`, f.compID).Scan(&manager); err != nil {
		t.Fatal(err)
	}
	mustExec(t, conn, `with r as (insert into manages_relationship (upstream_component_id, upstream_instance, downstream_component_id, key_id, value, by)
			values ($1, 'com-1', $2, $5, 'com-1', 'hand') returning id),
		c as (insert into command (owner_kind, component_id, command_type_id, caused_event_id, relationship_type, relationship_id, target_kind, target_id, via_component_id)
			select 'component', $2, $3, $4, 'manages', r.id, 'component', $2, $1 from r returning id)
		insert into command_hold (command_id, component_id) select c.id, $2 from c`, manager, f.compID, f.ctID, f.evID, f.ptID)
	snapshot := func() string {
		t.Helper()
		var s string
		if err := conn.QueryRow(ctx, `select (select string_agg(r::text, '|' order by r.id) from manages_relationship r)
			|| (select string_agg(h::text, '|' order by h.id) from relationship_history h)
			|| (select string_agg(c::text, '|' order by c.id) from command c)
			|| (select string_agg(h::text, '|' order by h.id) from command_hold h)
			|| (select string_agg(conrelid::regclass || conname || pg_get_constraintdef(oid), '|' order by conrelid::regclass::text, conname) from pg_constraint
				where conrelid::regclass::text in ('command', 'command_hold', 'manages_relationship', 'property', 'metric_declared'))
			|| (select string_agg(indexdef, '|' order by indexdef) from pg_indexes
				where tablename in ('command', 'command_hold', 'manages_relationship', 'schedules_relationship', 'property', 'metric_declared'))
			|| pg_get_viewdef('relationship'::regclass)`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := snapshot()
	for _, name := range []string{"20261217140000_manages_relationship.sql", "20261217140002_relationship_schedules.sql", "20261217140003_relationship_view_schedules.sql", "20261217140004_routed_command.sql"} {
		raw, err := fs.ReadFile(db.FS, "migrations/"+name)
		if err != nil {
			t.Fatal(err)
		}
		up, _, _ := strings.Cut(string(raw), "-- migrate:down")
		if _, err := conn.Exec(ctx, up); err != nil {
			t.Fatalf("%s a second time: %v", name, err)
		}
	}
	if after := snapshot(); after != before {
		t.Errorf("the second run changed something\nbefore %s\nafter  %s", before, after)
	}
}

// TestIntendedLineageBackfill proves the migration repoints existing intended
// rows from their event to that event's command: stand the database at the
// previous schema, write an intended row the old way (event lineage only),
// and migrate forward over it.
func TestIntendedLineageBackfill(t *testing.T) {
	t.Parallel()
	dsn := storagetest.NewDSN(t)
	// Below the command-status migration itself, wherever it now sits in the
	// stack: this test writes rows in the shape that migration retired.
	if err := migrate.RollbackBelow(dsn, "20260805210000"); err != nil {
		t.Fatalf("rollback below the lineage migration: %v", err)
	}
	conn := connectDSN(t, dsn)
	ctx := context.Background()
	f := newCommandFixture(t, conn)

	var cmdID int64
	if err := conn.QueryRow(ctx,
		`insert into command (owner_kind, component_id, command_type_id, caused_event_id)
		 values ('component', $1, $2, $3) returning id`, f.compID, f.ctID, f.evID).Scan(&cmdID); err != nil {
		t.Fatalf("insert command: %v", err)
	}
	var rowID int64
	if err := conn.QueryRow(ctx,
		`insert into property (owner_kind, component_id, property_type_id, provenance, value, event_id)
		 values ('component', $1, $2, 'intended', to_jsonb('hdmi2'::text), $3) returning id`,
		f.compID, f.ptID, f.evID).Scan(&rowID); err != nil {
		t.Fatalf("insert old-shape intended row: %v", err)
	}

	if err := migrate.Run(dsn); err != nil {
		t.Fatalf("migrate forward over old-shape rows: %v", err)
	}
	var gotCmd *int64
	if err := conn.QueryRow(ctx, `select command_id from property where id = $1`, rowID).Scan(&gotCmd); err != nil {
		t.Fatalf("read backfilled row: %v", err)
	}
	if gotCmd == nil || *gotCmd != cmdID {
		t.Errorf("backfilled command_id = %v, want %d (the event's command)", gotCmd, cmdID)
	}
}

// TestIntendedLineageBackfillRefusesOrphan proves the migration refuses loudly
// on an intended row whose command cannot be recovered from its event, instead
// of guessing or leaving a row the new CHECK would refuse.
func TestIntendedLineageBackfillRefusesOrphan(t *testing.T) {
	t.Parallel()
	dsn := storagetest.NewDSN(t)
	// Below the command-status migration itself, wherever it now sits in the
	// stack: this test writes rows in the shape that migration retired.
	if err := migrate.RollbackBelow(dsn, "20260805210000"); err != nil {
		t.Fatalf("rollback below the lineage migration: %v", err)
	}
	conn := connectDSN(t, dsn)
	ctx := context.Background()
	f := newCommandFixture(t, conn)

	// An intended row whose event no command claims: unrecoverable lineage.
	if _, err := conn.Exec(ctx,
		`insert into property (owner_kind, component_id, property_type_id, provenance, value, event_id)
		 values ('component', $1, $2, 'intended', to_jsonb('hdmi2'::text), $3)`, f.compID, f.ptID, f.evID); err != nil {
		t.Fatalf("insert orphan intended row: %v", err)
	}
	if err := migrate.Run(dsn); err == nil {
		t.Fatal("migrate over an unrecoverable intended row succeeded, want a loud refusal")
	} else if !strings.Contains(err.Error(), "intended") {
		t.Errorf("refusal error = %v, want it to name the intended row", err)
	}
}
