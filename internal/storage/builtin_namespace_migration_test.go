package storage_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// The platform's catalog namespace is builtin, not og (ADR-0318, amended
// 2026-12-03): it says what it is beside local. A forward migration moves
// every og row to builtin in place, so a row keeps its uuid and every sample,
// rule input and contract line that names it keeps its meaning.

const builtinNamespaceVersion = "20261203213103"

// namespaceColumnTables is every table that stores a catalog namespace.
var namespaceColumnTables = []string{
	"metric_type", "property_type", "event_type", "command_type",
	"component_type", "system_type", "location_type", "secret_type",
	"severity_level", "notification_type", "component_event_rule", "action_rule", "calc_rule",
	"vendor", "product", "driver", "standard", "role", "notification_target",
}

// schemaNamingOg lists every function, constraint and index whose source
// still names the og namespace.
func schemaNamingOg(t *testing.T, conn *pgx.Conn) []string {
	t.Helper()
	rows, err := conn.Query(context.Background(), `
		select 'function ' || p.proname from pg_proc p join pg_namespace n on n.oid = p.pronamespace
		 where n.nspname = 'public' and (p.prosrc like '%''og''%' or p.prosrc like '%og/%')
		union all
		select 'constraint ' || conname from pg_constraint
		 where pg_get_constraintdef(oid) like '%''og''%' or conname like '%\_og\_%'
		union all
		select 'index ' || indexname from pg_indexes where schemaname = 'public' and indexdef like '%''og''%'`)
	if err != nil {
		t.Fatalf("read the schema: %v", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatalf("read the schema: %v", err)
	}
	return out
}

func countIn(t *testing.T, conn *pgx.Conn, namespace string) int {
	t.Helper()
	total := 0
	for _, table := range namespaceColumnTables {
		// The component event rule sits under its pre-split name below the tier split (#3251).
		if table == "component_event_rule" {
			if err := conn.QueryRow(context.Background(), `select coalesce(to_regclass('component_event_rule'), to_regclass('event_rule'))::text`).Scan(&table); err != nil {
				t.Fatalf("resolve the event rule table: %v", err)
			}
		}
		// Likewise the calc rules: one table below the tier split (#3256), two above.
		tables := []string{table}
		if table == "calc_rule" {
			var comp, sys *string
			if err := conn.QueryRow(context.Background(), `select to_regclass('component_calc_rule')::text, to_regclass('system_calc_rule')::text`).Scan(&comp, &sys); err != nil {
				t.Fatalf("resolve the calc rule tables: %v", err)
			}
			tables = nil
			for _, name := range []*string{comp, sys} {
				if name != nil {
					tables = append(tables, *name)
				}
			}
			if len(tables) == 0 {
				tables = []string{"calc_rule"}
			}
		}
		for _, table := range tables {
			var n int
			if err := conn.QueryRow(context.Background(), `select count(*) from `+table+` where namespace = $1`, namespace).Scan(&n); err != nil {
				t.Fatalf("count %s in %s: %v", namespace, table, err)
			}
			total += n
		}
	}
	return total
}

// TestTheShippedCatalogLivesInBuiltin: on a fresh, seeded install no row and
// no part of the schema names og; the shipped rows are builtin, and only an
// official row may sit there.
func TestTheShippedCatalogLivesInBuiltin(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	conn := connectDSN(t, dsn)
	if n := countIn(t, conn, "og"); n != 0 {
		t.Errorf("%d rows in og on a fresh install, want none", n)
	}
	if n := countIn(t, conn, storage.NamespaceBuiltin); n == 0 {
		t.Error("no shipped row in builtin")
	}
	if got := schemaNamingOg(t, conn); len(got) != 0 {
		t.Errorf("the schema still names og: %v", got)
	}
	if _, err := conn.Exec(ctx, `insert into vendor (namespace, name, label, official) values ('builtin', 'stray', 'Stray', false)`); err == nil ||
		!strings.Contains(err.Error(), "vendor_builtin_official_check") {
		t.Errorf("an unofficial builtin row: err = %v, want vendor_builtin_official_check", err)
	}
}

// TestOgRowsMoveToBuiltinInPlace is the round trip on a database that
// predates the rename: its og rows move to builtin with their uuids, a sample
// naming one by uuid still reads it, a bare name still resolves the
// operator's local row first and then builtin, and a re-run changes nothing.
func TestOgRowsMoveToBuiltinInPlace(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	conn := connectDSN(t, dsn)
	all := scope.Set{All: true}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "codec-1"}, all, all, all, all, all); err != nil {
		t.Fatalf("component: %v", err)
	}
	if err := migrate.RollbackBelow(dsn, builtinNamespaceVersion); err != nil {
		t.Fatalf("roll back below the rename: %v", err)
	}
	shipped := countIn(t, conn, "og")
	if shipped == 0 || countIn(t, conn, storage.NamespaceBuiltin) != 0 {
		t.Fatalf("below the rename: %d og rows, %d builtin, want the shipped rows in og", shipped, countIn(t, conn, storage.NamespaceBuiltin))
	}
	var healthID string
	if err := conn.QueryRow(ctx, `select id::text from property_type where namespace = 'og' and name = 'health'`).Scan(&healthID); err != nil {
		t.Fatalf("og/health: %v", err)
	}
	// The operator's local/headcount shadows og/headcount; og/uptime stands alone.
	// A shadow arises when a release ships a name the operator already holds,
	// so the local row goes first.
	mustExec(t, conn, `insert into metric_type (namespace, name, label, data_type, official) values ('local', 'headcount', 'Headcount', 'float', false)`)
	mustExec(t, conn, `insert into metric_type (namespace, name, label, data_type, official) values
		('og', 'headcount', 'Headcount', 'int', true), ('og', 'uptime-x', 'Uptime', 'float', true)`)
	mustExec(t, conn, `insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
		values (now(), 'component', (select id from component where name = 'codec-1'), $1::uuid, '', to_jsonb('ok'::text), 'observed', 'test')`, healthID)

	if err := migrate.Run(dsn); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if n := countIn(t, conn, "og"); n != 0 {
		t.Errorf("%d rows left in og, want none", n)
	}
	if n := countIn(t, conn, storage.NamespaceBuiltin); n != shipped+2 {
		t.Errorf("%d rows in builtin, want the %d shipped and the two planted", n, shipped+2)
	}
	if got := schemaNamingOg(t, conn); len(got) != 0 {
		t.Errorf("the schema still names og: %v", got)
	}
	var sampled string
	if err := conn.QueryRow(ctx, `select t.namespace || '/' || t.name from property p join property_type t on t.id = p.property_type_id
		where p.source = 'test'`).Scan(&sampled); err != nil || sampled != "builtin/health" {
		t.Errorf("the sample reads %q (%v), want builtin/health on the same row", sampled, err)
	}
	inEffect := map[string]string{}
	rows, err := conn.Query(ctx, `select name, namespace from metric_type_in_effect() where name in ('headcount', 'uptime-x')`)
	if err != nil {
		t.Fatalf("in effect: %v", err)
	}
	for rows.Next() {
		var name, ns string
		if err := rows.Scan(&name, &ns); err != nil {
			t.Fatal(err)
		}
		inEffect[name] = ns
	}
	rows.Close()
	if inEffect["headcount"] != "local" || inEffect["uptime-x"] != "builtin" {
		t.Errorf("a bare name resolves to %v, want headcount in local and uptime-x in builtin", inEffect)
	}
	// An operator's own create still never takes a name builtin holds.
	if _, err := conn.Exec(ctx, `insert into metric_type (namespace, name, label, data_type, official) values ('local', 'uptime-x', 'U', 'float', false)`); err == nil ||
		!strings.Contains(err.Error(), "builtin/uptime-x already holds the name") {
		t.Errorf("a local row taking builtin's name: err = %v, want builtin/uptime-x already holds the name", err)
	}

	// A re-run of the migration's body changes nothing.
	if err := migrate.RollbackBelow(dsn, builtinNamespaceVersion); err != nil {
		t.Fatalf("roll back the rename: %v", err)
	}
	if n := countIn(t, conn, "og"); n != shipped+2 {
		t.Errorf("the down moved %d rows back to og, want %d", n, shipped+2)
	}
	if err := migrate.Run(dsn); err != nil {
		t.Fatalf("migrate again: %v", err)
	}
	if n := countIn(t, conn, storage.NamespaceBuiltin); n != shipped+2 {
		t.Errorf("after a second run %d rows in builtin, want %d", n, shipped+2)
	}
}

