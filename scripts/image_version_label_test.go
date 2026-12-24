package scripts

import (
	"os"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The lab runs an image only when its version label is the binary's build id
// (#3970). docker/metadata-action writes that label from the first tag, which on
// main is "latest", and it wins over the Dockerfile's own LABEL. So each
// metadata step in image.yml must set the label to the commit the same job
// stamps into the binary. A custom label wins over the action's own.
func TestPublishedImageIsLabelledWithItsCommit(t *testing.T) {
	b, err := os.ReadFile("../.github/workflows/image.yml")
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			Steps []struct {
				Uses string            `yaml:"uses"`
				With map[string]string `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	// with: also holds booleans (push: true), which decode into strings.
	if err := yaml.Unmarshal(b, &wf); err != nil {
		t.Fatal(err)
	}
	checked := 0
	for name, job := range wf.Jobs {
		var labels, version string
		meta := false
		for _, s := range job.Steps {
			switch {
			case strings.HasPrefix(s.Uses, "docker/metadata-action@"):
				meta, labels = true, s.With["labels"]
			case strings.HasPrefix(s.Uses, "docker/build-push-action@"):
				for _, l := range strings.Split(s.With["build-args"], "\n") {
					if v, ok := strings.CutPrefix(l, "VERSION="); ok {
						version = v
					}
				}
			}
		}
		if !meta {
			continue
		}
		checked++
		if version == "" {
			t.Errorf("job %s: no VERSION build-arg to label the image with", name)
			continue
		}
		want := "org.opencontainers.image.version=" + version
		if strings.TrimSpace(labels) != want {
			t.Errorf("job %s: the metadata step's labels are %q, want %q", name, labels, want)
		}
	}
	if checked != 2 {
		t.Errorf("checked %d jobs with image metadata, want build-push and preview", checked)
	}
}
