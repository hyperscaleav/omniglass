package storage_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// The component a value came through is named by a neutral word (#3633): it
// manages the value's owner or schedules it, so the column that holds it is
// upstream_component_id and a firing's list of them upstream_component_ids.
// The migration is a rename: these tests plant rows under the old names,
// migrate forward, and read the same rows by the new names.

const upstreamRenameVersion = "20261219180000"

const upstreamRenameFile = "migrations/20261219180000_upstream_component.sql"

// managedByAt is a database one step below the rename, holding a row under
// each old column name.
type managedByAt struct {
	conn       *pgx.Conn
	component  string
	seriesID   int64
	propertyID int64
	eventID    int64
}

func plantRowsUnderManagedBy(t *testing.T, dsn string) managedByAt {
	t.Helper()
	if err := migrate.Run(dsn); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := migrate.RollbackBelow(dsn, upstreamRenameVersion); err != nil {
		t.Fatalf("roll back below the rename: %v", err)
	}
	ctx := context.Background()
	conn := connectDSN(t, dsn)
	f := newCommandFixture(t, conn)
	o := managedByAt{conn: conn, component: f.compID}
	var system string
	if err := conn.QueryRow(ctx, `insert into system (name) values ('sys1') returning id`).Scan(&system); err != nil {
		t.Fatalf("system: %v", err)
	}
	if err := conn.QueryRow(ctx, `insert into metric_series (metric_type_id, owner_kind, system_id, provenance, source, managed_by_id)
		values ($1, 'system', $2, 'observed', 'meetings-cloud/http', $3) returning id`, f.mtID, system, f.compID).Scan(&o.seriesID); err != nil {
		t.Fatalf("a series under the old name: %v", err)
	}
	if err := conn.QueryRow(ctx, `insert into property (owner_kind, system_id, property_type_id, value, source, managed_by_id)
		values ('system', $1, $2, '"live"', 'meetings-cloud/http', $3) returning id`, system, f.ptID, f.compID).Scan(&o.propertyID); err != nil {
		t.Fatalf("a property row under the old name: %v", err)
	}
	if err := conn.QueryRow(ctx, `insert into event (owner_kind, system_id, event_type_id, source, managed_by_id)
		values ('system', $1, $2, 'meetings-cloud/http', $3) returning id`, system, f.etID, f.compID).Scan(&o.eventID); err != nil {
		t.Fatalf("an event row under the old name: %v", err)
	}
	if _, err := conn.Exec(ctx, `insert into unmatched_record (managed_by_id, key_id, value, heard_count, first_heard_at, last_heard_at)
		values ($1, $2, 'R-999', 4, now(), now())`, f.compID, f.ptID); err != nil {
		t.Fatalf("an unmatched record under the old name: %v", err)
	}
	return o
}

// TestUpstreamRenameKeepsEveryRow: a row written under the old column name is
// read by the new one after the migration, with its value untouched, and no
// table, constraint or index is left carrying the old name. Rolled back, the
// old names return.
func TestUpstreamRenameKeepsEveryRow(t *testing.T) {
	t.Parallel()
	dsn := storagetest.NewDSN(t)
	o := plantRowsUnderManagedBy(t, dsn)
	ctx := context.Background()

	if err := migrate.Run(dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	for _, q := range []struct {
		what string
		sql  string
		id   any
	}{
		{"series", `select upstream_component_id::text from metric_series where id = $1`, o.seriesID},
		{"property", `select upstream_component_id::text from property where id = $1`, o.propertyID},
		{"event", `select upstream_component_id::text from event where id = $1`, o.eventID},
		{"unmatched record", `select upstream_component_id::text from unmatched_record where value = $1`, "R-999"},
	} {
		var got string
		if err := o.conn.QueryRow(ctx, q.sql, q.id).Scan(&got); err != nil {
			t.Fatalf("read the %s row by the new name: %v", q.what, err)
		}
		if got != o.component {
			t.Errorf("%s upstream_component_id = %q, want the component %q it carried before", q.what, got, o.component)
		}
	}
	// The unique series key kept the column, under its new name.
	if _, err := o.conn.Exec(ctx, `insert into metric_series (metric_type_id, owner_kind, system_id, provenance, source, upstream_component_id)
		select metric_type_id, owner_kind, system_id, provenance, source, upstream_component_id from metric_series where id = $1`, o.seriesID); err == nil {
		t.Errorf("the same series key twice was accepted, want the unique series key to still hold")
	}
	for _, old := range []string{"managed_by_id", "managed_by"} {
		if got := columnsNamed(t, o.conn, old); len(got) != 0 {
			t.Errorf("columns still named %s: %v", old, got)
		}
	}
	want := []string{"alarm.upstream_component_ids", "component_event_rule_firing.upstream_component_ids", "system_event_rule_firing.upstream_component_ids"}
	if got := columnsNamed(t, o.conn, "upstream_component_ids"); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("columns named upstream_component_ids = %v, want %v", got, want)
	}
	rows, err := o.conn.Query(ctx, `select relname from pg_class where relnamespace = 'public'::regnamespace and relname ilike '%managed%'
		union all select conname from pg_constraint where connamespace = 'public'::regnamespace and conname ilike '%managed_by%'`)
	if err != nil {
		t.Fatal(err)
	}
	if left, err := pgx.CollectRows(rows, pgx.RowTo[string]); err != nil || len(left) != 0 {
		t.Errorf("indexes or constraints still named for managed by: %v (err %v)", left, err)
	}

	if err := migrate.RollbackBelow(dsn, upstreamRenameVersion); err != nil {
		t.Fatalf("roll back: %v", err)
	}
	if got := columnsNamed(t, o.conn, "upstream_component_ids"); len(got) != 0 {
		t.Errorf("after the rollback columns still named upstream_component_ids: %v", got)
	}
	if got := columnsNamed(t, o.conn, "managed_by_id"); len(got) != 4 {
		t.Errorf("after the rollback managed_by_id is on %v, want four tables", got)
	}
}

// TestUpstreamRenameRunsTwice: the file run again over a database it has
// migrated changes nothing and does not fail.
func TestUpstreamRenameRunsTwice(t *testing.T) {
	t.Parallel()
	dsn := storagetest.NewDSN(t)
	o := plantRowsUnderManagedBy(t, dsn)
	ctx := context.Background()
	raw, err := db.FS.ReadFile(upstreamRenameFile)
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- migrate:down")
	if err := migrate.Run(dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	for i := 1; i <= 2; i++ {
		if _, err := o.conn.Exec(ctx, strings.TrimPrefix(up, "-- migrate:up")); err != nil {
			t.Fatalf("run %d of the rename over a migrated database: %v", i, err)
		}
	}
	var n int
	if err := o.conn.QueryRow(ctx, `select count(*) from metric_series where upstream_component_id = $1::uuid`, o.component).Scan(&n); err != nil || n != 1 {
		t.Errorf("after running twice %d series rows carry the component (err %v), want 1", n, err)
	}
}
