package evalbench

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
)

// The build that measured a run (#3618). A curve is only the evaluator's
// curve while the evaluator is the code it was measured on, so each run
// records the git commit it ran from and a hash of the evaluator's source. A
// later check (#3620) compares the recorded hash with the source it is
// asked about, and a curve measured on other code is flagged.

// evaluatorSource is the source the hash covers: the files that decide what
// an evaluation costs. Each entry is a directory under the repository root and
// the file name patterns in it (path.Match, no subdirectories); a test file
// is never hashed. It is a list in code, not a guess, so a change to it is a
// change a reviewer sees.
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
//   - internal/evalbench and cmd/evalbench: the bench itself, since what it
//     drives and counts is part of what it measures.
var evaluatorSource = []struct {
	Dir      string
	Patterns []string
}{
	{"internal/storage", []string{"eval_*.go", "evaluation_holder.go", "pipeline*.go", "*rule_eval.go", "rule_binding_eval.go",
		"calc_eval*.go", "calc_fold*.go", "calc_state.go", "calc_tier.go", "calc_default_window.go",
		"system_event_rule_batch.go", "system_event_rule_bindings.go", "system_rule_slots.go",
		"alarms.go", "system_alarms.go", "alarm_correlation.go", "health.go", "health_batch.go",
		"event_due.go", "rule_judge.go", "rule_window.go"}},
	{"internal/rules", []string{"*.go"}},
	{"internal/evalbench", []string{"*.go"}},
	{"cmd/evalbench", []string{"*.go"}},
}

// Build is the build that measured a run.
type Build struct {
	// Commit is the git commit the source tree was at ("" when it is not
	// a git tree and the binary carries none).
	Commit string `json:"commit"`
	// Modified is true when a file the hash covers differs from Commit, so
	// the hash is not the commit's.
	Modified bool `json:"modified,omitempty"`
	// EvaluatorHash is the sha256 of the evaluator's source (EvaluatorHash
	// in this package), "" when no source tree was found to read.
	EvaluatorHash string `json:"evaluator_hash"`
	// EvaluatorFiles is how many files the hash covers.
	EvaluatorFiles int `json:"evaluator_files"`
}

// ReadBuild is the build of the source tree at root. An empty root is the
// tree the process runs in: the nearest directory, from the working one up,
// that holds go.mod and internal/evalbench. With no tree to read it records
// the commit the binary was stamped with, if any, and no hash.
func ReadBuild(root string) Build {
	if root == "" {
		root = findRoot()
	}
	var b Build
	if root != "" {
		if h, n, err := EvaluatorHash(root); err == nil {
			b.EvaluatorHash, b.EvaluatorFiles = h, n
		}
		b.Commit, b.Modified = gitState(root)
	}
	if b.Commit == "" {
		b.Commit = stampedCommit()
	}
	return b
}

// EvaluatorHash is the hash of the evaluator's source under root
// (evaluatorSource) and how many files it covers. It reads each file's
// repository path and bytes in path order, so it does not depend on where the
// tree is, the files' times or the order the directory lists them in. A
// change to any covered file, a file added to or removed from the set, or a
// file renamed changes it; a change to a test or to any other file does not.
func EvaluatorHash(root string) (string, int, error) {
	var files []string
	for _, src := range evaluatorSource {
		entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(src.Dir)))
		if err != nil {
			return "", 0, err
		}
		for _, e := range entries {
			if e.IsDir() || strings.HasSuffix(e.Name(), "_test.go") || !matchesAny(src.Patterns, e.Name()) {
				continue
			}
			files = append(files, src.Dir+"/"+e.Name())
		}
	}
	if len(files) == 0 {
		return "", 0, errors.New("evalbench: no evaluator source under " + root)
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

func matchesAny(patterns []string, name string) bool {
	for _, p := range patterns {
		if ok, _ := filepath.Match(p, name); ok {
			return true
		}
	}
	return false
}

// findRoot is the repository root above the working directory, "" when the
// working directory is not inside one.
func findRoot() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	for {
		_, e1 := os.Stat(filepath.Join(dir, "go.mod"))
		_, e2 := os.Stat(filepath.Join(dir, "internal", "evalbench"))
		if e1 == nil && e2 == nil {
			return dir
		}
		up := filepath.Dir(dir)
		if up == dir || errors.Is(e1, fs.ErrPermission) {
			return ""
		}
		dir = up
	}
}

// gitState is the commit the tree at root is at and whether a file the hash
// covers differs from it; "" and false when git cannot say.
func gitState(root string) (commit string, modified bool) {
	out, err := exec.Command("git", "-C", root, "rev-parse", "HEAD").Output()
	if err != nil {
		return "", false
	}
	commit = strings.TrimSpace(string(out))
	args := []string{"-C", root, "status", "--porcelain", "--"}
	for _, src := range evaluatorSource {
		args = append(args, src.Dir)
	}
	st, err := exec.Command("git", args...).Output()
	if err != nil {
		return commit, false
	}
	for _, line := range strings.Split(strings.TrimSpace(string(st)), "\n") {
		if line == "" {
			continue
		}
		name := strings.TrimSpace(line[2:])
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		dir, file := filepath.Split(filepath.ToSlash(name))
		for _, src := range evaluatorSource {
			if strings.TrimSuffix(dir, "/") == src.Dir && matchesAny(src.Patterns, file) {
				return commit, true
			}
		}
	}
	return commit, false
}

// stampedCommit is the commit the Go toolchain stamped the binary with.
func stampedCommit() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" {
			return s.Value
		}
	}
	return ""
}
