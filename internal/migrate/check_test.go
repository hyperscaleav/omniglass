package migrate_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/jackc/pgx/v5"
)

// TestCheck: a database at this binary's head passes; an empty one, one a
// migration behind and one a newer build migrated are refused, and the check
// itself applies nothing (#3402).
func TestCheck(t *testing.T) {
	ctx := context.Background()
	applied := func(t *testing.T, dsn string) (n int) {
		t.Helper()
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		defer conn.Close(ctx)
		var table bool
		if err := conn.QueryRow(ctx, `select to_regclass('public.schema_migrations') is not null`).Scan(&table); err != nil {
			t.Fatalf("look for schema_migrations: %v", err)
		}
		if !table {
			return -1
		}
		if err := conn.QueryRow(ctx, `select count(*) from schema_migrations`).Scan(&n); err != nil {
			t.Fatalf("count applied: %v", err)
		}
		return n
	}
	exec := func(t *testing.T, dsn, q string) {
		t.Helper()
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		defer conn.Close(ctx)
		if _, err := conn.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}

	t.Run("at head", func(t *testing.T) {
		if err := migrate.Check(storagetest.NewDSN(t)); err != nil {
			t.Fatalf("check at head = %v, want nil", err)
		}
	})
	for name, prepare := range map[string]func(t *testing.T, dsn string){
		"empty": func(t *testing.T, dsn string) {
			exec(t, dsn, `drop schema public cascade; create schema public`)
		},
		"one behind": func(t *testing.T, dsn string) {
			if err := migrate.RollbackOne(dsn); err != nil {
				t.Fatalf("rollback one: %v", err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dsn := storagetest.NewDSN(t)
			prepare(t, dsn)
			before := applied(t, dsn)
			err := migrate.Check(dsn)
			if !errors.Is(err, migrate.ErrSchemaBehind) {
				t.Fatalf("check = %v, want ErrSchemaBehind", err)
			}
			if !strings.Contains(err.Error(), "omniglass migrate") {
				t.Errorf("refusal %q does not say to run omniglass migrate", err)
			}
			if after := applied(t, dsn); after != before {
				t.Errorf("the check moved schema_migrations from %d rows to %d", before, after)
			}
		})
	}
	t.Run("ahead", func(t *testing.T) {
		dsn := storagetest.NewDSN(t)
		exec(t, dsn, `insert into schema_migrations (version) values ('29991231235959')`)
		if err := migrate.Check(dsn); !errors.Is(err, migrate.ErrSchemaAhead) {
			t.Fatalf("check = %v, want ErrSchemaAhead", err)
		}
	})
}
