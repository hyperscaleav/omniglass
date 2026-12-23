package scripts

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// A Go test or lint that reads a file under web/ must run when that file
// changes (#3967). ci-changes.sh files web/ as web only, so a change to a file
// the Go side reads skipped the Go jobs on the pull request and failed only in
// the merge queue, which runs everything. This finds every path under web/ that
// the Go source names, so a new reader cannot be added without the script
// learning about it.

// webPath finds a path under web/ inside a string: a bare "web/...", a
// "../../web/..." or one in the middle of a shell command.
var webPath = regexp.MustCompile(`(?:\.\./)*web/[A-Za-z0-9_.*/-]*[A-Za-z0-9_*]`)

// notRead are the web/ paths Go source names without reading them from the
// tree, each with why. A name the repo does not hold is skipped without being
// listed (a test's made-up fixture file).
var notRead = map[string]string{
	"web/node_modules/": "installed packages, not tracked; a docs lint test names the folder to skip it",
	"web/e2e/stories/":  "recordings are gitignored, and the tests that name them build their own temporary repo",
}

// fixtureSources are the Go files whose web/ paths are made-up input, not
// reads: a fake diff for the review scripts, a fake file list for the docs
// shots filter, and this test's own examples.
var fixtureSources = map[string]bool{
	"scripts/agent_review_test.go":         true,
	"scripts/agent_review_large_test.go":   true,
	"scripts/docs_shots_paths_test.go":     true,
	"scripts/ci_changes_test.go":           true,
	"scripts/docs_shots_guard_test.go":     true,
	"scripts/ci_changes_web_reads_test.go": true,
}

// webReads returns every path under web/ that a string in the repo's Go source
// names and the repo holds: a literal, or the literals of one filepath.Join
// call. A directory stands for a file inside it, and a glob for one file it
// matches.
func webReads(t *testing.T) map[string]string {
	t.Helper()
	root := ".."
	reads := map[string]string{}
	var note func(p, from string)
	note = func(p, from string) {
		p = path.Clean(filepath.ToSlash(p))
		for strings.HasPrefix(p, "../") {
			p = strings.TrimPrefix(p, "../")
		}
		if !strings.HasPrefix(p, "web/") {
			return
		}
		for prefix := range notRead {
			if strings.HasPrefix(p+"/", prefix) {
				return
			}
		}
		if strings.Contains(p, "*") {
			matches, _ := filepath.Glob(filepath.Join(root, p))
			if len(matches) == 0 {
				return
			}
			for _, m := range matches {
				note(strings.TrimPrefix(filepath.ToSlash(m), root+"/"), from)
			}
			return
		}
		st, err := os.Stat(filepath.Join(root, p))
		if err != nil {
			return
		}
		if st.IsDir() {
			// A folder a test runs scripts in: its node scripts stand for it.
			if m, _ := filepath.Glob(filepath.Join(root, p, "*.mjs")); len(m) > 0 {
				sort.Strings(m)
				p = strings.TrimPrefix(filepath.ToSlash(m[0]), root+"/")
			} else {
				p += "/x"
			}
		}
		if _, ok := reads[p]; !ok {
			reads[p] = from
		}
	}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", ".git", ".claude", "worktrees", "dist":
				return fs.SkipDir
			}
			// The console's own tree is not Go source.
			if filepath.ToSlash(p) == "../web" {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), p, nil, 0)
		if err != nil {
			return err
		}
		from := strings.TrimPrefix(filepath.ToSlash(p), "../")
		if fixtureSources[from] {
			return nil
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.BasicLit:
				if n.Kind == token.STRING {
					if s, err := strconv.Unquote(n.Value); err == nil {
						for _, at := range webPath.FindAllStringIndex(s, -1) {
							// "/web/..." is a URL of the console, not a file.
							if at[0] > 0 && s[at[0]-1] == '/' && !strings.HasPrefix(s[at[0]:], "../") {
								continue
							}
							note(s[at[0]:at[1]], from)
						}
					}
				}
			case *ast.CallExpr:
				sel, ok := n.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "Join" {
					return true
				}
				var parts []string
				for _, a := range n.Args {
					lit, ok := a.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						return true
					}
					s, err := strconv.Unquote(lit.Value)
					if err != nil {
						return true
					}
					parts = append(parts, s)
				}
				note(path.Join(parts...), from)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return reads
}

// Every file under web/ that Go source reads runs the Go jobs when it changes.
func TestCIChangesCoversWhatGoReadsUnderWeb(t *testing.T) {
	reads := webReads(t)
	if len(reads) < 20 {
		t.Fatalf("found only %d web paths read by Go source; the search is broken: %v", len(reads), reads)
	}
	var missing []string
	for p, from := range reads {
		if got := runChanges(t, "pull_request", "", false, p); got["go"] != "true" {
			missing = append(missing, p+" (named in "+from+")")
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("a change to these files under web/ would skip the Go jobs, though Go source reads them; add each to the web-and-go case in scripts/ci-changes.sh:\n  %s", strings.Join(missing, "\n  "))
	}
}

// A walkthrough script is read by the docs lint, so its change runs the Go
// jobs as well as the web ones (#3967, seen on #3955).
func TestCIChangesWalkthroughScriptRunsGoAndWeb(t *testing.T) {
	got := runChanges(t, "pull_request", "", false, "web/e2e/walkthroughs/find-and-fix-a-location.yaml")
	for _, k := range []string{"go", "web", "gen", "image"} {
		if got[k] != "true" {
			t.Errorf("a walkthrough script: %s = %s, want true (the docs lint is a Go test)", k, got[k])
		}
	}
}
