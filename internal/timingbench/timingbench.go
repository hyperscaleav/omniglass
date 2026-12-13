// Package timingbench marks the tests whose result depends on how fast the
// host is: capacity runs on the wall clock, a fleet pulling all at once, a
// footprint that depends on the time of day. A slow shared runner fails them
// whatever the change says, so they run nightly and not in the PR gate
// (#3493).
package timingbench

import (
	"os"
	"testing"
)

// Require skips t unless OMNIGLASS_TIMING_BENCH is set, as make test-timing
// sets it. A test that calls it is also named in the Makefile's TIMING_BENCHES
// (scripts/timing_bench_test.go holds the two together).
func Require(t testing.TB) {
	t.Helper()
	if os.Getenv("OMNIGLASS_TIMING_BENCH") == "" {
		t.Skip("timing bench: runs nightly, or with make test-timing (#3493)")
	}
}
