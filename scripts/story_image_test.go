package scripts

import (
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

// Many sessions on one Docker host share the omniglass:dev tag, and the newest
// build anywhere wins it. A story records on a lab that runs its own build's
// omniglass:dev-<build id> image, so recording one must never move the shared
// tag; a plain `make` still does.
func TestMakeStoryKeepsTheSharedImageTag(t *testing.T) {
	dry := func(args ...string) []string {
		t.Helper()
		out, err := exec.Command("make", append([]string{"-n", "-C", ".."}, args...)...).CombinedOutput()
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
	tags := dry("story", "ID=x")
	if len(tags) == 0 {
		t.Fatal("make story builds no image; it records on the build it just made")
	}
	if has(tags, "omniglass:dev") {
		t.Errorf("make story re-tags the shared omniglass:dev: %v", tags)
	}
	private := false
	for _, tag := range tags {
		private = private || strings.HasPrefix(tag, "omniglass:dev-")
	}
	if !private {
		t.Errorf("make story builds no private omniglass:dev-<build id> tag: %v", tags)
	}
}
