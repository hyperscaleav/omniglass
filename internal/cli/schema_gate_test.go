package cli

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/lab"
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// Only `omniglass migrate` changes the schema (#3402): every other command
// that opens the database refuses one that is behind, and leaves it behind.
func TestCommandsRefuseASchemaThatIsBehind(t *testing.T) {
	commands := map[string]func(context.Context) error{
		"server": func(ctx context.Context) error { return runServer(ctx, "test", false, "") },
		"bootstrap": func(ctx context.Context) error {
			return runBootstrap(ctx, "root", "", "", "", time.Hour)
		},
		"token": func(ctx context.Context) error { return runToken(ctx, "root", time.Hour, "a token") },
		"set-password": func(ctx context.Context) error {
			return runSetPassword(ctx, "root", "a-long-password", false)
		},
		"seed-dev": func(ctx context.Context) error {
			return runSeedDev(ctx, io.Discard, seedDevFlags{scenario: lab.EmptyScenario})
		},
	}
	for name, run := range commands {
		t.Run(name, func(t *testing.T) {
			dsn := storagetest.NewDSN(t)
			if err := migrate.RollbackOne(dsn); err != nil {
				t.Fatalf("rollback one: %v", err)
			}
			dir := t.TempDir()
			t.Setenv("OMNIGLASS_DSN", dsn)
			t.Setenv("OMNIGLASS_DATA_DIR", dir)
			t.Setenv("OMNIGLASS_ADDR", "127.0.0.1:0")
			t.Setenv("OMNIGLASS_NATS_ADDR", "127.0.0.1:0")
			t.Setenv("OMNIGLASS_NATS_STORE_DIR", filepath.Join(dir, "nats"))
			// A server that wrongly boots stops here instead of hanging.
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()

			if err := run(ctx); !errors.Is(err, migrate.ErrSchemaBehind) {
				t.Fatalf("%s on a schema one behind = %v, want ErrSchemaBehind", name, err)
			}
			if err := migrate.Check(dsn); !errors.Is(err, migrate.ErrSchemaBehind) {
				t.Fatalf("%s moved the schema: check now = %v", name, err)
			}
		})
	}
}
