package build

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// pullsImages matches a step that pulls from Docker Hub: the tests and
// generators that start containers, a lab, and a plain docker run.
var pullsImages = regexp.MustCompile(`make [^\n]*\b(gen|test-go-\w+|test-netadmin|test-e2e|docs-shots)(\s|$)|lab-smoke\.sh|docker (run|pull|build)\b`)

// publishes are the jobs that push an image people run. They take their base
// images from Docker Hub itself, and a failed one stops no pull request.
var publishes = map[string]bool{"image.yml build-push": true, "image.yml preview": true, "release.yml release": true}

// A fresh runner has no images and pulls every one from Docker Hub with no
// account, from an address it shares. When Docker Hub refused those, every
// pull request's checks failed (#3715). So each job that pulls sets the
// mirror first, and the image builder is given it too.
func TestEveryJobThatPullsImagesUsesTheMirror(t *testing.T) {
	files, err := filepath.Glob("../../.github/workflows/*.yml")
	if err != nil || len(files) == 0 {
		t.Fatalf("no workflows read: %v", err)
	}
	checked := 0
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var wf struct {
			Jobs map[string]struct {
				Steps []struct {
					Uses string            `yaml:"uses"`
					Run  string            `yaml:"run"`
					With map[string]string `yaml:"with"`
				} `yaml:"steps"`
			} `yaml:"jobs"`
		}
		if err := yaml.Unmarshal(raw, &wf); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		for id, job := range wf.Jobs {
			if publishes[filepath.Base(f)+" "+id] {
				continue
			}
			mirrored := false
			for i, s := range job.Steps {
				if s.Uses == "./.github/actions/docker-mirror" {
					mirrored = true
				}
				builder := strings.HasPrefix(s.Uses, "docker/setup-buildx-action@")
				if !builder && !strings.HasPrefix(s.Uses, "docker/setup-qemu-action@") && !pullsImages.MatchString(s.Run) {
					continue
				}
				checked++
				if !mirrored {
					t.Errorf("%s: job %s, step %d pulls images, and no step before it uses ./.github/actions/docker-mirror", filepath.Base(f), id, i+1)
				}
				if builder && !strings.Contains(s.With["buildkitd-config-inline"], `mirrors = ["mirror.gcr.io"]`) {
					t.Errorf("%s: job %s, step %d sets up the image builder without the mirror (buildkitd-config-inline)", filepath.Base(f), id, i+1)
				}
			}
		}
	}
	if checked < 14 {
		t.Errorf("only %d steps that pull images were found: pullsImages no longer matches the workflows", checked)
	}
}
