package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// run runs a command in dir and fails the test if it fails.
func run(t *testing.T, dir, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir, cmd.Env = dir, cleanMakeEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return string(out)
}

// A folder check plans with the web tree's packages on this machine, so a fresh
// checkout installs them first, with a release or without one. With a release,
// nothing in this tree is built.
func TestMakeCheckWalkthroughsInstallsWebPackages(t *testing.T) {
	for _, c := range []struct {
		args  []string
		built bool
	}{
		{[]string{"DIR=x"}, true},
		{[]string{"DIR=x", "RELEASE=v0.3.0"}, false},
	} {
		out := run(t, "..", "make", append([]string{"-n", "check-walkthroughs"}, c.args...)...)
		if !strings.Contains(out, "pnpm install") {
			t.Errorf("make check-walkthroughs %v installs no web packages:\n%s", c.args, out)
		}
		if got := len(builtTags(out)) > 0; got != c.built {
			t.Errorf("make check-walkthroughs %v builds an image: %v, want %v", c.args, got, c.built)
		}
	}
}

// Building a release must not move the shared omniglass:dev tag to it, and a
// release whose Makefile cannot keep the tag is refused.
func TestReleaseBuildKeepsTheSharedImageTag(t *testing.T) {
	lib, err := filepath.Abs("../web/e2e/lib/release.sh")
	if err != nil {
		t.Fatal(err)
	}
	upstream, checkout := t.TempDir(), t.TempDir()
	git := func(args ...string) {
		t.Helper()
		run(t, upstream, "git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)...)
	}
	release := func(tag, makefile string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(upstream, "Makefile"), []byte(makefile), 0o644); err != nil {
			t.Fatal(err)
		}
		git("add", "Makefile")
		git("commit", "-qm", tag)
		git("tag", tag)
	}
	git("init", "-q")
	release("v0.1.0", "all:\n\t@touch built\n")
	release("v0.2.0", "SHARED_TAG ?= 1\nall:\n\t@echo $(SHARED_TAG) > built\n")
	run(t, checkout, "git", "init", "-q")
	run(t, checkout, "git", "remote", "add", "origin", "file://"+upstream)

	build := func(tag string) (string, string, error) {
		dir := t.TempDir()
		cmd := exec.Command("bash", "-c", `. "$1" && release_build "$2" "$3"`, "bash", lib, tag, dir)
		cmd.Dir, cmd.Env = checkout, cleanMakeEnv()
		out, err := cmd.CombinedOutput()
		built, _ := os.ReadFile(filepath.Join(dir, "src", "built"))
		return strings.TrimSpace(string(built)), string(out), err
	}
	if built, out, err := build("v0.2.0"); err != nil || built != "0" {
		t.Errorf("v0.2.0 built with SHARED_TAG=%q, want 0 (%v)\n%s", built, err, out)
	}
	if _, out, err := build("v0.1.0"); err == nil || !strings.Contains(out, "shared omniglass:dev") {
		t.Errorf("v0.1.0 has no SHARED_TAG and was not refused (%v)\n%s", err, out)
	}
}

// What the shell exports must not change what a check of a release runs.
func TestReleaseCheckDropsTheShellsLabImage(t *testing.T) {
	cmd := exec.Command("bash", "-c", `. ../web/e2e/lib/release.sh && release_env && echo "[$OMNIGLASS_LAB_IMAGE]"`)
	cmd.Env = append(cleanMakeEnv(), "OMNIGLASS_LAB_IMAGE=other:build")
	out, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "[]" {
		t.Errorf("OMNIGLASS_LAB_IMAGE survives: %v %s", err, out)
	}
}
