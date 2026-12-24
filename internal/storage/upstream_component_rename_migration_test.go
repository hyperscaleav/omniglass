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

// The component a value came through is its upstream component (ADR-3624,
// #3633): the one that manages or schedules the value's owner. It was called
// the conduit, and the columns that carried it were
// source_conduit_id (on metric_series, property and event) and conduit_id (on
// identity_binding and unbound_identity, which a later migration moves into
// manages_relationship and unmatched_record). The migration is a rename:
// these tests plant rows under the old names, migrate forward, and read the
// same rows by the new names.

const upstreamRenameVersion = "20261217140001"

const upstreamRenameFile = "migrations/20261217140001_upstream_component_rename.sql"

// oldNameAt is a database one step below the rename, holding a row under each
// old column name, and the ids those rows name.
type oldNameAt struct {
	conn       *pgx.Conn
	manager    string
	system     string
	bindingID  string
	seriesID   int64
	propertyID int64
	eventID    int64
}

func plantRowsUnderTheOldNames(t *testing.T, dsn string) oldNameAt {
	t.Helper()
	if err := migrate.RollbackBelow(dsn, upstreamRenameVersion); err != nil {
		t.Fatalf("roll back below the rename: %v", err)
	}
	ctx := context.Background()
	conn := connectDSN(t, dsn)
	f := newCommandFixture(t, conn)
	o := oldNameAt{conn: conn, manager: f.compID}
	if err := conn.QueryRow(ctx, `insert into system (name) values ('sys1') returning id`).Scan(&o.system); err != nil {
		t.Fatalf("system: %v", err)
	}
	if err := conn.QueryRow(ctx, `insert into metric_series (metric_type_id, owner_kind, system_id, provenance, source, source_conduit_id)
		values ($1, 'system', $2, 'observed', 'meetings-cloud/http', $3) returning id`, f.mtID, o.system, f.compID).Scan(&o.seriesID); err != nil {
		t.Fatalf("a series under the old name: %v", err)
	}
	if err := conn.QueryRow(ctx, `insert into property (owner_kind, system_id, property_type_id, value, source, source_conduit_id)
		values ('system', $1, $2, '"live"', 'meetings-cloud/http', $3) returning id`, o.system, f.ptID, f.compID).Scan(&o.propertyID); err != nil {
		t.Fatalf("a property row under the old name: %v", err)
	}
	if err := conn.QueryRow(ctx, `insert into event (owner_kind, system_id, event_type_id, source, source_conduit_id)
		values ('system', $1, $2, 'meetings-cloud/http', $3) returning id`, o.system, f.etID, f.compID).Scan(&o.eventID); err != nil {
		t.Fatalf("an event row under the old name: %v", err)
	}
	if err := conn.QueryRow(ctx, `insert into identity_binding (conduit_id, property_type_id, value, owner_kind, system_id)
		values ($1, $2, 'R-415A', 'system', $3) returning id`, f.compID, f.ptID, o.system).Scan(&o.bindingID); err != nil {
		t.Fatalf("a binding under the old name: %v", err)
	}
	if _, err := conn.Exec(ctx, `insert into unbound_identity (conduit_id, property_type_id, value, heard_count, first_heard_at, last_heard_at)
		values ($1, $2, 'R-999', 4, now(), now())`, f.compID, f.ptID); err != nil {
		t.Fatalf("an unbound identity under the old name: %v", err)
	}
	return o
}

