// Package evalhash is the hash of the evaluator's source (#3618, #3620): the
// files that decide what an evaluation costs. The bench records it with each
// run, and the build stamps it into the server binary, so the capacity gate
// can tell whether the cost model was measured on the code it runs.
//
// It reads only the standard library, so the small command that prints the
// hash for a build (cmd/evaluatorhash) compiles in a moment.
package evalhash

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Dir is one directory the hash reads: a path under the repository root and
// the file name patterns in it (path.Match, no subdirectories).
type Dir struct {
	Dir      string
	Patterns []string
}

// Source is the source the hash covers: the files that decide what an
// evaluation costs. A test file is never hashed. It is a list in code, not a
// guess, so a change to it is a change a reviewer sees.
//
//   - internal/storage: the evaluation passes, wake-ups, marks, strategies and
//     batches (eval_*.go, evaluation_holder.go, pipeline*.go), the rule
//     evaluators (*rule_eval.go, rule_binding_eval.go), and the calc
//     evaluator (calc_eval*.go, calc_fold*.go, calc_state.go, calc_tier.go,
//     calc_default_window.go). Then what those run: a batch of systems
//     with their slots and bindings, a sample decided against a rule and its
//     window, the alarms opened, cleared and explained, the health they
//     move, and the marks that wake a pass.
//   - internal/rules: the rule engine every evaluation runs.
//   - internal/correlate: what picks an alarm's cause.
//   - internal/evalbench and cmd/evalbench: the bench itself, since what it
//     drives and counts is part of what it measures.
var Source = []Dir{
	{"internal/storage", []string{"eval_*.go", "evaluation_holder.go", "pipeline*.go", "*rule_eval.go", "rule_binding_eval.go",
		"calc_eval*.go", "calc_fold*.go", "calc_state.go", "calc_tier.go", "calc_default_window.go",
		"system_event_rule_batch.go", "system_event_rule_bindings.go", "system_rule_slots.go",
		"alarms.go", "system_alarms.go", "alarm_correlation.go", "correlation_when.go", "health.go", "health_batch.go",
		"event_due.go", "rule_judge.go", "rule_window.go"}},
	{"internal/rules", []string{"*.go"}},
	{"internal/correlate", []string{"*.go"}},
	{"internal/evalbench", []string{"*.go"}},
	{"cmd/evalbench", []string{"*.go"}},
}

// Hash is the hash of the evaluator's source under root and how many files
// it covers. It reads each file's repository path and bytes in path order, so
// it does not depend on where the tree is, the files' times or the order the
// directory lists them in. A change to any covered file, a file added to or
// removed from the set, or a file renamed changes it; a change to a test or
// to any other file does not.
func Hash(root string) (string, int, error) {
	var files []string
	for _, src := range Source {
		entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(src.Dir)))
		if err != nil {
			return "", 0, err
		}
		for _, e := range entries {
			if e.IsDir() || !Covers(src, e.Name()) {
				continue
			}
			files = append(files, src.Dir+"/"+e.Name())
		}
	}
	if len(files) == 0 {
		return "", 0, errors.New("evalhash: no evaluator source under " + root)
	}
	slices.Sort(files)
	h := sha256.New()
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f)))
		if err != nil {
			return "", 0, err
		}
		h.Write([]byte(f))
		h.Write([]byte{0})
		h.Write(b)
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)), len(files), nil
}

// Covers is whether the file name in src's directory is one the hash reads:
// it matches one of src's patterns and is not a test.
func Covers(src Dir, name string) bool {
	if strings.HasSuffix(name, "_test.go") {
		return false
	}
	for _, p := range src.Patterns {
		if ok, _ := filepath.Match(p, name); ok {
			return true
		}
	}
	return false
}
