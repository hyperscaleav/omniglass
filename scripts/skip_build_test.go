package scripts

import (
	"os/exec"
	"strings"
	"testing"
)

// SKIP_BUILD=1 lets a CI job that loaded the shared build (#2597) run the lab
// targets without a second docker build; the default still builds.
func TestMakeAllSkipBuild(t *testing.T) {
	dry := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("make", append([]string{"-n", "-C", ".."}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("make %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	if out := dry("all"); !strings.Contains(out, "docker build") {
		t.Errorf("default make must build the image:\n%s", out)
	}
	out := dry("all", "SKIP_BUILD=1")
	if strings.Contains(out, "docker build") {
		t.Errorf("SKIP_BUILD=1 must not build:\n%s", out)
	}
	// The image checked is the one the lab runs: the binary's own build's, which
	// a fetched build loads without the shared omniglass:dev (#3960).
	if !strings.Contains(out, "bin/omniglass --version") || !strings.Contains(out, "omniglass:dev-$v") {
		t.Errorf("SKIP_BUILD=1 must check the image of bin/omniglass's build is loaded:\n%s", out)
	}
}
