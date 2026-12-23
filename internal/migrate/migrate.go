// Package migrate applies the embedded dbmate migration set. It is extracted
// from the CLI so tests can migrate an ephemeral database without going through
// the cobra layer.
package migrate

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/amacneil/dbmate/v2/pkg/dbmate"
	_ "github.com/amacneil/dbmate/v2/pkg/driver/postgres"
	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/redact"
)

// Run applies all pending migrations against dsn. It first refuses a database
// a newer build migrated (ErrSchemaAhead), so an older image never
// applies its own migrations on a schema it does not know (#1289). Guard and
// migrations run under one advisory lock (withLock), so concurrent runs
// against one database take turns: the first migrates, the rest wait, then
// judge the schema the first left and find nothing to do (#1288).
func Run(dsn string) error { return run(dsn, os.Stdout) }

func run(dsn string, log io.Writer) error {
	return withDBMate(dsn, func(mate *dbmate.DB) error {
		mate.Log = log
		return withLock(mate, func() error {
			if err := guardHead(mate); err != nil {
				return err
			}
			return mate.Migrate()
		})
	})
}

// Create gives a database that was just made its tables. It is Run without the
// line per migration, which on a first start is the whole history and tells
// the person starting it nothing.
func Create(dsn string) error {
	return run(dsn, io.Discard)
}

// Check reports whether the database dsn names has the schema this binary
// needs, and applies nothing. Everything but `omniglass migrate` calls it
// before opening the database: ErrSchemaBehind when a migration is pending,
// ErrSchemaAhead when a newer build migrated it (#3402).
func Check(dsn string) error {
	return withDBMate(dsn, func(mate *dbmate.DB) error {
		applied, err := appliedVersions(mate)
		if err != nil {
			return err
		}
		known, err := knownVersions()
		if err != nil {
			return err
		}
		if err := checkHead(applied, known); err != nil {
			return err
		}
		return checkApplied(applied, known)
	})
}

// RollbackAll rolls every applied migration back, leaving an empty schema. It
// loops until dbmate reports nothing left (ErrNoRollback), so it needs no step
// count and stays correct as migrations are added. The production binary never
// rolls back; this exists so the down migrations get round-trip test coverage,
// since a down that fails (bad SQL) is a real bug the forward-only path cannot
// catch.
func RollbackAll(dsn string) error {
	return withDBMate(dsn, func(mate *dbmate.DB) error {
		for {
			if err := mate.Rollback(); err != nil {
				if errors.Is(err, dbmate.ErrNoRollback) {
					return nil
				}
				return err
			}
		}
	})
}

// RollbackOne rolls the single most recently applied migration back, leaving the
// database at the schema immediately before it. The production binary never rolls
// back; this exists so a test can stand a database up at the previous schema,
// write rows the way the old shape allowed, and then migrate forward over them,
// which is the only honest way to assert an upgrade preserves behavior.
func RollbackOne(dsn string) error {
	return withDBMate(dsn, func(mate *dbmate.DB) error { return mate.Rollback() })
}

// RollbackBelow rolls applied migrations back until none at or after version
// remains, leaving the database at the schema immediately before the named
// migration. A backfill test names the migration it exercises rather than
// assuming it is the newest (RollbackOne), so the test stays honest as later
// migrations land on top. Versions are the dbmate timestamps, so string
// comparison orders them.
func RollbackBelow(dsn, version string) error {
	return withDBMate(dsn, func(mate *dbmate.DB) error {
		for {
			migs, err := mate.FindMigrations()
			if err != nil {
				return err
			}
			head := ""
			for _, m := range migs {
				if m.Applied && m.Version > head {
					head = m.Version
				}
			}
			if head == "" || head < version {
				return nil
			}
			if err := mate.Rollback(); err != nil {
				return err
			}
		}
	})
}

func withDBMate(dsn string, fn func(*dbmate.DB) error) error {
	// Through redact: a DSN carries the database password, which url.Parse's
	// error quotes, and every direct-database command reads it here.
	u, err := redact.ParseURL(dsn, "the database DSN ($OMNIGLASS_DSN or $DATABASE_URL)")
	if err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	mate := dbmate.New(u)
	mate.FS = db.FS
	mate.MigrationsDir = []string{"migrations"}
	mate.AutoDumpSchema = false
	if err := fn(mate); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	return nil
}
