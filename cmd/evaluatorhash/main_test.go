package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/evalbench"
)

// The hash the build stamps is the hash the bench records: the command, run at
// the repository root the way the Makefile and the Dockerfile run it, prints
// evalbench.EvaluatorHash of the same tree (#3620).
func TestTheCommandPrintsTheBenchsEvaluatorHash(t *testing.T) {
	t.Parallel()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	want, _, err := evalbench.EvaluatorHash(root)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "run", "./cmd/evaluatorhash")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go run ./cmd/evaluatorhash: %v", err)
	}
	if got := strings.TrimSpace(string(out)); got != want {
		t.Errorf("the command printed %q, want the bench's hash %q", got, want)
	}
	if string(out) != want+"\n" {
		t.Errorf("the command printed %q, want the hash and one newline", out)
	}
}

// With no evaluator source under the root it fails and writes nothing, so a
// build that cannot read the tree is not stamped with a wrong value.
func TestTheCommandFailsWithNoSource(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	if err := run(&b, t.TempDir()); err == nil || b.Len() != 0 {
		t.Errorf("an empty tree: error %v, output %q; want an error and nothing written", err, b.String())
	}
}
