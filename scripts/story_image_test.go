package scripts

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// builtTags are the image tags the docker build lines of a make dry run name.
func builtTags(out string) []string {
	var tags []string
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "docker" || f[1] != "build" {
			continue
		}
		for i, w := range f {
			if w == "-t" && i+1 < len(f) {
				tags = append(tags, f[i+1])
			}
		}
	}
	return tags
}

// privateTargets are the targets that build through make and then run the lab
// from bin/omniglass, which runs the omniglass:dev-<build id> image its own
// build made. None of them needs the shared omniglass:dev tag.
var privateTargets = []string{"lab", "test-lab", "scale-lab", "scale-measure", "perf-check", "perf-baseline",
	"lab-footprint", "test-e2e", "walkthroughs", "test-walkthroughs", "marketing-shots", "test-marketing-shots",
	"demo", "story", "test-demos", "probe", "dev", "docs-shots", "docs-shots-check", "check-walkthroughs"}

// cleanMakeEnv is the caller's environment without what steers make: the
// SHARED_TAG switch and the flags a parent make passes down. The test asks
// what a plain make does, so a caller running with SHARED_TAG=0 must not
// change the answer.
func cleanMakeEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "SHARED_TAG", "MAKEFLAGS", "MAKEOVERRIDES", "MFLAGS", "MAKELEVEL":
			continue
		}
		env = append(env, kv)
	}
	return env
}

// Many sessions on one Docker host share the omniglass:dev tag, and the newest
// build anywhere wins it. These targets run a lab on their own build's
// omniglass:dev-<build id> image, so none of them may move the shared tag;
// a plain `make` still does.
func TestMakeLabTargetsKeepTheSharedImageTag(t *testing.T) {
	dry := func(args ...string) []string {
		t.Helper()
		cmd := exec.Command("make", append([]string{"-n", "-C", ".."}, args...)...)
		cmd.Env = cleanMakeEnv()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("make %v: %v\n%s", args, err, out)
		}
		return builtTags(string(out))
	}
	has := func(tags []string, want string) bool {
		for _, tag := range tags {
			if tag == want {
				return true
			}
		}
		return false
	}
	if tags := dry("all"); !has(tags, "omniglass:dev") {
		t.Errorf("a plain make still tags the shared omniglass:dev, got %v", tags)
	}
	for _, target := range privateTargets {
		tags := dry(target, "ID=x", "DIR=x")
		if len(tags) == 0 {
			t.Errorf("make %s builds no image; it runs the build it just made", target)
			continue
		}
		if has(tags, "omniglass:dev") {
			t.Errorf("make %s re-tags the shared omniglass:dev: %v", target, tags)
		}
		private := false
		for _, tag := range tags {
			private = private || strings.HasPrefix(tag, "omniglass:dev-")
		}
		if !private {
			t.Errorf("make %s builds no private omniglass:dev-<build id> tag: %v", target, tags)
		}
	}
}
