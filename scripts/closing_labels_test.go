package scripts

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// gh pr view --json closingIssuesReferences returns each issue's number and
// url, never its labels, so a workflow that reads labels from it always sees
// none: the area:ci exception in agent-fix never passed, its tier always fell
// back, and agent-review never saw risk:high (#3360). A workflow reads a closing
// issue's labels through GraphQL instead.
func TestNoWorkflowReadsLabelsFromGhPrViewClosingIssues(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", ".github", "workflows", "*.yml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no workflows found: %v", err)
	}
	bad := regexp.MustCompile(`closingIssuesReferences\[\]\??\.labels`)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			if bad.MatchString(line) {
				t.Errorf("%s:%d reads labels from gh pr view's closingIssuesReferences, which carries none; use the GraphQL read of the closing issues' labels:\n  %s",
					filepath.Base(f), i+1, strings.TrimSpace(line))
			}
		}
	}
}
