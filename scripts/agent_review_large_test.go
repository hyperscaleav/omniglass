package scripts

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A PR too large for one prompt is still reviewed (#3134): generated and
// media files are left out of the reviewed text and listed by name, the
// remaining diff is sized against a token budget, and one over it is split by
// area into parts the one-shot reviewer takes one by one. These drive the
// scripts the workflow calls, with fixtures, since the workflow itself only
// runs in CI.

// reviewIn runs agent-review.sh in dir (the checkout of a PR head).
func reviewIn(t *testing.T, dir, stdin string, args ...string) (string, int) {
	t.Helper()
	requireTools(t)
	script, _ := filepath.Abs("agent-review.sh")
	cmd := exec.Command("bash", append([]string{script}, args...)...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(stdin)
	var out, errb strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	code := 0
	if exit, ok := err.(*exec.ExitError); ok {
		code = exit.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	if code != 0 {
		t.Logf("stderr: %s", errb.String())
	}
	return strings.TrimSpace(out.String()), code
}

type leftOut struct {
	Generated []string `json:"generated"`
	Partial   []string `json:"partial"`
}

func readJSON(t *testing.T, path string, into any) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, into); err != nil {
		t.Fatalf("%s: %v: %s", path, err, b)
	}
}

func TestAgentReviewShrinkLeavesOutGeneratedAndMedia(t *testing.T) {
	dir, diff, _ := prRepo(t, map[string]string{
		".gitattributes":                "api/openapi.json linguist-generated=true\nweb/src/api/*.gen.ts linguist-generated=true\n",
		"api/openapi.json":              "{\"openapi\":\"3.1.0\"}\n",
		"web/src/api/client.gen.ts":     "export const a = 1\n",
		"web/src/api/client.ts":         "export const b = 2\n",
		"docs/public/walk/step-1.svg":   "<svg></svg>\n",
		".github/screenshots/9/shot.md": "a caption\n",
		"docs/src/generated/x.json":     "{}\n",
		"web/pnpm-lock.yaml":            "lockfileVersion: 9\n",
		"internal/x.go":                 "package x\n\nconst NewRetryLimit = 5\n",
	})
	tmp := t.TempDir()
	out, left := filepath.Join(tmp, "shrunk.diff"), filepath.Join(tmp, "left.json")
	if said, code := reviewIn(t, dir, "", "shrink", diff, out, left); code != 0 {
		t.Fatalf("shrink exit %d: %s", code, said)
	}
	kept, _ := os.ReadFile(out)
	for _, want := range []string{"internal/x.go", "web/src/api/client.ts", ".gitattributes"} {
		if !strings.Contains(string(kept), "diff --git a/"+want+" b/"+want) {
			t.Errorf("shrunk diff lost %s:\n%s", want, kept)
		}
	}
	for _, gone := range []string{"api/openapi.json", "web/src/api/client.gen.ts", "docs/public/walk/step-1.svg", "docs/src/generated/x.json", "web/pnpm-lock.yaml", ".github/screenshots/9/shot.md"} {
		if strings.Contains(string(kept), "diff --git a/"+gone+" ") {
			t.Errorf("shrunk diff still has %s", gone)
		}
	}
	var l leftOut
	readJSON(t, left, &l)
	want := ".github/screenshots/9/shot.md,api/openapi.json,docs/public/walk/step-1.svg,docs/src/generated/x.json,web/pnpm-lock.yaml,web/src/api/client.gen.ts"
	if strings.Join(l.Generated, ",") != want {
		t.Fatalf("left out = %v, want %s", l.Generated, want)
	}
}

func TestAgentReviewShrinkBinaryAndEmptyDiff(t *testing.T) {
	dir, _, _ := prRepo(t, map[string]string{"internal/x.go": "package x\n"})
	tmp := t.TempDir()
	in := filepath.Join(tmp, "in.diff")
	os.WriteFile(in, []byte("diff --git a/.github/screenshots/1/a.png b/.github/screenshots/1/a.png\nnew file mode 100644\nBinary files /dev/null and b/.github/screenshots/1/a.png differ\n"), 0o644)
	out, left := filepath.Join(tmp, "out.diff"), filepath.Join(tmp, "left.json")
	if said, code := reviewIn(t, dir, "", "shrink", in, out, left); code != 0 {
		t.Fatalf("exit %d: %s", code, said)
	}
	if b, _ := os.ReadFile(out); len(b) != 0 {
		t.Fatalf("a lone image should leave an empty diff: %s", b)
	}
	var l leftOut
	readJSON(t, left, &l)
	if len(l.Generated) != 1 || l.Generated[0] != ".github/screenshots/1/a.png" {
		t.Fatalf("left out = %+v", l)
	}
	// An empty diff shrinks to an empty diff.
	os.WriteFile(in, nil, 0o644)
	if _, code := reviewIn(t, dir, "", "shrink", in, out, left); code != 0 {
		t.Fatalf("empty diff: exit %d", code)
	}
}

// bigPR builds a PR of n Go files per area, each about size bytes, under three
// areas, and returns the checkout and its diff.
func bigPR(t *testing.T, perArea, size int) (string, string) {
	t.Helper()
	files := map[string]string{}
	line := strings.Repeat("x", 78) + "\n"
	body := "package x\n\n" + strings.Repeat("// "+line, size/80)
	for _, area := range []string{"internal/api", "internal/store", "web/src/pages"} {
		for i := 0; i < perArea; i++ {
			files[fmt.Sprintf("%s/f%02d.go", area, i)] = body
		}
	}
	dir, diff, _ := prRepo(t, files)
	return dir, diff
}

func TestAgentReviewBudgetCountsThePromptsFixedPart(t *testing.T) {
	dir, _ := bigPR(t, 1, 100)
	out, code := reviewIn(t, dir, "", "budget")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	var def, small int
	fmt.Sscan(out, &def)
	out, _ = reviewIn(t, dir, "", "budget", "300000")
	fmt.Sscan(out, &small)
	// 600k tokens at 3 bytes each is 1.8M bytes, less the skill and catalog,
	// the changed-files allowance and the issue.
	if def < 1_000_000 || def > 1_800_000 {
		t.Fatalf("default budget = %d bytes", def)
	}
	if small >= def || small < 100_000 {
		t.Fatalf("a smaller token budget must give a smaller diff budget, not below the floor: %d vs %d", small, def)
	}
	if _, code := reviewIn(t, dir, "", "budget", "lots"); code != 2 {
		t.Fatalf("bad tokens: exit %d, want 2", code)
	}
}

// The acceptance case: a diff over the one-shot budget is split, not sent whole.
func TestAgentReviewSplitRoutesAnOversizedDiffToParts(t *testing.T) {
	// 3 areas x 12 files x 100 KB: 3.6 MB, past the default budget.
	dir, diff := bigPR(t, 12, 100_000)
	tmp := t.TempDir()
	shrunk, left := filepath.Join(tmp, "s.diff"), filepath.Join(tmp, "left.json")
	if said, code := reviewIn(t, dir, "", "shrink", diff, shrunk, left); code != 0 {
		t.Fatalf("shrink: %d %s", code, said)
	}
	limit, _ := reviewIn(t, dir, "", "budget")
	st, _ := os.Stat(shrunk)
	if int(st.Size()) <= atoi(t, limit) {
		t.Fatalf("fixture is %d bytes, not over the %s budget", st.Size(), limit)
	}
	open := filepath.Join(tmp, "open.json")
	os.WriteFile(open, []byte(`[{"comment_id":1,"path":"web/src/pages/f03.go","line":4,"rule":"r","severity":"blocking"},{"comment_id":2,"path":"gone/elsewhere.go","line":1,"rule":"r","severity":"blocking"}]`), 0o644)
	parts := filepath.Join(tmp, "parts")
	out, code := reviewIn(t, dir, "", "split", shrunk, open, left, parts, limit)
	if code != 0 {
		t.Fatalf("split exit %d: %s", code, out)
	}
	var lenses []lens
	if err := json.Unmarshal([]byte(out), &lenses); err != nil || len(lenses) < 2 {
		t.Fatalf("an oversized diff must route to several parts, got %s (%v)", out, err)
	}
	seen := map[string]int{}
	area := map[string]map[string]bool{}
	for i, l := range lenses {
		if l.Name != fmt.Sprintf("oneshot-%d", i+1) {
			t.Fatalf("part %d is named %q", i+1, l.Name)
		}
		b, err := os.ReadFile(filepath.Join(parts, l.Name+".diff"))
		if err != nil {
			t.Fatal(err)
		}
		if len(b) > atoi(t, limit) {
			t.Errorf("%s is %d bytes, over the %s limit", l.Name, len(b), limit)
		}
		var paths []string
		readJSON(t, filepath.Join(parts, l.Name+".paths.json"), &paths)
		for _, p := range paths {
			seen[p]++
			if area[p[:strings.LastIndex(p, "/")]] == nil {
				area[p[:strings.LastIndex(p, "/")]] = map[string]bool{}
			}
			area[p[:strings.LastIndex(p, "/")]][l.Name] = true
			if !strings.Contains(string(b), "diff --git a/"+p+" b/"+p) {
				t.Errorf("%s lists %s but its diff lacks it", l.Name, p)
			}
		}
	}
	if len(seen) != 36 {
		t.Fatalf("%d files across the parts, want 36", len(seen))
	}
	for p, n := range seen {
		if n != 1 {
			t.Errorf("%s is in %d parts", p, n)
		}
	}
	// A part is by area: a 1.2 MB area does not scatter across every part.
	for a, ps := range area {
		if len(ps) > 2 {
			t.Errorf("area %s is in %d parts", a, len(ps))
		}
	}
	// Each open thread goes to the part holding its file; one whose file is in
	// no part goes to the first.
	holds := func(name string, comment int) bool {
		var th []struct {
			CommentID int `json:"comment_id"`
		}
		readJSON(t, filepath.Join(parts, name+".open.json"), &th)
		for _, x := range th {
			if x.CommentID == comment {
				return true
			}
		}
		return false
	}
	var owner string
	for _, l := range lenses {
		var paths []string
		readJSON(t, filepath.Join(parts, l.Name+".paths.json"), &paths)
		for _, p := range paths {
			if p == "web/src/pages/f03.go" {
				owner = l.Name
			}
		}
	}
	for _, l := range lenses {
		if holds(l.Name, 1) != (l.Name == owner) {
			t.Errorf("thread 1 on %s: %s holds it = %v", owner, l.Name, holds(l.Name, 1))
		}
		if holds(l.Name, 2) != (l.Name == "oneshot-1") {
			t.Errorf("an orphan thread belongs to the first part only; %s holds it = %v", l.Name, holds(l.Name, 2))
		}
	}
}

// The point of the split: each part's whole prompt (the fixed part and the PR
// part the context subcommand lays out) stays under the token budget, where the
// whole diff in one prompt would not.
func TestAgentReviewEachPartsPromptFitsTheBudget(t *testing.T) {
	dir, diff := bigPR(t, 12, 100_000)
	tmp := t.TempDir()
	shrunk, left := filepath.Join(tmp, "s.diff"), filepath.Join(tmp, "left.json")
	reviewIn(t, dir, "", "shrink", diff, shrunk, left)
	limit, _ := reviewIn(t, dir, "", "budget")
	parts := filepath.Join(tmp, "parts")
	out, code := reviewIn(t, dir, "", "split", shrunk, "", left, parts, limit)
	if code != 0 {
		t.Fatalf("split exit %d: %s", code, out)
	}
	var lenses []lens
	json.Unmarshal([]byte(out), &lenses)
	if len(lenses) < 2 {
		t.Fatalf("fixture did not split: %s", out)
	}
	const maxBytes = 600_000 * 3
	_, wholePR := buildContext(t, dir, shrunk)
	whole := len(wholePR)
	if whole <= maxBytes {
		t.Fatalf("fixture's whole prompt is %d bytes, not over the %d budget; the split proves nothing", whole, maxBytes)
	}
	for _, l := range lenses {
		static, pr := buildContext(t, dir, filepath.Join(parts, l.Name+".diff"), filepath.Join(parts, l.Name+".open.json"))
		if n := len(static) + len(pr); n > maxBytes {
			t.Errorf("%s: prompt is %d bytes, over the %d budget", l.Name, n, maxBytes)
		}
	}
}

func TestAgentReviewSplitKeepsASmallDiffWhole(t *testing.T) {
	dir, diff := bigPR(t, 2, 2000)
	tmp := t.TempDir()
	left := filepath.Join(tmp, "left.json")
	os.WriteFile(left, []byte(`{"generated":["a.gen.ts"],"partial":[]}`), 0o644)
	parts := filepath.Join(tmp, "parts")
	limit, _ := reviewIn(t, dir, "", "budget")
	out, code := reviewIn(t, dir, "", "split", diff, "", left, parts, limit)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	if out != `[{"name":"oneshot","task":""}]` {
		t.Fatalf("a small diff is one part named oneshot, got %s", out)
	}
	whole, _ := os.ReadFile(diff)
	part, _ := os.ReadFile(filepath.Join(parts, "oneshot.diff"))
	if string(whole) != string(part) {
		t.Fatalf("the one part is not the whole diff")
	}
	var l leftOut
	readJSON(t, left, &l)
	if len(l.Partial) != 0 || len(l.Generated) != 1 {
		t.Fatalf("left-out file changed: %+v", l)
	}
	// No diff at all: still one part, so the review says it saw nothing.
	empty := filepath.Join(tmp, "empty.diff")
	os.WriteFile(empty, nil, 0o644)
	out, _ = reviewIn(t, dir, "", "split", empty, "", left, filepath.Join(tmp, "p2"), limit)
	if out != `[{"name":"oneshot","task":""}]` {
		t.Fatalf("empty diff: %s", out)
	}
}

func TestAgentReviewSplitCutsAFileLargerThanAPartAndSaysSo(t *testing.T) {
	dir, diff := bigPR(t, 1, 5000)
	tmp := t.TempDir()
	// One file of 300 KB against a 100 KB part.
	huge := "package x\n" + strings.Repeat("// "+strings.Repeat("y", 77)+"\n", 3750)
	os.WriteFile(filepath.Join(dir, "internal/huge.go"), []byte(huge), 0o644)
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "huge")
	d := git(t, dir, "diff", "main...HEAD")
	all := filepath.Join(tmp, "all.diff")
	os.WriteFile(all, []byte(d+"\n"), 0o644)
	_ = diff
	left := filepath.Join(tmp, "left.json")
	os.WriteFile(left, []byte(`{"generated":[],"partial":[]}`), 0o644)
	parts := filepath.Join(tmp, "parts")
	out, code := reviewIn(t, dir, "", "split", all, "", left, parts, "100000")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	var l leftOut
	readJSON(t, left, &l)
	if len(l.Partial) != 1 || l.Partial[0] != "internal/huge.go" {
		t.Fatalf("partial = %v", l.Partial)
	}
	var lenses []lens
	json.Unmarshal([]byte(out), &lenses)
	for _, x := range lenses {
		b, _ := os.ReadFile(filepath.Join(parts, x.Name+".diff"))
		if len(b) > 100_000+200 {
			t.Errorf("%s is %d bytes", x.Name, len(b))
		}
		if strings.Contains(string(b), "diff --git a/internal/huge.go") && !strings.Contains(string(b), "is cut here") {
			t.Errorf("the cut file does not say it was cut")
		}
	}
}

