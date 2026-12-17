package storage_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A driver spec names how each record is found in a block called record_key.
// It was called identity. The migration renames the block in every stored
// spec, changes nothing else in it, and changes nothing on a second run
// (#3633).

const recordKeyVersion = "20261217150238"

func TestDriverSpecsSayRecordKeyAfterTheMigration(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	if err := migrate.Run(dsn); err != nil {
		t.Fatal(err)
	}
	if err := migrate.RollbackBelow(dsn, recordKeyVersion); err != nil {
		t.Fatalf("roll back below the rename: %v", err)
	}
	conn := connectDSN(t, dsn)
	oldSpec := `{"version":1,"transport":"http","polls":[
		{"name":"rooms","records":"rooms","identity":{"key":"ucc-room-id","extract":{"jsonpath":"id"}},"emits":[{"name":"x"}]},
		{"name":"about","emits":[{"name":"y"}]}],
	 "listeners":[{"name":"started","records":"r","identity":{"key":"ucc-room-id","extract":{"jsonpath":"h"}},"emits":[]}]}`
	plain := `{"version":1,"transport":"http","polls":[{"name":"about","emits":[]}]}`
	already := `{"version":1,"polls":[{"name":"rooms","record_key":{"key":"k","extract":{"jsonpath":"id"}}}]}`
	mustExec(t, conn, `insert into driver (name, label, spec) values ('old-d', 'Old', $1::jsonb), ('plain-d', 'Plain', $2::jsonb), ('new-d', 'New', $3::jsonb)`, oldSpec, plain, already)

	specs := func() map[string]string {
		rows, err := conn.Query(ctx, `select name, spec::text from driver where name in ('old-d','plain-d','new-d')`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out := map[string]string{}
		for rows.Next() {
			var n, s string
			if err := rows.Scan(&n, &s); err != nil {
				t.Fatal(err)
			}
			out[n] = s
		}
		return out
	}
	if err := migrate.Run(dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	after := specs()
	var got map[string]any
	if err := json.Unmarshal([]byte(after["old-d"]), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{}
	_ = json.Unmarshal([]byte(`{"version":1,"transport":"http","polls":[
		{"name":"rooms","records":"rooms","record_key":{"key":"ucc-room-id","extract":{"jsonpath":"id"}},"emits":[{"name":"x"}]},
		{"name":"about","emits":[{"name":"y"}]}],
	 "listeners":[{"name":"started","records":"r","record_key":{"key":"ucc-room-id","extract":{"jsonpath":"h"}},"emits":[]}]}`), &want)
	gb, _ := json.Marshal(got)
	wb, _ := json.Marshal(want)
	if string(gb) != string(wb) {
		t.Fatalf("old spec after the migration\n got %s\nwant %s", gb, wb)
	}
	for _, n := range []string{"plain-d", "new-d"} {
		var a, b any
		_ = json.Unmarshal([]byte(after[n]), &a)
		src := map[string]string{"plain-d": plain, "new-d": already}[n]
		_ = json.Unmarshal([]byte(src), &b)
		x, _ := json.Marshal(a)
		y, _ := json.Marshal(b)
		if string(x) != string(y) {
			t.Fatalf("%s changed: %s", n, x)
		}
	}

	// The rename is the whole migration: run it again by hand, and nothing
	// moves.
	up := upSQL(t, "migrations/20261217150238_driver_specs_say_record_key.sql")
	if _, err := conn.Exec(ctx, up); err != nil {
		t.Fatalf("second run: %v", err)
	}
	again := specs()
	for n, s := range after {
		if again[n] != s {
			t.Fatalf("%s changed on a second run:\n%s\n%s", n, s, again[n])
		}
	}
}

// upSQL is a migration file's up half, to run by hand against a database that
// already ran it.
func upSQL(t *testing.T, file string) string {
	t.Helper()
	raw, err := db.FS.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- migrate:down")
	return strings.TrimPrefix(up, "-- migrate:up")
}
