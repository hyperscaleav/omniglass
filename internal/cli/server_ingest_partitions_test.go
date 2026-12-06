package cli

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/config"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// OMNIGLASS_INGEST_PARTITIONS sized a lane count the server no longer has
// (#3302): a landing pool sized from the database pool replaced it. A set
// variable is ignored and said so on every boot, so an operator learns it can
// go; an unset one says nothing.
func TestAnIgnoredIngestPartitionsVariableWarnsOnBoot(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))

	warnIgnoredIngestPartitions(config.Config{}, log)
	if logs.Len() != 0 {
		t.Fatalf("an unset variable logged %q", logs.String())
	}

	warnIgnoredIngestPartitions(config.Config{IngestPartitions: " 16 "}, log)
	for _, want := range []string{"level=WARN", "OMNIGLASS_INGEST_PARTITIONS=16", "ignored", "database pool"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("the warning %q lacks %q", logs.String(), want)
		}
	}

	// A value that would once have failed the boot is ignored all the same.
	logs.Reset()
	warnIgnoredIngestPartitions(config.Config{IngestPartitions: "not-a-number"}, log)
	if !strings.Contains(logs.String(), "ignored") {
		t.Errorf("a malformed value was not reported ignored: %q", logs.String())
	}
}

// A database a build from before this release booted may hold the ingest
// settings row that build stored: the setting is gone, and the row must leave
// the settings it resolves readable, so a boot over it does not fail (#3302).
func TestAStoredIngestPartitionsRowDoesNotBreakTheSettings(t *testing.T) {
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, `insert into setting_binding (scope, user_id, namespace, doc, locks)
		values ('platform', null, 'ingest', '{"partitions": 8}'::jsonb, '[]'::jsonb)`); err != nil {
		t.Fatalf("store the old row: %v", err)
	}

	if _, err := gw.Settings().EffectiveTyped(ctx); err != nil {
		t.Fatalf("resolve the settings over the old ingest row: %v", err)
	}
	if _, err := gw.Settings().Resolve(ctx); err != nil {
		t.Fatalf("resolve the settings with their provenance over the old ingest row: %v", err)
	}
}
