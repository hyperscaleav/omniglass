package bus

import (
	"os"
	"path/filepath"
	"testing"
)

// legacyStreamDir makes the directory an earlier release's OG_TELEMETRY stream
// has under the store, and returns the directory that holds its blocks.
func legacyStreamDir(t *testing.T, storeDir string) string {
	t.Helper()
	d := filepath.Join(storeDir, "jetstream", "$G", "streams", telemetryStream, "msgs")
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	return d
}

// A store directory is a path, not a pattern: one named with glob characters
// (a bracket, a star, a question mark) still holds the stream it holds, so its
// batches are drained instead of stranded (#3302).
func TestAStoreDirWithPatternCharactersStillHoldsItsLegacyStream(t *testing.T) {
	for _, name := range []string{"store[1]", "st[or]e", "store*", "stor?", "[", "a]b[c"} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), name)
			legacyStreamDir(t, dir)
			if !holdsLegacyStream(dir) {
				t.Fatalf("a store dir named %q holding the stream reads as holding none", name)
			}
		})
	}
	if holdsLegacyStream(filepath.Join(t.TempDir(), "store[1]")) {
		t.Fatal("a store dir with no stream reads as holding one")
	}
	if holdsLegacyStream("") {
		t.Fatal("an empty store dir reads as holding a stream")
	}
}

// A store whose JetStream directory cannot be read is not read as holding no
// stream in silence: the read error is returned for the boot to log.
func TestAnUnreadableStoreIsReportedNotReadAsEmpty(t *testing.T) {
	dir := t.TempDir()
	legacyStreamDir(t, dir)
	js := filepath.Join(dir, "jetstream")
	if err := os.Chmod(js, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(js, 0o755) })
	if os.Geteuid() == 0 {
		t.Skip("root reads a directory with no permissions")
	}
	if _, err := legacyStreamDirs(dir); err == nil {
		t.Fatal("an unreadable jetstream directory read as no stream, with no error")
	}
}

// The stream holds messages when any of its blocks has bytes in it; an empty
// stream (no blocks, or empty ones) holds none.
func TestALegacyStreamHoldsMessagesWhenABlockHasBytes(t *testing.T) {
	dir := t.TempDir()
	msgs := legacyStreamDir(t, dir)
	dirs, err := legacyStreamDirs(dir)
	if err != nil || len(dirs) != 1 {
		t.Fatalf("stream dirs %v, %v; want the one", dirs, err)
	}
	if legacyStreamHoldsMessages(dirs) {
		t.Fatal("a stream with no blocks holds messages")
	}
	if err := os.WriteFile(filepath.Join(msgs, "1.blk"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if legacyStreamHoldsMessages(dirs) {
		t.Fatal("a stream with an empty block holds messages")
	}
	if err := os.WriteFile(filepath.Join(msgs, "1.blk"), []byte("batch"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !legacyStreamHoldsMessages(dirs) {
		t.Fatal("a stream with a block of bytes holds no messages")
	}
}
