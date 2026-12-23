package lab

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
)

// sandboxPage is the docs page that teaches the sandbox.
const sandboxPage = "../../docs/src/content/docs/developer/contributing/lab/sandbox.mdx"

// The sandbox page names the ready file's variables and the container's limits
// by hand. This pins them to the code, so a rename or a new limit fails here
// before the page tells a reader something the sandbox no longer does.
func TestSandboxPageMatchesTheCode(t *testing.T) {
	b, err := os.ReadFile(sandboxPage)
	if err != nil {
		t.Fatal(err)
	}
	page := string(b)

	lab := &Lab{Spec: Spec{Sandbox: &Sandbox{}}}
	known := map[string]bool{}
	for _, v := range ReadyVars(lab, "") {
		known[v[0]] = true
	}
	named := regexp.MustCompile(`\bLAB_[A-Z_]+\b`).FindAllString(page, -1)
	if len(named) == 0 {
		t.Fatal("the page names no ready-file variable")
	}
	for _, name := range named {
		if !known[name] {
			t.Errorf("the page names %s, which the ready file does not hold", name)
		}
	}

	// The Docker release each Engine API version the seal may be made with
	// shipped in; add a row when SandboxMinAPI moves.
	docker := map[string]string{"1.48": "28"}[SandboxMinAPI]
	if docker == "" {
		t.Fatalf("no Docker release known for API %s", SandboxMinAPI)
	}
	for _, want := range []string{
		fmt.Sprintf("Docker %s or newer", docker),
		fmt.Sprintf("%d GiB of memory, %d CPUs and %s processes", SandboxMemory>>30, SandboxCPUs, thousands(SandboxPids)),
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page does not say %q", want)
		}
	}
}

// thousands writes n with a comma between each group of three digits.
func thousands(n int) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
