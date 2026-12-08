package scripts

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"testing"

	"gopkg.in/yaml.v3"
)

// A package split into parts in CI (#3374) runs every test only if the job's
// matrix runs every part: a job that passes GO_TEST_PARTS=N must list parts
// 1..N exactly, or the tests dealt to a missing part never run anywhere.
func TestEverySplitJobRunsEveryPart(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "test.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			Strategy struct {
				Matrix struct {
					Part []int `yaml:"part"`
				} `yaml:"matrix"`
			} `yaml:"strategy"`
			Steps []struct {
				Run string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(b, &wf); err != nil {
		t.Fatal(err)
	}
	parts := regexp.MustCompile(`GO_TEST_PARTS=(\d+)`)
	part := regexp.MustCompile(`GO_TEST_PART=\$\{\{ matrix\.part \}\}`)
	split := 0
	for name, job := range wf.Jobs {
		for _, st := range job.Steps {
			m := parts.FindStringSubmatch(st.Run)
			if m == nil {
				continue
			}
			split++
			n, _ := strconv.Atoi(m[1])
			want := make([]int, n)
			for i := range want {
				want[i] = i + 1
			}
			if got := job.Strategy.Matrix.Part; !slices.Equal(got, want) {
				t.Errorf("%s passes GO_TEST_PARTS=%d but its matrix runs parts %v, want %v", name, n, got, want)
			}
			if !part.MatchString(st.Run) {
				t.Errorf("%s passes GO_TEST_PARTS=%d but not GO_TEST_PART=${{ matrix.part }}: %s", name, n, st.Run)
			}
		}
	}
	if split == 0 {
		t.Fatal("no job in test.yml splits a package; the check is looking in the wrong place")
	}
}
