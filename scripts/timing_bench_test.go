package scripts

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Timing benches run nightly, not in the PR gate (#3493). A test is one by
// calling timingbench.Require, which skips it unless make test-timing set
// OMNIGLASS_TIMING_BENCH. make test-timing picks them by name, so a test
// missing from TIMING_BENCHES would run nowhere at all.
func TestTheNightlyRunNamesEveryTimingBench(t *testing.T) {
	var gated, pkgs []string
	root := ".."
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); path != root && (strings.HasPrefix(n, ".") || n == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || !callsTimingGate(fn.Body) {
				continue
			}
			gated = append(gated, fn.Name.Name)
			rel, err := filepath.Rel(root, filepath.Dir(path))
			if err != nil {
				return err
			}
			pkgs = append(pkgs, "./"+filepath.ToSlash(rel)+"/")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(gated) == 0 {
		t.Fatal("no test calls timingbench.Require")
	}
	slices.Sort(gated)
	slices.Sort(pkgs)
	pkgs = slices.Compact(pkgs)

	named := makefileList(t, "TIMING_BENCHES")
	slices.Sort(named)
	if !slices.Equal(named, gated) {
		t.Errorf("Makefile TIMING_BENCHES:\n  %v\ntests that call timingbench.Require:\n  %v", named, gated)
	}
	listed := makefileList(t, "TIMING_PKGS")
	slices.Sort(listed)
	if !slices.Equal(listed, pkgs) {
		t.Errorf("Makefile TIMING_PKGS %v, the timing benches are in %v", listed, pkgs)
	}
}

func callsTimingGate(body *ast.BlockStmt) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "Require" {
			if x, ok := sel.X.(*ast.Ident); ok && x.Name == "timingbench" {
				found = true
			}
		}
		return !found
	})
	return found
}

// makefileList is the words of a Makefile variable, across its continuation
// lines.
func makefileList(t *testing.T, name string) []string {
	t.Helper()
	b, err := os.ReadFile("../Makefile")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.ReplaceAll(string(b), "\\\n", " ")
	m := regexp.MustCompile(`(?m)^` + name + `\s*:?=(.*)$`).FindStringSubmatch(joined)
	if m == nil {
		t.Fatalf("Makefile has no %s", name)
	}
	return strings.Fields(m[1])
}

// The timing workflow runs on a clock or by hand, never on a change, so it
// cannot block a merge and no pull request's code reaches its runner. The PR
// gate never turns the benches on.
func TestTimingBenchesStayOutOfThePRGate(t *testing.T) {
	b, err := os.ReadFile("../.github/workflows/timing-bench.yml")
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		On   map[string]any `yaml:"on"`
		Jobs map[string]struct {
			Permissions map[string]string `yaml:"permissions"`
			Steps       []struct {
				Run string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(b, &wf); err != nil {
		t.Fatal(err)
	}
	var on []string
	for k := range wf.On {
		on = append(on, k)
	}
	slices.Sort(on)
	if want := []string{"schedule", "workflow_dispatch"}; !slices.Equal(on, want) {
		t.Errorf("timing-bench.yml runs on %v, want %v", on, want)
	}
	runs := func(job, want string) bool {
		return slices.ContainsFunc(wf.Jobs[job].Steps, func(s struct {
			Run string `yaml:"run"`
		}) bool {
			return strings.Contains(s.Run, want)
		})
	}
	if !runs("bench", "make test-timing") {
		t.Error("the bench job does not run make test-timing")
	}
	if !runs("report", "timing-bench-report.sh issue") {
		t.Error("the report job does not file the failure")
	}
	if wf.Jobs["bench"].Permissions["issues"] != "" {
		t.Error("the bench job, which may run on a self-hosted runner, holds a token that can write issues")
	}

	gate, err := os.ReadFile("../.github/workflows/test.yml")
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{"OMNIGLASS_TIMING_BENCH", "test-timing"} {
		if strings.Contains(string(gate), banned) {
			t.Errorf("test.yml mentions %s: the PR gate must not run the timing benches", banned)
		}
	}
}

// The summary lists each bench's result, and names a failed run's failures.
func TestTimingBenchSummary(t *testing.T) {
	log := filepath.Join(t.TempDir(), "bench.log")
	if err := os.WriteFile(log, []byte("=== RUN   TestA\n    a_test.go:1: p99 12 ms\n--- PASS: TestA (1.00s)\n=== RUN   TestB\n--- FAIL: TestB (2.00s)\nFAIL\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("bash", "timing-bench-report.sh", "summary", log).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for _, want := range []string{"--- PASS: TestA (1.00s)", "--- FAIL: TestB (2.00s)", "p99 12 ms", "<details>"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("summary lacks %q:\n%s", want, out)
		}
	}
	out, err = exec.Command("bash", "timing-bench-report.sh", "summary", log+".missing").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "no log") {
		t.Errorf("a run with no log: %v, %s", err, out)
	}
}

// A failed night opens one issue, and later failures comment on it while it
// is open.
func TestTimingBenchFailureOpensOneIssue(t *testing.T) {
	const title = "ci: nightly timing benches failed"
	cases := []struct {
		name, open, want, not string
	}{
		{"none open", `[]`, "issue create", "issue comment"},
		{"only a look-alike open", `[{"number":7,"title":"ci: nightly timing benches failed twice"}]`, "issue create", "issue comment"},
		{"one open", `[{"number":41,"title":"` + title + `"}]`, "issue comment 41", "issue create"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			calls := filepath.Join(dir, "calls")
			// The fake answers a list with the case's issues and records
			// every call.
			fake := "#!/usr/bin/env bash\necho \"$*\" >> " + calls + "\ncase \"$2\" in list) echo '" + c.open + "';; esac\n"
			if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(fake), 0o755); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("bash", "timing-bench-report.sh", "issue", "https://example.invalid/run/1", "abc1234", "failure")
			cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			b, err := os.ReadFile(calls)
			if err != nil {
				t.Fatal(err)
			}
			got := string(b)
			if !strings.Contains(got, c.want) || strings.Contains(got, c.not) {
				t.Errorf("gh calls:\n%s\nwant %q and no %q", got, c.want, c.not)
			}
			if !strings.Contains(got, "https://example.invalid/run/1") {
				t.Errorf("the report does not link the run:\n%s", got)
			}
		})
	}
}