// TestAnOperatorsBuiltinRowStopsTheRename: an operator who already named a
// namespace builtin holds rows the rename cannot take over (a builtin row is
// official); the migration refuses, naming the table, rather than merge them.
func TestAnOperatorsBuiltinRowStopsTheRename(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	dsn := storagetest.NewDSN(t)
	conn := connectDSN(t, dsn)
	if err := migrate.RollbackBelow(dsn, builtinNamespaceVersion); err != nil {
		t.Fatalf("roll back below the rename: %v", err)
	}
	mustExec(t, conn, `insert into vendor (namespace, name, label, official) values ('builtin', 'acme', 'Acme', false)`)
	err := migrate.Run(dsn)
	if err == nil || !strings.Contains(err.Error(), "vendor") || !strings.Contains(err.Error(), "builtin") {
		t.Fatalf("migrate over an operator's builtin row: err = %v, want a refusal naming vendor and builtin", err)
	}
}

// builtinNamespaceUpSQL is the rename's up section, for a test that replays
// an older migration's body over rows it stood back in og: the honest upgrade
// runs that body, then this one, then the new binary's boot seed.
func builtinNamespaceUpSQL(t *testing.T) string {
	t.Helper()
	raw, err := db.FS.ReadFile("migrations/" + builtinNamespaceVersion + "_catalog_namespace_builtin.sql")
	if err != nil {
		t.Fatalf("read the builtin namespace migration: %v", err)
	}
	up, _, ok := strings.Cut(string(raw), "-- migrate:down")
	if !ok {
		t.Fatal("the builtin namespace migration has no '-- migrate:down' marker")
	}
	return strings.TrimPrefix(up, "-- migrate:up")
}
