package cli

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/config"
	"github.com/hyperscaleav/omniglass/internal/embeddedpg"
	"github.com/hyperscaleav/omniglass/internal/migrate"
)

// openDatabase makes c.DSN name a database that is up. A configured DSN is left
// exactly as it is, and the nil it returns then is safe to Close and to wait
// on. With none, it opens the Postgres Omniglass brings with it (ADR-3946) and
// puts that one's DSN in c.
//
// command is who is asking. The server needs the database to itself, and so
// does migrate, which must not change the schema under a running server
// (#3402); every other command shares a running server's.
//
// A database made by this very call gets its tables here. That is the one case
// outside `omniglass migrate` that applies migrations: there is no data, no
// other program and no older version for it to surprise.
func openDatabase(ctx context.Context, c *config.Config, command string, log *slog.Logger) (*embeddedpg.DB, error) {
	if c.DSN != "" {
		return nil, nil
	}
	port, err := strconv.Atoi(strings.TrimSpace(c.EmbeddedPort))
	if err != nil || port < 0 || port > 65535 {
		return nil, fmt.Errorf("OMNIGLASS_EMBEDDED_PORT %q: want a port, 0 to 65535", c.EmbeddedPort)
	}
	db, err := embeddedpg.Open(ctx, embeddedpg.Options{
		Dir: c.EmbeddedDataDir, Port: port, Holder: command, Log: log, Create: migrate.Create,
		Shared: command != "server" && command != "migrate",
	})
	if err != nil {
		return nil, err
	}
	log.Info("using the database omniglass keeps itself; set OMNIGLASS_DSN to use a PostgreSQL you run",
		"dir", c.EmbeddedDataDir, "postgres", embeddedpg.PostgresVersion)
	c.DSN = db.DSN
	return db, nil
}

// commandLogger is where a one-time command says what it did to reach the
// database: stderr, so what it prints for a person or a script stays clean.
func commandLogger() *slog.Logger { return slog.New(slog.NewTextHandler(os.Stderr, nil)) }

// closeDatabase closes db into err, so a Postgres that did not stop is not
// silent.
func closeDatabase(db *embeddedpg.DB, err *error) {
	if cerr := db.Close(); *err == nil {
		*err = cerr
	}
}
