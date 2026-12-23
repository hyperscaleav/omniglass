package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// These drive scripts/ci-changes.sh, which the changes job in test.yml runs to
// decide which jobs a push needs (#2597). The policy is one place, tested
// here, so a workflow only reads its outputs.

func runChanges(t *testing.T, event, action string, draft bool, files ...string) map[string]string {
	t.Helper()
	cmd := exec.Command("bash", "ci-changes.sh")
	cmd.Env = append(cmd.Environ(), "EVENT="+event, "ACTION="+action, "DRAFT="+map[bool]string{true: "true", false: "false"}[draft])
	cmd.Stdin = strings.NewReader(strings.Join(files, "\n") + "\n")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ci-changes.sh: %v\n%s", err, out)
	}
	got := map[string]string{}
	for l := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			t.Fatalf("not key=value: %q in\n%s", l, out)
		}
		got[k] = v
	}
	return got
}

func TestCIChangesSelectsJobsByArea(t *testing.T) {
	cases := []struct {
		name   string
		draft  bool
		files  []string
		wantOn string // the outputs expected true, space separated; every other output is false
	}{
		{"docs only", false, []string{"docs/src/content/docs/user-guide/daily-work/notifications.md", "docs/screenshots/baseline/x.png"}, "docs"},
		{"a readme and the screenshots", false, []string{"README.md", ".github/screenshots/1/a.png"}, "docs"},
		{"web only", false, []string{"web/src/pages/Audit.tsx"}, "web gen image"},
		{"a walkthrough script runs the docs lint too", false, []string{"web/e2e/walkthroughs/find-and-fix-a-location.yaml"}, "go web gen image"},
		{"a console page the docs lint reads runs the Go jobs", false, []string{"web/src/pages/Users.tsx"}, "go web gen image"},
		{"go only", false, []string{"internal/storage/x.go"}, "go gen image"},
		{"embedded yaml under internal is go", false, []string{"internal/lab/omnibot/default.yaml"}, "go gen image"},
		{"a migration is go", false, []string{"db/migrations/20261124_x.sql"}, "go gen image"},
		{"go and web", false, []string{"cmd/omniglass/main.go", "web/src/a.ts"}, "go web gen image"},
		{"generated docs need gen-drift", false, []string{"docs/src/generated/x.json"}, "docs gen"},
		{"a script runs everything", false, []string{"scripts/ci_changes_test.go"}, "docs go web gen image"},
		{"a script's readme runs everything", false, []string{"scripts/README.md"}, "docs go web gen image"},
		{"the API spec is go and docs", false, []string{"api/openapi.yaml"}, "docs go gen image"},
		{"the workflows run everything", false, []string{".github/workflows/test.yml"}, "docs go web gen image"},
		{"the Dockerfile runs everything", false, []string{"Dockerfile"}, "docs go web gen image"},
		{"the Makefile runs everything", false, []string{"Makefile", "docs/a.md"}, "docs go web gen image"},
		{"a path no area claims runs everything", false, []string{"deploy/helm/values.yaml"}, "docs go web gen image"},
		{"a draft runs the unit jobs, never the image", true, []string{"web/src/a.ts", "internal/a.go"}, "go web gen"},
		{"a draft touching CI config still skips the image", true, []string{".github/workflows/test.yml"}, "docs go web gen"},
		{"no file list runs everything", false, nil, "docs go web gen image"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := runChanges(t, "pull_request", "synchronize", c.draft, c.files...)
			on := map[string]bool{}
			for k := range strings.FieldsSeq(c.wantOn) {
				on[k] = true
			}
			for _, k := range []string{"docs", "go", "web", "gen", "image"} {
				want := "false"
				if on[k] {
					want = "true"
				}
				if got[k] != want {
					t.Errorf("%s = %s, want %s (all: %v)", k, got[k], want, got)
				}
			}
		})
	}
}

func TestCIChangesRunsEverythingOffAPullRequestPush(t *testing.T) {
	for _, event := range []string{"push", "merge_group", "workflow_dispatch"} {
		got := runChanges(t, event, "", false, "docs/a.md")
		for _, k := range []string{"docs", "go", "web", "gen", "image"} {
			if got[k] != "true" {
				t.Errorf("%s: %s = %s, want true", event, k, got[k])
			}
		}
	}
}

func TestCIChangesRunsEverythingWhenADraftIsMarkedReady(t *testing.T) {
	got := runChanges(t, "pull_request", "ready_for_review", false, "docs/a.md")
	for _, k := range []string{"docs", "go", "web", "gen", "image"} {
		if got[k] != "true" {
			t.Errorf("%s = %s, want true", k, got[k])
		}
	}
}

// The changes action asks GitHub whether a PR its event calls a draft still is
// one (#3711). A push and "ready for review" seconds apart leave the push's run
// standing, and its event says draft: e2e and smoke-lab then passed without
// running on a PR that was ready.
func TestCIChangesAsksWhetherADraftStillIsOne(t *testing.T) {
	requireTools(t)
	b, err := os.ReadFile("../.github/actions/changes/action.yml")
	if err != nil {
		t.Fatal(err)
	}
	var action struct {
		Runs struct {
			Steps []struct{ Run string }
		}
	}
	if err := yaml.Unmarshal(b, &action); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	fake := `#!/usr/bin/env bash
case "$2" in
  repos/o/r/pulls/7/files) echo internal/a.go ;;
  repos/o/r/pulls/7) printf '{"draft":%s}' "$NOW" | jq "$4" ;;
  *) echo "fake gh: unexpected: $*" >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ event, now, image string }{
		{"true", "false", "true"},
		{"true", "true", "false"},
		{"false", "false", "true"},
	} {
		cmd := exec.Command("bash", "-c", action.Runs.Steps[0].Run)
		cmd.Dir = ".."
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "GITHUB_OUTPUT="+filepath.Join(t.TempDir(), "out"),
			"EVENT=pull_request", "ACTION=synchronize", "REPO=o/r", "NUMBER=7", "DRAFT="+tc.event, "NOW="+tc.now)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("the changes action: %v\n%s", err, out)
		}
		if !strings.Contains(string(out), "image="+tc.image+"\n") {
			t.Errorf("draft in the event %s, now %s: want image=%s, got\n%s", tc.event, tc.now, tc.image, out)
		}
	}
}
