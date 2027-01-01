package evalbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tree writes a small source tree: one file the hash covers in each
// directory it reads, a test file, and one it does not cover.
func tree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for path, body := range map[string]string{
		"internal/storage/eval_pass.go":      "package storage\n",
		"internal/storage/pipeline.go":       "package storage\n",
		"internal/storage/rule_eval.go":      "package storage\n",
		"internal/storage/eval_pass_test.go": "package storage\n",
		"internal/storage/gateway.go":        "package storage\n",
		"internal/rules/criteria.go":         "package rules\n",
		"internal/correlate/correlate.go":    "package correlate\n",
		"internal/evalbench/loop.go":         "package evalbench\n",
		"cmd/evalbench/main.go":              "package main\n",
		"docs/page.md":                       "page\n",
	} {
		write(t, root, path, body)
	}
	return root
}

func write(t *testing.T, root, path, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The evaluator's hash is the same on every call and wherever the tree is, it
// changes when a file it covers changes, is added or is removed, and does not
// change for a test or any file it does not cover.
func TestEvaluatorHashFollowsTheEvaluatorsSource(t *testing.T) {
	t.Parallel()
	root := tree(t)
	h1, n, err := EvaluatorHash(root)
	if err != nil || h1 == "" || n != 7 {
		t.Fatalf("hash %q over %d files, %v; want a hash over 7 files", h1, n, err)
	}
	if h2, _, _ := EvaluatorHash(root); h2 != h1 {
		t.Errorf("two calls on one tree: %s and %s", h1, h2)
	}
	if h2, _, _ := EvaluatorHash(tree(t)); h2 != h1 {
		t.Errorf("the same files in another directory: %s and %s", h1, h2)
	}
	for _, c := range []struct {
		what, path, body string
		changes          bool
	}{
		{"an evaluation pass edited", "internal/storage/eval_pass.go", "package storage // changed\n", true},
		{"the rule engine edited", "internal/rules/criteria.go", "package rules // changed\n", true},
		{"the bench edited", "internal/evalbench/loop.go", "package evalbench // changed\n", true},
		{"the command edited", "cmd/evalbench/main.go", "package main // changed\n", true},
		{"an evaluator file added", "internal/storage/eval_wake.go", "package storage\n", true},
		{"a test edited", "internal/storage/eval_pass_test.go", "package storage // changed\n", false},
		{"a file the hash does not cover edited", "internal/storage/gateway.go", "package storage // changed\n", false},
		{"a page edited", "docs/page.md", "changed\n", false},
	} {
		r := tree(t)
		write(t, r, c.path, c.body)
		h, _, err := EvaluatorHash(r)
		if err != nil {
			t.Fatal(err)
		}
		if (h != h1) != c.changes {
			t.Errorf("%s: hash changed %v, want %v", c.what, h != h1, c.changes)
		}
	}
	r := tree(t)
	if err := os.Remove(filepath.Join(r, "internal/storage/pipeline.go")); err != nil {
		t.Fatal(err)
	}
	if h, _, _ := EvaluatorHash(r); h == h1 {
		t.Error("removing an evaluator file left the hash as it was")
	}
	if _, _, err := EvaluatorHash(t.TempDir()); err == nil {
		t.Error("an empty directory has an evaluator hash")
	}
}

// A run's build record is the tree it ran from: present on a real tree,
// the same on two reads, and a source tree that is not a git tree has its
// hash and no commit.
func TestReadBuildIsPresentAndStable(t *testing.T) {
	t.Parallel()
	b1, b2 := ReadBuild(""), ReadBuild("")
	if b1 != b2 {
		t.Fatalf("two reads of one tree: %+v and %+v", b1, b2)
	}
	if len(b1.EvaluatorHash) != 64 || b1.EvaluatorFiles < 20 || b1.Commit == "" {
		t.Errorf("build %+v, want a commit and a sha256 over the evaluator's files", b1)
	}
	b := ReadBuild(tree(t))
	if b.EvaluatorHash == "" || b.EvaluatorFiles != 7 || b.Modified {
		t.Errorf("a plain tree's build %+v, want its hash over 7 files", b)
	}
	if h, _, _ := EvaluatorHash(tree(t)); b.EvaluatorHash != h {
		t.Errorf("the build's hash %s is not the tree's %s", b.EvaluatorHash, h)
	}
}

// The run report carries the build it was measured on, through its JSON file.
func TestARunReportRecordsItsBuild(t *testing.T) {
	t.Parallel()
	want := ReadBuild(tree(t))
	path := filepath.Join(t.TempDir(), "run.json")
	if err := WriteJSON(path, Report{Build: want}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"evaluator_hash": "`+want.EvaluatorHash+`"`) {
		t.Errorf("the report file does not carry the evaluator hash:\n%s", raw)
	}
	got, _, err := ReadReport(path)
	if err != nil || got.Build != want {
		t.Errorf("read back build %+v, %v; want %+v", got.Build, err, want)
	}
}

// The hash covers the files an evaluation runs through beside the passes
// themselves: how a system's rules are read and evaluated together, how an
// alarm opens, clears and is explained, and the health it moves. Each pattern
// still names a file, so a file renamed or split fails here instead of
// dropping out of the hash unseen.
func TestEvaluatorHashCoversWhatAnEvaluationRuns(t *testing.T) {
	t.Parallel()
	root := findRoot()
	if root == "" {
		t.Fatal("the test does not run inside the repository")
	}
	covered := map[string]bool{}
	for _, src := range evaluatorSource {
		for _, p := range src.Patterns {
			found, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(src.Dir), p))
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			for _, f := range found {
				if !strings.HasSuffix(f, "_test.go") {
					covered[src.Dir+"/"+filepath.Base(f)] = true
					n++
				}
			}
			if n == 0 {
				t.Errorf("%s/%s names no source file", src.Dir, p)
			}
		}
	}
	for _, f := range []string{
		"system_event_rule_batch.go", "system_event_rule_bindings.go", "system_rule_slots.go",
		"alarms.go", "system_alarms.go", "alarm_correlation.go", "correlation_when.go",
		"health.go", "health_batch.go",
		"event_due.go", "rule_judge.go", "rule_window.go",
	} {
		if !covered["internal/storage/"+f] {
			t.Errorf("the evaluator's hash leaves out internal/storage/%s", f)
		}
	}
}
