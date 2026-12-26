package cli

import (
	"os"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// The CI jobs that start a lab must outlive its own wait, or the runner is cut
// off before the lab can say what is not up (#3414). Both already carry a limit
// (#3416); this keeps the wait from growing past it.
func TestTheCIJobsThatStartALabOutliveItsWait(t *testing.T) {
	raw, err := os.ReadFile("../../.github/workflows/test.yml")
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			Timeout int `yaml:"timeout-minutes"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	for _, job := range []string{"e2e", "smoke-lab"} {
		if limit := time.Duration(wf.Jobs[job].Timeout) * time.Minute; limit <= defaultScaleTimeout {
			t.Errorf("job %s stops at %s, want longer than the lab's own %s wait", job, limit, defaultScaleTimeout)
		}
	}
}
