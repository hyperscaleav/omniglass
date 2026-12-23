package scripts

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// scripts/agent-test.sh (#3944) is what agent-test does with git, docker and
// gh. A repository stands in for GitHub's, and a fake gh answers from files.

func agentTest(t *testing.T, dir string, env []string, args ...string) (string, string, int) {
	t.Helper()
	script, err := filepath.Abs("agent-test.sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", append([]string{script}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=agent", "GIT_AUTHOR_EMAIL=a@example.com",
		"GIT_COMMITTER_NAME=agent", "GIT_COMMITTER_EMAIL=a@example.com")
	cmd.Env = append(cmd.Env, env...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	code := 0
	if err := cmd.Run(); err != nil {
		exit, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatal(err)
		}
		code = exit.ExitCode()
	}
	return strings.TrimSpace(out.String()), strings.TrimSpace(errb.String()), code
}

// fakeGh puts a gh on PATH that answers a GET from the file the path names
// (through the caller's own --jq) and logs every write with its body.
func fakeGh(t *testing.T, answers map[string]string) (env []string, writes func() []string) {
	t.Helper()
	requireGit(t)
	dir := t.TempDir()
	for path, body := range answers {
		writeFile(t, dir, "get/"+strings.NewReplacer("/", "_", "?", "_", "&", "_").Replace(path), body)
	}
	writeFile(t, dir, "gh", `#!/usr/bin/env bash
set -euo pipefail
d=$(dirname "$0"); shift
method=GET jq=. path="" input=""
while [ $# -gt 0 ]; do
  case "$1" in
  -X) method=$2; shift ;; --jq) jq=$2; shift ;; --input) input=$2; shift ;; --paginate | --silent) ;; *) path=$1 ;;
  esac
  shift
done
if [ "$method" = GET ]; then
  f="$d/get/$(tr '/?&' '___' <<<"$path")"
  [ -f "$f" ] || { echo "HTTP 404" >&2; exit 1; }
  jq -r "$jq" "$f"
else
  printf '%s %s %s\n' "$method" "$path" "$(cat ${input/#-/\/dev\/stdin} | jq -c .)" >>"$d/writes"
fi
`)
	if err := os.Chmod(filepath.Join(dir, "gh"), 0o755); err != nil {
		t.Fatal(err)
	}
	return []string{"PATH=" + dir + ":" + os.Getenv("PATH"), "REPO=o/r"}, func() []string {
		b, _ := os.ReadFile(filepath.Join(dir, "writes"))
		return slices.DeleteFunc(strings.Split(string(b), "\n"), func(l string) bool { return l == "" })
	}
}

func TestAgentTestGatherReadsThePRAsTextAndRunsNothing(t *testing.T) {
	requireGit(t)
	repo, out := t.TempDir(), t.TempDir()
	gitIn(t, repo, "init", "-q", "-b", "main")
	writeFile(t, repo, ".gitattributes", "api/gen.json linguist-generated\n")
	writeFile(t, repo, "web/src/pages/Tags.tsx", "import Table from \"../components/Table\";\n")
	writeFile(t, repo, "web/src/lib/routemanifest.ts", "routes\n")
	writeFile(t, repo, "api/gen.json", "1\n")
	commitAll(t, repo, "base")
	base := gitIn(t, repo, "rev-parse", "HEAD")
	gitIn(t, repo, "checkout", "-q", "-b", "pr")
	writeFile(t, repo, "web/src/pages/Tags.tsx", "import Table from \"../components/Table\";\nconst added = 1;\n")
	writeFile(t, repo, "api/gen.json", "a generated line\n")
	// A PR that asks git to run a program on its diff.
	writeFile(t, repo, ".gitattributes", "*.tsx diff=evil\n")
	commitAll(t, repo, "pr")
	head := gitIn(t, repo, "rev-parse", "HEAD")
	gitIn(t, repo, "checkout", "-q", "main")

	if _, errs, code := agentTest(t, repo, nil, "gather", out, head, base); code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(out, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if got := strings.Fields(read("files.txt")); !slices.Equal(got, []string{".gitattributes", "api/gen.json", "web/src/pages/Tags.tsx"}) {
		t.Errorf("files.txt is %v", got)
	}
	if d := read("diff.patch"); !strings.Contains(d, "+const added = 1;") || strings.Contains(d, "a generated line") {
		t.Errorf("the diff is\n%s", d)
	}
	if got := read("imports.txt"); !strings.HasPrefix(got, "web/src/pages/Tags.tsx:1:import Table") {
		t.Errorf("imports.txt is %q", got)
	}
	if read("routes.ts") != "routes\n" {
		t.Error("routes.ts is not the PR's manifest")
	}
	if _, _, code := agentTest(t, repo, nil, "gather", out, "--output=x", base); code != 64 {
		t.Errorf("a commit that is not one exits %d, want 64", code)
	}
}

func TestAgentTestEvidenceKeepsThePRsStory(t *testing.T) {
	requireGit(t)
	root := t.TempDir()
	remote, seed, ws := filepath.Join(root, "remote.git"), filepath.Join(root, "seed"), filepath.Join(root, "ws")
	gitIn(t, root, "init", "-q", "--bare", "-b", "main", remote)
	gitIn(t, root, "init", "-q", "-b", "main", seed)
	writeFile(t, seed, "scripts/x", "x\n")
	writeFile(t, seed, "docs/x", "x\n")
	commitAll(t, seed, "base")
	gitIn(t, seed, "remote", "add", "origin", remote)
	gitIn(t, seed, "push", "-q", "origin", "main")
	gitIn(t, seed, "checkout", "-q", "--orphan", "story")
	writeFile(t, seed, "story.mp4", "the story")
	gitIn(t, seed, "rm", "-q", "--cached", "-r", ".")
	gitIn(t, seed, "add", "story.mp4")
	gitIn(t, seed, "commit", "-q", "-m", "story")
	gitIn(t, seed, "push", "-q", "origin", "HEAD:refs/walkthroughs/pr-42")
	// As the post job has it: shallow, and only two folders checked out.
	gitIn(t, root, "clone", "-q", "--depth", "1", "--sparse", "file://"+remote, ws)
	gitIn(t, ws, "sparse-checkout", "set", "scripts")
	before := gitIn(t, ws, "rev-parse", "HEAD")

	store := func(pr, sha string) string {
		writeFile(t, ws, "work/"+sha+"/agent-test/"+sha+"/m1-step-01.png", "png "+sha)
		out, errs, code := agentTest(t, ws, nil, "evidence", pr, "work/"+sha)
		if code != 0 {
			t.Fatalf("exit %d: %s", code, errs)
		}
		if tip := gitIn(t, remote, "rev-parse", "refs/walkthroughs/pr-"+pr); out != tip {
			t.Fatalf("printed %q, the ref is %s", out, tip)
		}
		return gitIn(t, remote, "ls-tree", "-r", "--name-only", "refs/walkthroughs/pr-"+pr)
	}
	store("42", "aaa")
	if got, want := store("42", "bbb"), "agent-test/aaa/m1-step-01.png\nagent-test/bbb/m1-step-01.png\nstory.mp4"; got != want {
		t.Errorf("the ref holds\n%s\nwant\n%s", got, want)
	}
	if got := store("43", "ccc"); got != "agent-test/ccc/m1-step-01.png" {
		t.Errorf("a PR with no story holds %q", got)
	}
	if after := gitIn(t, ws, "rev-parse", "HEAD"); after != before {
		t.Error("evidence moved the checkout")
	}
	if got := gitIn(t, remote, "for-each-ref", "--format=%(refname)", "refs/heads"); got != "refs/heads/main" {
		t.Errorf("evidence pushed a branch: %s", got)
	}
}

func TestAgentTestPostsOneCommentAndUpdatesItsOwn(t *testing.T) {
	file := filepath.Join(t.TempDir(), "comment.md")
	if err := os.WriteFile(file, []byte("<!-- agent-test -->\nnew \"words\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	comments := func(list ...map[string]any) map[string]string {
		b, _ := json.Marshal(list)
		return map[string]string{"repos/o/r/issues/7/comments": string(b)}
	}
	by := func(id int, who, body string) map[string]any {
		return map[string]any{"id": id, "user": map[string]string{"login": who}, "body": body}
	}
	for _, c := range []struct {
		name    string
		answers map[string]string
		want    string
	}{
		{"none yet", comments(by(1, "fred", "hi")), "POST repos/o/r/issues/7/comments"},
		{"its own", comments(by(1, "fred", "hi"), by(5, "agent[bot]", "<!-- agent-test -->\nold")), "PATCH repos/o/r/issues/comments/5"},
		{"a person's copy of its marker", comments(by(2, "stranger", "<!-- agent-test -->\nold")), "POST repos/o/r/issues/7/comments"},
		{"the App's other comment", comments(by(3, "agent[bot]", "a fix\n<!-- agent-test -->")), "POST repos/o/r/issues/7/comments"},
	} {
		env, writes := fakeGh(t, c.answers)
		if _, errs, code := agentTest(t, t.TempDir(), env, "post", "7", "agent[bot]", file); code != 0 {
			t.Fatalf("%s: exit %d: %s", c.name, code, errs)
		}
		got := writes()
		if len(got) != 1 || got[0] != c.want+` {"body":"<!-- agent-test -->\nnew \"words\"\n"}` {
			t.Errorf("%s: wrote %q, want one %s", c.name, got, c.want)
		}
	}
}

func TestAgentTestOpensOneDraftAdvisoryAtATime(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.json")
	if err := os.WriteFile(file, []byte(`{"summary":"a problem in 7"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	const list = "repos/o/r/security-advisories?state=draft&per_page=100"
	for open, want := range map[string]int{`[]`: 1, `[{"summary":"a problem in 71"}]`: 1, `[{"summary":"a problem in 7"}]`: 0} {
		env, writes := fakeGh(t, map[string]string{list: open})
		if _, errs, code := agentTest(t, t.TempDir(), env, "advise", file); code != 0 {
			t.Fatalf("exit %d: %s", code, errs)
		}
		if got := writes(); len(got) != want {
			t.Errorf("with %s open it wrote %q", open, got)
		}
	}
}

// Without somewhere private for a security finding nothing is tried, so every
// answer but a clear yes is a no.
func TestAgentTestIsReadyOnlyWithAKeyAndAnAppThatMayWriteAdvisories(t *testing.T) {
	for _, c := range []struct{ name, key, perms, want string }{
		{"both", "PEM", `{"permissions":{"repository_advisories":"write"}}`, "yes"},
		{"no key", "", `{"permissions":{"repository_advisories":"write"}}`, "no"},
		{"read only", "PEM", `{"permissions":{"repository_advisories":"read"}}`, "no"},
		{"no permission", "PEM", `{"permissions":{}}`, "no"},
		{"no answer", "PEM", "", "no"},
	} {
		answers := map[string]string{}
		if c.perms != "" {
			answers["apps/agent"] = c.perms
		}
		env, _ := fakeGh(t, answers)
		out, errs, code := agentTest(t, t.TempDir(), append(env, "APP_SLUG=agent", "SEAL_PUBLIC_KEY="+c.key), "ready")
		if code != 0 || out != c.want {
			t.Errorf("%s: said %q (exit %d, %s), want %s", c.name, out, code, errs, c.want)
		}
	}
}

// A step that starts the sandbox refuses to run while a key is set, and what it
// does start is handed none of its settings (#3944).
func TestAgentTestStartsTheSandboxWithoutAKey(t *testing.T) {
	requireGit(t)
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	dir := t.TempDir()
	writeFile(t, dir, "facts.json", `{"started":99999999999999,"routes":[],"changed":[]}`)
	writeFile(t, dir, "in/head/omniglass", "not run here")
	// Stand-ins that say what they were handed: the default branch's omniglass,
	// and docker, which wraps the pull request's binary in an image.
	said := filepath.Join(dir, "said")
	for _, name := range []string{"omniglass", "docker"} {
		writeFile(t, dir, "bin/"+name, "#!/bin/sh\n{ echo ran "+name+"; env; } >>"+said+"\n")
		if err := os.Chmod(filepath.Join(dir, "bin", name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	run := func(env ...string) (string, error) {
		cmd := exec.Command("node", "../web/e2e/agenttest.mjs", "look")
		cmd.Env = append([]string{"PATH=" + filepath.Join(dir, "bin") + ":" + os.Getenv("PATH"), "HOME=" + dir, "OG_AGENT_TEST_DIR=" + dir, "OG_AGENT_TEST_OMNIGLASS=" + filepath.Join(dir, "bin/omniglass")}, env...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	for _, key := range []string{"CLAUDE_CODE_OAUTH_TOKEN", "GH_TOKEN", "GITHUB_TOKEN", "SEAL_PRIVATE_KEY"} {
		if out, err := run(key + "=canary"); err == nil || !strings.Contains(out, key) || strings.Contains(out, "canary") {
			t.Errorf("with %s set it said %q (%v), want a refusal that names it", key, out, err)
		}
	}
	if _, err := os.Stat(said); err == nil {
		t.Fatal("it started something with a key set")
	}
	if out, err := run("LEFT_OVER=canary"); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	b, err := os.ReadFile(said)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(b); !strings.Contains(got, "ran omniglass") || !strings.Contains(got, "ran docker") || strings.Contains(got, "canary") {
		t.Errorf("the sandbox was handed\n%s", got)
	}
}
