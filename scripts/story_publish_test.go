package scripts

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// story.sh commit (#3369) builds a story's evidence commit in the checkout's
// own repository and pushes it through origin, so it works wherever the
// checkout can push: a person's machine, or an agent's token-wired checkout.

type storyEnv struct {
	t      *testing.T
	remote string // the bare repo standing in for GitHub
	ws     string // the checkout, holding the story scripts
}

// The story scripts the commit mode runs, copied into a throwaway checkout.
var storyScripts = []string{
	"web/e2e/story.sh",
	"web/e2e/walkthrough-pr.mjs",
	"web/e2e/walkthroughpr.mjs",
	"web/e2e/walkthroughcore.mjs",
}

func newStoryEnv(t *testing.T) *storyEnv {
	t.Helper()
	requireGit(t)
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	root := t.TempDir()
	e := &storyEnv{t: t, remote: filepath.Join(root, "remote.git"), ws: filepath.Join(root, "work")}
	gitIn(t, root, "init", "-q", "--bare", e.remote)
	gitIn(t, root, "init", "-q", "-b", "main", e.ws)
	for _, p := range storyScripts {
		b, err := os.ReadFile(filepath.Join("..", p))
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, e.ws, p, string(b))
	}
	writeFile(t, e.ws, ".gitignore", "/web/e2e/stories/\n")
	commitAll(t, e.ws, "base")
	gitIn(t, e.ws, "remote", "add", "origin", e.remote)
	gitIn(t, e.ws, "push", "-q", "origin", "main")
	return e
}

// record lays down what make story leaves: the script, and a recording whose
// manifest names its files, plus one stray file the manifest does not name.
func (e *storyEnv) record(id string, budget bool) {
	e.t.Helper()
	out := filepath.Join("web/e2e/stories/out", id)
	writeFile(e.t, e.ws, "web/e2e/stories/"+id+".yaml", "title: T\nsteps: []\n")
	mark := ""
	if budget {
		mark = `, "budget": {"seconds": 20, "bytes": 1000, "previewBytes": 500}`
	}
	writeFile(e.t, e.ws, filepath.Join(out, "walkthrough.json"),
		`{"id": "`+id+`", "title": "T", "steps": [{"n": 1, "kind": "goto", "caption": "c", "still": "step-01.png"}], "poster": "step-01.png", "preview": "preview.webp"`+mark+`}`)
	for _, f := range []string{"step-01.png", "poster.png", "preview.webp", id + ".mp4", "preview-lumas.txt"} {
		writeFile(e.t, e.ws, filepath.Join(out, f), f)
	}
}

func (e *storyEnv) commit(pr, id string) (string, string, int) {
	e.t.Helper()
	cmd := exec.Command("bash", "web/e2e/story.sh", "commit", pr, id)
	cmd.Dir = e.ws
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=agent", "GIT_AUTHOR_EMAIL=a@example.com",
		"GIT_COMMITTER_NAME=agent", "GIT_COMMITTER_EMAIL=a@example.com")
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	code := 0
	if exit, ok := err.(*exec.ExitError); ok {
		code = exit.ExitCode()
	} else if err != nil {
		e.t.Fatal(err)
	}
	return strings.TrimSpace(out.String()), strings.TrimSpace(errb.String()), code
}

func (e *storyEnv) refTree(ref string) []string {
	e.t.Helper()
	files := strings.Split(gitIn(e.t, e.remote, "ls-tree", "-r", "--name-only", ref), "\n")
	sort.Strings(files)
	return files
}

func TestStoryCommitPushesExactlyTheManifestsFilesAndTheScript(t *testing.T) {
	e := newStoryEnv(t)
	e.record("issue-9", true)
	head := gitIn(t, e.ws, "rev-parse", "HEAD")
	out, errs, code := e.commit("42", "issue-9")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	sha := gitIn(t, e.remote, "rev-parse", "refs/walkthroughs/pr-42")
	if !strings.Contains(out, sha) {
		t.Fatalf("commit printed %q, the ref is %s", out, sha)
	}
	want := []string{"issue-9/issue-9.mp4", "issue-9/poster.png", "issue-9/preview.webp", "issue-9/step-01.png", "issue-9/story.yaml"}
	if got := e.refTree("refs/walkthroughs/pr-42"); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("evidence tree %v, want %v", got, want)
	}
	// The checkout is untouched: same HEAD, same branch, nothing staged.
	if gitIn(t, e.ws, "rev-parse", "HEAD") != head || gitIn(t, e.ws, "status", "--porcelain") != "" {
		t.Fatalf("the checkout changed: %s", gitIn(t, e.ws, "status", "--porcelain"))
	}
}

