package outpost

import (
	"io"
	"log/slog"
	"testing"
)

func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// TestDefaultLoggerOverlapRestoresOriginal is the #2953 repro: two runs overlap,
// the first returns first, and the process default must still end as it was
// before either started, not as the first run's dead sink.
func TestDefaultLoggerOverlapRestoresOriginal(t *testing.T) {
	// Serial: swaps the process default logger.
	original := testLogger()
	slog.SetDefault(original)
	defer slog.SetDefault(original)

	a, b := testLogger(), testLogger()
	releaseA := installDefaultLogger(a)
	releaseB := installDefaultLogger(b)
	if slog.Default() != b {
		t.Fatalf("default while both live is not the newest run's logger")
	}
	releaseA()
	if slog.Default() != b {
		t.Fatalf("default after the older run returned is not the live run's logger")
	}
	releaseB()
	if slog.Default() != original {
		t.Fatalf("default after every run returned is not the one before the first started")
	}
}

// TestDefaultLoggerOverlapNewestFirst is the other return order: the newest run
// leaves first and the older run's logger takes the default back.
func TestDefaultLoggerOverlapNewestFirst(t *testing.T) {
	// Serial: swaps the process default logger.
	original := testLogger()
	slog.SetDefault(original)
	defer slog.SetDefault(original)

	a, b := testLogger(), testLogger()
	releaseA := installDefaultLogger(a)
	releaseB := installDefaultLogger(b)
	releaseB()
	if slog.Default() != a {
		t.Fatalf("default after the newest run returned is not the older live run's logger")
	}
	releaseA()
	if slog.Default() != original {
		t.Fatalf("default after every run returned is not the one before the first started")
	}
}

// TestDefaultLoggerLeavesAForeignDefault proves a release does not clobber a
// default someone else installed while the run was live.
func TestDefaultLoggerLeavesAForeignDefault(t *testing.T) {
	// Serial: swaps the process default logger.
	original := testLogger()
	slog.SetDefault(original)
	defer slog.SetDefault(original)

	release := installDefaultLogger(testLogger())
	foreign := testLogger()
	slog.SetDefault(foreign)
	release()
	if slog.Default() != foreign {
		t.Fatalf("release replaced a default it did not install")
	}
}

// TestDefaultLoggerReleaseIsIdempotent proves a second release is a no-op, so
// a deferred release plus an explicit one cannot pop another run's logger.
func TestDefaultLoggerReleaseIsIdempotent(t *testing.T) {
	// Serial: swaps the process default logger.
	original := testLogger()
	slog.SetDefault(original)
	defer slog.SetDefault(original)

	a, b := testLogger(), testLogger()
	releaseA := installDefaultLogger(a)
	releaseB := installDefaultLogger(b)
	releaseA()
	releaseA()
	if slog.Default() != b {
		t.Fatalf("a repeated release disturbed the live run's default")
	}
	releaseB()
	if slog.Default() != original {
		t.Fatalf("default not restored")
	}
}