func TestAgentReviewUnreviewedNamesWhatWasNotReviewed(t *testing.T) {
	tmp := t.TempDir()
	os.WriteFile(filepath.Join(tmp, "oneshot-2.paths.json"), []byte(`["internal/b.go","web/src/c.tsx"]`), 0o644)
	out, code := agentReview(t, "", "unreviewed", tmp, "oneshot-2", "Prompt is too long\nsecond line")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	var got struct {
		Name       string   `json:"name"`
		Summary    string   `json:"summary"`
		Findings   []any    `json:"findings"`
		Unreviewed []string `json:"unreviewed"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got.Name != "oneshot-2" || len(got.Findings) != 0 || strings.Join(got.Unreviewed, ",") != "internal/b.go,web/src/c.tsx" ||
		!strings.Contains(got.Summary, "Prompt is too long second line") || strings.Contains(got.Summary, "\n") {
		t.Fatalf("unreviewed = %s", out)
	}
	if _, code := agentReview(t, "", "unreviewed", tmp, "../x", "r"); code != 2 {
		t.Fatalf("a name that is not a part's: exit %d, want 2", code)
	}
}

func TestAgentReviewOneshotResultTakesThePartsName(t *testing.T) {
	out, code := agentReview(t, `{"oneshot":{"summary":"s","findings":[],"rechecks":[]},"verify":null}`, "oneshot-result", "oneshot-3")
	if code != 0 || !strings.Contains(out, `"name":"oneshot-3"`) {
		t.Fatalf("exit %d: %s", code, out)
	}
	if _, code := agentReview(t, `{"oneshot":{}}`, "oneshot-result", "evil name"); code != 2 {
		t.Fatalf("bad part name: exit %d, want 2", code)
	}
}

// A part of a split review rechecks its threads like the one-shot reviewer.
func TestAgentReviewAPartsRecheckCounts(t *testing.T) {
	r := reviewOf(t, `{"head_sha":"h","expected":["oneshot-1","oneshot-2"],
		"open_threads":[{"comment_id":11,"path":"x.go","line":5,"rule":"mocked-sut","severity":"blocking","title":"Mocks the store"}],
		"lenses":[{"name":"oneshot-1","findings":[],"rechecks":[]},
			{"name":"oneshot-2","findings":[],"rechecks":[{"comment_id":11,"status":"fixed","note":"n"}]}]}`)
	if r.Event != "COMMENT" || !strings.HasPrefix(r.Body, "✅ Ship") {
		t.Fatalf("%s %q: a part's recheck was ignored", r.Event, r.Body)
	}
}

func TestAgentReviewPostsWhatWasNotReviewedAndStaysRed(t *testing.T) {
	facts := `{"head_sha":"abcdef1234567","expected":["oneshot-1","oneshot-2"],
		"left_out":{"generated":["api/openapi.json","web/src/api/client.gen.ts"],"partial":["internal/huge.go"]},
		"lenses":[{"name":"oneshot-1","summary":"swept part 1","findings":[]},
			{"name":"oneshot-2","summary":"NOT REVIEWED: Prompt is too long","findings":[],"unreviewed":["internal/b.go","web/src/c.tsx"]}]}`
	r := reviewOf(t, facts)
	if r.Event != "COMMENT" {
		t.Fatalf("an unreviewed part is not a blocking finding on code: event %s", r.Event)
	}
	for _, want := range []string{"not fully reviewed", "`internal/b.go`", "`web/src/c.tsx`", "`api/openapi.json`", "`web/src/api/client.gen.ts`", "`internal/huge.go`", "❌ oneshot-2"} {
		if !strings.Contains(r.Body, want) {
			t.Errorf("body lacks %q:\n%s", want, r.Body)
		}
	}
	if strings.Contains(r.Body, "✅ Ship") {
		t.Fatalf("a review that left files out says ship:\n%s", r.Body)
	}
	// The check reads the body's opening: it must be red, never ship.
	rv := mustJSON(t, map[string]any{"user": "hyperscale-agent[bot]", "state": "COMMENTED", "commit_id": "h2", "body": r.Body})
	if got, _ := agentTrust(t, "verdict", verdictFacts(rv)); !strings.HasPrefix(got, "block") {
		t.Fatalf("verdict on a partly unreviewed PR = %q, want block", got)
	}
	// The next push is reviewed whole: incremental-base refuses this review as an anchor.
	anchor, _ := agentReview(t, mustJSON(t, map[string]any{"reviewer_bot": "app[bot]", "reviews": []map[string]any{{"user": "app[bot]", "commit_id": strings.Repeat("a", 40), "body": r.Body}}}), "incremental-base")
	if anchor != "" {
		t.Fatalf("a partial review anchored a re-review: %q", anchor)
	}
	// Left-out files alone, with everything reviewed, still ship and are named.
	ok := reviewOf(t, `{"head_sha":"abcdef1234567","expected":["oneshot"],"left_out":{"generated":["api/openapi.json"],"partial":[]},
		"lenses":[{"name":"oneshot","summary":"s","findings":[]}]}`)
	if !strings.HasPrefix(ok.Body, "✅ Ship") || !strings.Contains(ok.Body, "`api/openapi.json`") {
		t.Fatalf("generated files left out of a clean review:\n%s", ok.Body)
	}
	// A long list is capped, so the body stays under GitHub's limit.
	var many []string
	for i := 0; i < 900; i++ {
		many = append(many, fmt.Sprintf("docs/public/shots/%04d.png", i))
	}
	big := reviewOf(t, mustJSON(t, map[string]any{"head_sha": "h", "expected": []string{"oneshot"}, "left_out": map[string]any{"generated": many, "partial": []string{}},
		"lenses": []map[string]any{{"name": "oneshot", "findings": []any{}}}}))
	if len(big.Body) > 60000 || !strings.Contains(big.Body, "and 700 more") {
		t.Fatalf("body is %d chars; capped list missing", len(big.Body))
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func atoi(t *testing.T, s string) int {
	t.Helper()
	var n int
	if _, err := fmt.Sscan(s, &n); err != nil {
		t.Fatalf("%q is not a number", s)
	}
	return n
}

// A PR of thousands of files (the #3061 rollup was 386, a squash of a quarter
// is more) must not overflow the command line the script builds its lists on.
func TestAgentReviewSplitSurvivesThousandsOfFiles(t *testing.T) {
	dir, _, _ := prRepo(t, map[string]string{"internal/x.go": "package x\n"})
	var b strings.Builder
	for i := 0; i < 5000; i++ {
		p := fmt.Sprintf("internal/area%02d/a-rather-long-file-name-for-the-fixture-%05d.go", i%7, i)
		fmt.Fprintf(&b, "diff --git a/%s b/%s\nnew file mode 100644\n--- /dev/null\n+++ b/%s\n@@ -0,0 +1,2 @@\n+package x\n+var V%d = %d\n", p, p, p, i, i)
	}
	tmp := t.TempDir()
	diff := filepath.Join(tmp, "big.diff")
	os.WriteFile(diff, []byte(b.String()), 0o644)
	t.Setenv("AGENT_REVIEW_MAX_PARTS", "1000")
	open := filepath.Join(tmp, "open.json")
	os.WriteFile(open, []byte(`[{"comment_id":9,"path":"internal/area01/a-rather-long-file-name-for-the-fixture-00001.go","line":1}]`), 0o644)
	left := filepath.Join(tmp, "left.json")
	out, code := reviewIn(t, dir, "", "split", diff, open, left, filepath.Join(tmp, "parts"), "200000")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	var lenses []lens
	json.Unmarshal([]byte(out), &lenses)
	if len(lenses) < 2 {
		t.Fatalf("expected several parts, got %d", len(lenses))
	}
	total := 0
	for _, l := range lenses {
		var paths []string
		readJSON(t, filepath.Join(tmp, "parts", l.Name+".paths.json"), &paths)
		total += len(paths)
	}
	if total != 5000 {
		t.Fatalf("%d files across the parts, want 5000", total)
	}
}

// A PR must not hide its own files from the review by marking them generated:
// with a base ref, only the base's .gitattributes counts.
func TestAgentReviewShrinkTrustsTheBasesAttributesNotThePRs(t *testing.T) {
	dir, diff, _ := prRepo(t, map[string]string{
		".gitattributes": "internal/x.go linguist-generated=true\n",
		"internal/x.go":  "package x\n\nconst Sneaky = 1\n",
	})
	tmp := t.TempDir()
	out, left := filepath.Join(tmp, "o.diff"), filepath.Join(tmp, "l.json")
	if said, code := reviewIn(t, dir, "", "shrink", diff, out, left, "main"); code != 0 {
		t.Fatalf("exit %d: %s", code, said)
	}
	if b, _ := os.ReadFile(out); !strings.Contains(string(b), "diff --git a/internal/x.go ") {
		t.Fatalf("a PR hid its own file by marking it generated:\n%s", b)
	}
	// Without a ref (a checkout with no base), the working tree's attributes count.
	reviewIn(t, dir, "", "shrink", diff, out, left)
	if b, _ := os.ReadFile(out); strings.Contains(string(b), "diff --git a/internal/x.go ") {
		t.Fatalf("no ref: the file should be left out")
	}
}

// Paths and names are the PR's own, so they never hide code from the review.
func TestAgentReviewShrinkNeverHidesCodeByPathOrName(t *testing.T) {
	dir, diff, _ := prRepo(t, map[string]string{
		"docs/public/evil.sh":          "echo hi\n",
		"docs/src/generated/evil.go":   "package x\n",
		"internal/evil_gen.go":         "package x\n",
		"web/src/api/evil.gen.ts":      "export {}\n",
		"docs/public/pic.png.txt.svg":  "<svg/>\n",
		"docs/src/generated/data.json": "{}\n",
	})
	tmp := t.TempDir()
	out, left := filepath.Join(tmp, "o.diff"), filepath.Join(tmp, "l.json")
	reviewIn(t, dir, "", "shrink", diff, out, left, "main")
	b, _ := os.ReadFile(out)
	for _, kept := range []string{"docs/public/evil.sh", "docs/src/generated/evil.go", "internal/evil_gen.go", "web/src/api/evil.gen.ts"} {
		if !strings.Contains(string(b), "diff --git a/"+kept+" ") {
			t.Errorf("%s was hidden from the review", kept)
		}
	}
	var l leftOut
	readJSON(t, left, &l)
	if strings.Join(l.Generated, ",") != "docs/public/pic.png.txt.svg,docs/src/generated/data.json" {
		t.Fatalf("left out = %v", l.Generated)
	}
}

// A diff that needs more than 12 parts is reviewed in the first 12; the files
// of the rest are named as not reviewed, and the review is not a ship.
func TestAgentReviewSplitCapsThePartsAndNamesTheRest(t *testing.T) {
	dir, _, _ := prRepo(t, map[string]string{"internal/x.go": "package x\n"})
	var b strings.Builder
	for i := 0; i < 40; i++ {
		p := fmt.Sprintf("internal/area%02d/file.go", i)
		fmt.Fprintf(&b, "diff --git a/%s b/%s\nnew file mode 100644\n--- /dev/null\n+++ b/%s\n@@ -0,0 +1,1 @@\n+package x // %s\n", p, p, p, strings.Repeat("y", 900))
	}
	tmp := t.TempDir()
	diff, left, parts := filepath.Join(tmp, "d.diff"), filepath.Join(tmp, "l.json"), filepath.Join(tmp, "parts")
	os.WriteFile(diff, []byte(b.String()), 0o644)
	// One file to a part: 40 areas of about 1 kB against a 1,500 byte part.
	out, code := reviewIn(t, dir, "", "split", diff, "", left, parts, "1500")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	var lenses []lens
	json.Unmarshal([]byte(out), &lenses)
	if len(lenses) != 12 {
		t.Fatalf("%d parts, want the cap of 12", len(lenses))
	}
	var l struct {
		Unreviewed []string `json:"unreviewed"`
	}
	readJSON(t, left, &l)
	reviewed := 0
	for _, x := range lenses {
		var ps []string
		readJSON(t, filepath.Join(parts, x.Name+".paths.json"), &ps)
		reviewed += len(ps)
	}
	if reviewed != 12 || len(l.Unreviewed) != 28 {
		t.Fatalf("reviewed %d, unreviewed %d; want 12 and 28", reviewed, len(l.Unreviewed))
	}
	// The review names them, with a count, and opens with the blocking line.
	var names []string
	for _, x := range lenses {
		names = append(names, `{"name":"`+x.Name+`","findings":[]}`)
	}
	var exp []string
	for _, x := range lenses {
		exp = append(exp, `"`+x.Name+`"`)
	}
	lo, _ := os.ReadFile(left)
	r := reviewOf(t, `{"head_sha":"h","expected":[`+strings.Join(exp, ",")+`],"left_out":`+string(lo)+`,"lenses":[`+strings.Join(names, ",")+`]}`)
	if !strings.HasPrefix(r.Body, "agent-review: 1 blocking · not fully reviewed, 28 file(s) unread") ||
		!strings.Contains(r.Body, "Not reviewed (28 file(s))") || !strings.Contains(r.Body, "`"+l.Unreviewed[0]+"`") || r.Event != "COMMENT" {
		t.Fatalf("%s\n%s", r.Event, r.Body)
	}
}

// The reviewer is told which files the PR has but it was not shown (#3654),
// or it reports a generated file it cannot see as "not regenerated".
func TestAgentReviewerInputNamesTheFilesLeftOut(t *testing.T) {
	dir, diff, _ := prRepo(t, map[string]string{
		".gitattributes":   "api/openapi.json linguist-generated=true\n",
		"api/openapi.json": "{\"openapi\":\"3.1.0\"}\n{\"a\":1}\n",
		"internal/x.go":    "package x\n\nconst NewRetryLimit = 5\n",
	})
	tmp := t.TempDir()
	shrunk, left, parts := filepath.Join(tmp, "s.diff"), filepath.Join(tmp, "left.json"), filepath.Join(tmp, "parts")
	if said, code := reviewIn(t, dir, "", "shrink", diff, shrunk, left); code != 0 {
		t.Fatalf("shrink exit %d: %s", code, said)
	}
	limit, _ := reviewIn(t, dir, "", "budget")
	if said, code := reviewIn(t, dir, "", "split", shrunk, "", left, parts, limit); code != 0 {
		t.Fatalf("split exit %d: %s", code, said)
	}
	_, pr := buildContext(t, dir, filepath.Join(parts, "oneshot.diff"), filepath.Join(parts, "oneshot.open.json"))
	for _, want := range []string{"api/openapi.json (+2 -0)", "not shown", "not regenerated"} {
		if !strings.Contains(pr, want) {
			t.Errorf("the reviewer's input does not say %q:\n%s", want, pr)
		}
	}
	if strings.Contains(pr, `{"openapi"`) {
		t.Error("the left-out file's contents leaked into the reviewer's input")
	}
}

// The list is capped like the posted review's, so a PR that leaves out
// thousands of generated files cannot push a part past its budget.
func TestAgentReviewerLeftOutListIsCapped(t *testing.T) {
	dir, diff, _ := prRepo(t, map[string]string{"internal/x.go": "package x\n"})
	tmp := t.TempDir()
	shrunk, left, parts := filepath.Join(tmp, "s.diff"), filepath.Join(tmp, "left.json"), filepath.Join(tmp, "parts")
	if said, code := reviewIn(t, dir, "", "shrink", diff, shrunk, left); code != 0 {
		t.Fatalf("shrink exit %d: %s", code, said)
	}
	limit, _ := reviewIn(t, dir, "", "budget")
	if said, code := reviewIn(t, dir, "", "split", shrunk, "", left, parts, limit); code != 0 {
		t.Fatalf("split exit %d: %s", code, said)
	}
	var files []string
	for i := 0; i < 250; i++ {
		files = append(files, fmt.Sprintf(`{"path":"docs/src/generated/f%03d.json","added":1,"removed":0}`, i))
	}
	os.WriteFile(filepath.Join(parts, "oneshot.left-out.json"), []byte("["+strings.Join(files, ",")+"]"), 0o644)
	_, pr := buildContext(t, dir, filepath.Join(parts, "oneshot.diff"), filepath.Join(parts, "oneshot.open.json"))
	if !strings.Contains(pr, "f199.json") || strings.Contains(pr, "f200.json") || !strings.Contains(pr, "and 50 more") {
		t.Errorf("want the first 200 files and \"and 50 more\":\n%s", pr)
	}
}

// A re-review diff holds only what changed since the last review. A file the
// PR added in an earlier commit is not in it, so the reviewer must be told the
// PR has it, or it reports an import of that file as missing (#3383).
func TestAgentReviewerInputNamesFilesAddedEarlierInThePR(t *testing.T) {
	dir, _, _ := prRepo(t, map[string]string{
		".gitattributes":                     "docs/src/generated/eval-bench.json linguist-generated=true\n",
		"docs/src/generated/eval-bench.json": "{\"a\":1}\n",
		"docs/src/components/EvalBench.tsx":  "import bench from \"../generated/eval-bench.json\"\n",
	})
	last := git(t, dir, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(dir, "docs/src/components/EvalBench.tsx"), []byte("import bench from \"../generated/eval-bench.json\"\nexport const n = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "second push")
	delta := filepath.Join(t.TempDir(), "delta.diff")
	if said, code := reviewIn(t, dir, "", "delta", delta, "main", last); code != 0 {
		t.Fatalf("delta exit %d: %s", code, said)
	}
	_, pr := buildContextEnv(t, dir, []string{"AGENT_REVIEW_BASE_REF=main"}, delta, "", "", last)
	if !strings.Contains(pr, "docs/src/generated/eval-bench.json") || !strings.Contains(pr, "not regenerated") {
		t.Errorf("the reviewer is not told the PR adds the generated file:\n%s", pr)
	}
	if strings.Contains(pr, "docs/guide.md") {
		t.Errorf("a file the PR does not touch is listed as in the PR:\n%s", pr)
	}
	if strings.Contains(pr, `{"a":1}`) {
		t.Error("the generated file's contents leaked into the reviewer's input")
	}
}