// columnsNamed lists the table.column pairs in the public schema whose column
// is named name, partitions and children included.
func columnsNamed(t *testing.T, conn *pgx.Conn, name string) []string {
	t.Helper()
	rows, err := conn.Query(context.Background(), `select table_name || '.' || column_name from information_schema.columns
		where table_schema = 'public' and column_name = $1 order by 1`, name)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// valueColumns drops the relationship tables from cols: they name their
// upstream component in a column of the same name from the start.
func valueColumns(cols []string) []string {
	var out []string
	for _, c := range cols {
		if !strings.Contains(c, "relationship") {
			out = append(out, c)
		}
	}
	return out
}

// TestUpstreamRenameKeepsEveryRow: a row written under the old column name
// is read by the new one after the migration, with its value untouched, and
// no table is left carrying either old name. Rolled back, the old names return.
func TestUpstreamRenameKeepsEveryRow(t *testing.T) {
	t.Parallel()
	dsn := storagetest.NewDSN(t)
	o := plantRowsUnderTheOldNames(t, dsn)
	ctx := context.Background()

	if err := migrate.Run(dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	for _, q := range []struct{ what, sql string }{
		{"series", `select upstream_component_id::text from metric_series where id = $1`},
		{"property", `select upstream_component_id::text from property where id = $1`},
		{"event", `select upstream_component_id::text from event where id = $1`},
	} {
		var id int64
		switch q.what {
		case "series":
			id = o.seriesID
		case "property":
			id = o.propertyID
		default:
			id = o.eventID
		}
		var got string
		if err := o.conn.QueryRow(ctx, q.sql, id).Scan(&got); err != nil {
			t.Fatalf("read the %s row by the new name: %v", q.what, err)
		}
		if got != o.manager {
			t.Errorf("%s upstream_component_id = %q, want the component %q it carried before", q.what, got, o.manager)
		}
	}
	var binding, unmatched string
	if err := o.conn.QueryRow(ctx, `select upstream_component_id::text from manages_relationship where id = $1`, o.bindingID).Scan(&binding); err != nil {
		t.Fatalf("read the relationship the binding became: %v", err)
	}
	if err := o.conn.QueryRow(ctx, `select upstream_component_id::text from unmatched_record where value = 'R-999'`).Scan(&unmatched); err != nil {
		t.Fatalf("read the unmatched record the unbound identity became: %v", err)
	}
	if binding != o.manager || unmatched != o.manager {
		t.Errorf("relationship %q and unmatched record %q, want both the component %q", binding, unmatched, o.manager)
	}
	// A second series with the same key and another managing component still gets its own
	// row: the unique series key kept the column, under its new name.
	if _, err := o.conn.Exec(ctx, `insert into metric_series (metric_type_id, owner_kind, system_id, provenance, source, upstream_component_id)
		select metric_type_id, owner_kind, system_id, provenance, source, null from metric_series where id = $1`, o.seriesID); err != nil {
		t.Errorf("a series key with no upstream component beside the one that has it: %v", err)
	}
	// The key holds the record too since #3820, which the service's one link names.
	if _, err := o.conn.Exec(ctx, `insert into metric_series (metric_type_id, owner_kind, system_id, provenance, source, upstream_component_id, record_id)
		select metric_type_id, owner_kind, system_id, provenance, source, upstream_component_id, record_id from metric_series where id = $1`, o.seriesID); err == nil {
		t.Errorf("the same series key twice was accepted, want the unique series key to still hold")
	}
	for _, old := range []string{"source_conduit_id", "conduit_id"} {
		if got := columnsNamed(t, o.conn, old); len(got) != 0 {
			t.Errorf("columns still named %s: %v", old, got)
		}
	}
	// log_line.upstream_component_id comes later (#3739), so a log line says which component it came through.
	want := []string{"event.upstream_component_id", "log_line.upstream_component_id", "metric_series.upstream_component_id", "property.upstream_component_id", "unmatched_record.upstream_component_id"}
	if got := valueColumns(columnsNamed(t, o.conn, "upstream_component_id")); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("columns named upstream_component_id = %v, want %v", got, want)
	}
	var left []string
	rows, err := o.conn.Query(ctx, `select conname from pg_constraint where conname ilike '%conduit%'`)
	if err != nil {
		t.Fatal(err)
	}
	if left, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil || len(left) != 0 {
		t.Errorf("constraints still named for the conduit: %v (err %v)", left, err)
	}

	if err := migrate.RollbackBelow(dsn, upstreamRenameVersion); err != nil {
		t.Fatalf("roll back: %v", err)
	}
	if got := valueColumns(columnsNamed(t, o.conn, "upstream_component_id")); len(got) != 0 {
		t.Errorf("after the rollback columns still named upstream_component_id: %v", got)
	}
	if got := columnsNamed(t, o.conn, "source_conduit_id"); len(got) != 3 {
		t.Errorf("after the rollback source_conduit_id is on %v, want three tables", got)
	}
}

// TestUpstreamRenameRunsTwice: the file run again over a database it has
// migrated changes nothing and does not fail, and run over one that never had
// the old names (a fresh install ran the old files then this one, so both
// hold) is the same case. The database is held at the schema the rename left,
// before the two identity tables it names are gone.
func TestUpstreamRenameRunsTwice(t *testing.T) {
	t.Parallel()
	dsn := storagetest.NewDSN(t)
	o := plantRowsUnderTheOldNames(t, dsn)
	ctx := context.Background()
	raw, err := db.FS.ReadFile(upstreamRenameFile)
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- migrate:down")

	if err := migrate.Run(dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	if err := migrate.RollbackBelow(dsn, bindingsMoveVersion); err != nil {
		t.Fatalf("hold the schema the rename left: %v", err)
	}
	for i := 1; i <= 2; i++ {
		if _, err := o.conn.Exec(ctx, strings.TrimPrefix(up, "-- migrate:up")); err != nil {
			t.Fatalf("run %d of the rename over a migrated database: %v", i, err)
		}
	}
	var n int
	if err := o.conn.QueryRow(ctx, `select count(*) from metric_series where upstream_component_id = $1::uuid`, o.manager).Scan(&n); err != nil || n != 1 {
		t.Errorf("after running twice %d series rows carry the component (err %v), want 1", n, err)
	}
}
