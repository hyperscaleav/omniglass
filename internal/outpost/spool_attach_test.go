package outpost

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
)

func bareSpool() *telemetrySpool {
	pub := &stubPublisher{down: true}
	return newTelemetrySpool(collection.TelemetrySubject("edge-1"), "edge-1", pub.publish)
}

// An outpost given a folder it cannot use still runs: it holds what it
// cannot send in memory, at the memory caps, and says what to fix (#3413).
func TestAnOutpostThatCannotUseItsFolderWarnsAndHoldsInMemory(t *testing.T) {
	t.Parallel()
	notADir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notADir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	s := bareSpool()
	attachDisk(s, Config{SpoolDir: filepath.Join(notADir, "spool")}, slog.New(slog.NewTextHandler(&logs, nil)))()
	if s.store != nil || s.maxBytes != maxSpoolBytes || s.maxBatches != maxSpoolBatches {
		t.Fatalf("store %v, caps %d bytes %d batches; want memory at the memory caps", s.store, s.maxBytes, s.maxBatches)
	}
	if !strings.Contains(logs.String(), "could not use the spool folder") {
		t.Fatalf("no warning said so: %s", logs.String())
	}
}

// With a folder, the spool keeps its batches there at the disk caps, or the
// ones the operator set.
func TestAnOutpostWithAFolderKeepsItsBatchesThereAtTheDiskCaps(t *testing.T) {
	t.Parallel()
	s := bareSpool()
	release := attachDisk(s, Config{SpoolDir: t.TempDir()}, slog.New(slog.DiscardHandler))
	defer release()
	if s.store == nil || s.maxBytes != DefaultSpoolMaxBytes || s.maxAge != DefaultSpoolMaxAge || s.maxBatches != diskSpoolBatches {
		t.Fatalf("store %v, caps %d bytes %s %d batches", s.store, s.maxBytes, s.maxAge, s.maxBatches)
	}
	s2 := bareSpool()
	release2 := attachDisk(s2, Config{SpoolDir: t.TempDir(), SpoolMaxBytes: 1 << 20, SpoolMaxAge: time.Hour}, slog.New(slog.DiscardHandler))
	defer release2()
	if s2.maxBytes != 1<<20 || s2.maxAge != time.Hour {
		t.Fatalf("caps %d bytes %s, want the operator's", s2.maxBytes, s2.maxAge)
	}
}
