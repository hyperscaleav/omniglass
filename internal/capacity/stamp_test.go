package capacity

import (
	"os"
	"testing"
)

// stampProbeEnv names the hash a build test stamped this test binary with
// (internal/build, TestTheMakefileStampsTheEvaluatorHash). Unset, the probe
// does not run.
const stampProbeEnv = "OMNIGLASS_STAMP_PROBE_EVALUATOR_HASH"

// A plain go test is not stamped: the binary does not know its evaluation
// code, so the gate reads every model as not current.
func TestAPlainTestBinaryIsNotStamped(t *testing.T) {
	if os.Getenv(stampProbeEnv) != "" {
		t.Skip("this run was stamped on purpose")
	}
	if got := BuildEvaluatorHash(); got != "" {
		t.Errorf("a plain go test is stamped with %q", got)
	}
}

// The probe the build test runs: built with the Makefile's ldflags, the
// binary reads back the hash the build computed.
func TestStampProbe(t *testing.T) {
	want := os.Getenv(stampProbeEnv)
	if want == "" {
		t.Skip("run by internal/build with the Makefile's ldflags")
	}
	if got := BuildEvaluatorHash(); got != want {
		t.Errorf("the binary is stamped with %q, want %q", got, want)
	}
}