func TestStoryCommitStacksOnTheRefsLastCommit(t *testing.T) {
	e := newStoryEnv(t)
	e.record("issue-9", true)
	if _, errs, code := e.commit("42", "issue-9"); code != 0 {
		t.Fatalf("first: %s", errs)
	}
	first := gitIn(t, e.remote, "rev-parse", "refs/walkthroughs/pr-42")
	writeFile(t, e.ws, "web/e2e/stories/out/issue-9/issue-9.mp4", "a new take")
	if _, errs, code := e.commit("42", "issue-9"); code != 0 {
		t.Fatalf("second: %s", errs)
	}
	if parent := gitIn(t, e.remote, "rev-parse", "refs/walkthroughs/pr-42^"); parent != first {
		t.Fatalf("the second commit's parent is %s, want the first %s", parent, first)
	}
}

func TestStoryCommitRefusesARecordingThatNeverPassedItsBudget(t *testing.T) {
	e := newStoryEnv(t)
	e.record("issue-9", false)
	_, errs, code := e.commit("42", "issue-9")
	if code == 0 || !strings.Contains(errs, "budget") {
		t.Fatalf("exit %d, stderr %q", code, errs)
	}
	if refs := gitIn(t, e.remote, "for-each-ref", "refs/walkthroughs/"); refs != "" {
		t.Fatalf("something was pushed: %s", refs)
	}
}

// A fetched build (#3960) records only from the checkout it was built from, so
// the clip never names a commit the video does not show.
func TestStoryRecordRefusesAFetchedBuildOfAnotherHead(t *testing.T) {
	e := newStoryEnv(t)
	writeFile(t, e.ws, "web/e2e/stories/issue-9.yaml", "title: T\nsteps: []\n")
	writeFile(t, e.ws, "web/e2e/walkthroughs.sh", "echo recorded\n")
	writeFile(t, e.ws, "bin/omniglass", "#!/bin/sh\necho omniglass version abc1234\n")
	if err := os.Chmod(filepath.Join(e.ws, "bin/omniglass"), 0o755); err != nil {
		t.Fatal(err)
	}
	record := func() (string, error) {
		cmd := exec.Command("bash", "web/e2e/story.sh", "record", "issue-9")
		cmd.Dir = e.ws
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	writeFile(t, e.ws, "bin/omniglass.fetched", "abc1234 "+strings.Repeat("0", 40)+"\n")
	if out, err := record(); err == nil || !strings.Contains(out, "fetched build") {
		t.Fatalf("%v: %s", err, out)
	}
	head := gitIn(t, e.ws, "rev-parse", "HEAD")
	writeFile(t, e.ws, "bin/omniglass.fetched", "abc1234 "+head+"\n")
	if out, err := record(); err != nil || !strings.Contains(out, "recorded") {
		t.Fatalf("%v: %s", err, out)
	}
	// main's image needs naming to the lab; the marker carries the name.
	writeFile(t, e.ws, "web/e2e/walkthroughs.sh", "echo recorded on \"${OMNIGLASS_LAB_IMAGE:-default}\"\n")
	writeFile(t, e.ws, "bin/omniglass.fetched", "abc1234 "+head+" omniglass:dev-abc1234\n")
	if out, err := record(); err != nil || !strings.Contains(out, "recorded on omniglass:dev-abc1234") {
		t.Fatalf("%v: %s", err, out)
	}
	// A marker left over from another binary is ignored.
	writeFile(t, e.ws, "bin/omniglass.fetched", "other00 "+strings.Repeat("0", 40)+"\n")
	if out, err := record(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
