package scripts

import (
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"
)

// Every CI job stops at a time limit close to how long it takes (#3415), so a
// stuck job fails in minutes and says so, instead of holding a pull request or
// the merge queue for GitHub's 6-hour default. A job that calls a reusable
// workflow takes the called workflow's limits, so it is not held to this.
func TestEveryCIJobHasATimeLimit(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", ".github", "workflows", "*.yml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no workflows found: %v", err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var wf struct {
			Jobs map[string]struct {
				Uses    string `yaml:"uses"`
				Timeout *int   `yaml:"timeout-minutes"`
			} `yaml:"jobs"`
		}
		if err := yaml.Unmarshal(b, &wf); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		for name, job := range wf.Jobs {
			if job.Uses != "" {
				continue
			}
			if job.Timeout == nil || *job.Timeout <= 0 {
				t.Errorf("%s: job %s has no timeout-minutes; give it about twice its usual time, above any wait inside it", filepath.Base(f), name)
			}
		}
	}
}
