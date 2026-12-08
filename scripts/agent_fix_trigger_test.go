package scripts

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// agent-fix runs only when there is something to fix (#3384). Its job
// condition is what decides whether a check appears on the PR at all, so it
// must admit a review only when scripts/agent-trust.sh fix could run on it: one
// that requests changes, or whose body mentions @hyperscale-agent or @claude.
// An approval or a plain comment review starts no job and leaves no check.
func TestAgentFixStartsOnlyOnAReviewWithSomethingToFix(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "agent-fix.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			If string `yaml:"if"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(b, &wf); err != nil {
		t.Fatal(err)
	}
	cond := strings.Join(strings.Fields(wf.Jobs["fix"].If), " ")
	if cond == "" {
		t.Fatal("agent-fix.yml has no fix job condition")
	}
	// The clause that admits a review: from its event test to the end of the
	// condition, where it is the last alternative.
	at := strings.Index(cond, "(github.event_name == 'pull_request_review' &&")
	if at < 0 {
		t.Fatalf("the fix job admits reviews without testing them, or in an unexpected shape:\n%s", cond)
	}
	clause := []string{"", cond[at:]}
	for _, want := range []string{
		"github.event.review.state == 'changes_requested'",
		"contains(github.event.review.body, '@hyperscale-agent')",
		"contains(github.event.review.body, '@claude')",
	} {
		if !strings.Contains(clause[1], want) {
			t.Errorf("the review clause does not test %s: %s", want, clause[1])
		}
	}
	for _, bad := range []string{"'approved'", "'commented'"} {
		if strings.Contains(cond, bad) {
			t.Errorf("the fix job condition admits a %s review", bad)
		}
	}
	if regexp.MustCompile(`\|\| github\.event_name == 'pull_request_review' *\)`).MatchString(cond) {
		t.Errorf("the fix job still admits every review:\n%s", cond)
	}
}
