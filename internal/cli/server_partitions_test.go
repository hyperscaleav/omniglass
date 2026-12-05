package cli

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/config"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// Two replicas on one database resolve one ingest partition count, whatever
// each one's environment says: the first to boot seeds the stored setting and
// the rest read it (#3267).
func TestIngestPartitionsAreOneValuePerDeployment(t *testing.T) {
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()

	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))

	first, err := resolveIngestPartitions(ctx, gw, config.Config{IngestPartitions: "8"}, log)
	if err != nil {
		t.Fatal(err)
	}
	second, err := resolveIngestPartitions(ctx, gw, config.Config{IngestPartitions: "16"}, log)
	if err != nil {
		t.Fatal(err)
	}
	third, err := resolveIngestPartitions(ctx, gw, config.Config{}, log)
	if err != nil {
		t.Fatal(err)
	}
	if first != 8 || second != 8 || third != 8 {
		t.Fatalf("partitions = %d, %d, %d; want 8 on every boot (the first seeds it)", first, second, third)
	}
	if !strings.Contains(logs.String(), "OMNIGLASS_INGEST_PARTITIONS") || !strings.Contains(logs.String(), "ingest.partitions") {
		t.Fatalf("no deprecation warning naming the variable and the setting:\n%s", logs.String())
	}
}

func TestIngestPartitionsDefaultAndRefusal(t *testing.T) {
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	log := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))

	if _, err := resolveIngestPartitions(ctx, gw, config.Config{IngestPartitions: "65"}, log); err == nil || !strings.Contains(err.Error(), "OMNIGLASS_INGEST_PARTITIONS") {
		t.Fatalf("err = %v, want one naming OMNIGLASS_INGEST_PARTITIONS", err)
	}
	n, err := resolveIngestPartitions(ctx, gw, config.Config{}, log)
	if err != nil || n != 4 {
		t.Fatalf("partitions = %d, %v; want the default 4", n, err)
	}
}

// A stored count outside 1 to 64 (written past the API, or by a file) is
// refused at boot naming the setting, not run as some other count (#3267).
func TestIngestPartitionsRefuseAStoredCountOutOfRange(t *testing.T) {
	for _, c := range []struct {
		stored int
		env    string
	}{{0, ""}, {100, ""}, {0, "8"}, {100, "8"}} {
		stored := c.stored
		ctx := context.Background()
		gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := gw.SeedSettingKey(ctx, "platform", "ingest", "partitions", stored); err != nil {
			t.Fatal(err)
		}
		log := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
		_, err = resolveIngestPartitions(ctx, gw, config.Config{IngestPartitions: c.env}, log)
		gw.Close()
		if err == nil || !strings.Contains(err.Error(), "ingest.partitions") {
			t.Fatalf("stored %d, env %q: err = %v, want one naming the ingest.partitions setting", stored, c.env, err)
		}
	}
}

// The deprecation warning says which value won: the env value when it seeded
// the setting, else the stored one, with the env value ignored (#3267).
func TestLegacyPartitionsNotice(t *testing.T) {
	seeded := legacyPartitionsNotice(8, true, 8)
	if !strings.Contains(seeded, "seeded") {
		t.Errorf("seeded notice %q does not say it seeded the setting", seeded)
	}
	same := legacyPartitionsNotice(8, false, 8)
	if strings.Contains(same, "ignored") {
		t.Errorf("a matching value was not ignored: %q", same)
	}
	differs := legacyPartitionsNotice(16, false, 8)
	for _, want := range []string{"OMNIGLASS_INGEST_PARTITIONS=16", "ignored", "ingest.partitions", "8", "settings API"} {
		if !strings.Contains(differs, want) {
			t.Errorf("differing notice %q lacks %q", differs, want)
		}
	}
}
