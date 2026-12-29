package evalbench

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/evalhash"
)

// The build that measured a run (#3618). A curve is only the evaluator's
// curve while the evaluator is the code it was measured on, so each run
// records the git commit it ran from and a hash of the evaluator's source. A
// later check (#3620) compares the recorded hash with the source it is
// asked about, and a curve measured on other code is flagged.

// evaluatorSource is the source the hash covers (evalhash.Source): the files
// that decide what an evaluation costs.
var evaluatorSource = evalhash.Source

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

// EvaluatorHash is the hash of the evaluator's source under root and how many
// files it covers (evalhash.Hash). The build stamps the same hash into the
// server binary (cmd/evaluatorhash), so a run's hash and a server's compare.
func EvaluatorHash(root string) (string, int, error) {
	return evalhash.Hash(root)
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
			if strings.TrimSuffix(dir, "/") == src.Dir && evalhash.Covers(src, file) {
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
