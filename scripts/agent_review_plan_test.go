package scripts

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The plan job's "Decide what to do" step of agent-review.yml, run for real
// with a fake gh that answers `gh pr view` from FAKE_PR (a JSON object) and
// applies any --jq filter with jq. A merge queue entry carries no pull_request
// payload, so the step reads the PR itself (#3406).

// planStep returns the step's script and its env keys: in Actions every key
// is set, empty when its expression has no value, so the run sets each one.
func planStep(t *testing.T) (string, []string) {
	t.Helper()
	requireTools(t)
	b, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "agent-review.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			Steps []struct {
				ID  string            `yaml:"id"`
				Run string            `yaml:"run"`
				Env map[string]string `yaml:"env"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(b, &wf); err != nil {
		t.Fatal(err)
	}
	for _, st := range wf.Jobs["plan"].Steps {
		if st.ID == "what" {
			keys := make([]string, 0, len(st.Env))
			for k := range st.Env {
				keys = append(keys, k)
			}
			return st.Run, keys
		}
	}
	t.Fatal("agent-review.yml has no plan step with id what")
	return "", nil
}

// runPlan runs the step and returns its GITHUB_OUTPUT lines as a map.
func runPlan(t *testing.T, env map[string]string, pr string) map[string]string {
	t.Helper()
	run, keys := planStep(t)
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	fake := `#!/usr/bin/env bash
# Answers gh pr view from FAKE_PR; anything else is not expected here.
[ "$1 $2" = "pr view" ] || { echo "fake gh: unexpected: $*" >&2; exit 1; }
filter=.
while [ $# -gt 0 ]; do [ "$1" = --jq ] && { filter=$2; shift; }; shift; done
printf '%s' "$FAKE_PR" | jq -r "$filter"
`
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out")
	cmd := exec.Command("bash", "-c", run)
	cmd.Env = append(os.Environ(),
		"PATH="+bin+":"+os.Getenv("PATH"),
		"GITHUB_OUTPUT="+out, "GITHUB_STEP_SUMMARY="+filepath.Join(dir, "summary"),
		"GITHUB_WORKSPACE="+dir, "REPO=hyperscaleav/omniglass", "FAKE_PR="+pr)
	for _, k := range keys {
		cmd.Env = append(cmd.Env, k+"="+env[k])
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("plan step: %v\n%s", err, stderr.String())
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, l := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			got[k] = v
		}
	}
	return got
}

const queueSHA = "0123456789abcdef0123456789abcdef01234567"

func queueEnv(pr string) map[string]string {
	return map[string]string{
		"EVENT":     "merge_group",
		"QUEUE_REF": "refs/heads/gh-readonly-queue/main/pr-" + pr + "-" + queueSHA,
	}
}

// A queued Dependabot PR was never reviewed (its PR run skips it), so the
// queue does not read a verdict that cannot exist: it skips too, and the check
// reads the same in both places.
func TestAQueuedDependabotPRIsSkippedAsOnItsPR(t *testing.T) {
	got := runPlan(t, queueEnv("3151"), `{"headRefOid":"`+queueSHA+`","author":{"login":"app/dependabot"},"isCrossRepository":false}`)
	if got["mode"] != "skip" {
		t.Fatalf("a queued Dependabot PR planned mode %q, want skip: %v", got["mode"], got)
	}
}

// Any other queued PR still reads the reviewer's verdict on its head, so one
// that should have been reviewed and was not still fails.
func TestAQueuedPersonsPRStillReadsTheVerdict(t *testing.T) {
	got := runPlan(t, queueEnv("3387"), `{"headRefOid":"`+queueSHA+`","author":{"login":"app/hyperscale-agent"},"isCrossRepository":false}`)
	if got["mode"] != "queue" || got["number"] != "3387" || got["head_sha"] != queueSHA {
		t.Fatalf("a queued PR planned %v, want mode queue for #3387 at its head", got)
	}
}

// A fork PR was never reviewed either, so its queue entry has no verdict to
// read. Failing it would keep every outside contribution out of main once the
// check is required (#2182).
func TestAQueuedForkPRIsSkippedAsOnItsPR(t *testing.T) {
	got := runPlan(t, queueEnv("3600"), `{"headRefOid":"`+queueSHA+`","author":{"login":"outsider"},"isCrossRepository":true}`)
	if got["mode"] != "skip" {
		t.Fatalf("a queued fork PR planned mode %q, want skip: %v", got["mode"], got)
	}
}

// prEvent is a pull_request event that says the PR is a draft, or is not.
func prEvent(draft, headRepo, author string) map[string]string {
	return map[string]string{"EVENT": "pull_request", "ACTION": "synchronize", "NUMBER": "3694", "HEAD_SHA": queueSHA,
		"DRAFT": draft, "HEAD_REPO": headRepo, "AUTHOR": author, "BASE_REF": "main", "SETTING": "oneshot", "DEEP": "false"}
}

// A push and "ready for review" seconds apart start two runs, and the second
// cancels the first. When that is the push's, its event still calls the PR a
// draft, so the step asks GitHub (#3711): a PR that is ready by then is
// reviewed, not skipped to a green check, and one that is still a draft is not.
func TestADraftIsSkippedOnlyWhileItIsOne(t *testing.T) {
	const repo, author = "hyperscaleav/omniglass", "hyperscale-agent[bot]"
	for _, tc := range []struct {
		what, event, now, want string
	}{
		{"a draft in the event, ready by now", "true", `{"isDraft":false}`, "review"},
		{"still a draft", "true", `{"isDraft":true}`, "skip"},
		{"not a draft", "false", `{}`, "review"},
	} {
		if got := runPlan(t, prEvent(tc.event, repo, author), tc.now); got["mode"] != tc.want {
			t.Errorf("%s: mode %q, want %s", tc.what, got["mode"], tc.want)
		}
	}
	// A fork or Dependabot run has no token to ask with, and is skipped anyway.
	for _, env := range []map[string]string{prEvent("true", "outsider/omniglass", "outsider"), prEvent("true", repo, "dependabot[bot]")} {
		if got := runPlan(t, env, "not JSON: nobody may ask"); got["mode"] != "skip" {
			t.Errorf("%s on %s: mode %q, want skip", env["AUTHOR"], env["HEAD_REPO"], got["mode"])
		}
	}
}
