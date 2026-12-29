package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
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

// The rest shard is split by whole packages, so the shards check has to add up
// the parts, not the unsplit list: a dealing that drops packages must fail it
// (#4245).
func TestShardsCheckCoversTheRestParts(t *testing.T) {
	run := func(args ...string) (string, error) {
		cmd := exec.Command("make", append([]string{"-s", "test-go-shards-check", "GO_TEST_PARTS=3"}, args...)...)
		cmd.Dir = ".."
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := run(); err != nil {
		t.Fatalf("the real dealing fails the check: %v\n%s", err, out)
	}
	if out, err := run("go_pkgs_part=$(firstword $(1))"); err == nil {
		t.Errorf("a dealing that drops packages passes the check:\n%s", out)
	}
}

// The slow packages of the rest shard are placed by name (#4245): the first of
// them shares a part with no other slow one, and the last part, which also
// cross-builds, gets none.
func TestSlowRestPackagesAreKeptApart(t *testing.T) {
	const mod = "github.com/hyperscaleav/omniglass/"
	slow := []string{"internal/api", "internal/cli", "sim", "internal/outpost", "internal/e2e"}
	want := [][]string{slow[:1], slow[1:], nil}
	for i, w := range want {
		cmd := exec.Command("make", "-n", "test-go-rest", "GO_TEST_PARTS=3", "GO_TEST_PART="+strconv.Itoa(i+1))
		cmd.Dir = ".."
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("make -n: %v\n%s", err, out)
		}
		// Only the test command: make -n also prints the shards check, which
		// names every package.
		var fields []string
		for _, line := range strings.Split(string(out), "\n") {
			if strings.Contains(line, "./cmd/gotestreport") {
				fields = append(fields, strings.Fields(line)...)
			}
		}
		if len(fields) == 0 {
			t.Fatalf("part %d: no test command in make -n:\n%s", i+1, out)
		}
		var got []string
		for _, p := range slow {
			if slices.Contains(fields, mod+p) {
				got = append(got, p)
			}
		}
		if !slices.Equal(got, w) {
			t.Errorf("part %d runs slow packages %v, want %v", i+1, got, w)
		}
	}
}

// A slow package that is renamed or removed must fail the check, or the list
// would quietly stop keeping anything apart (#4245).
func TestShardsCheckFailsOnAMissingSlowPackage(t *testing.T) {
	cmd := exec.Command("make", "-s", "test-go-shards-check", "GO_PKGS_SLOW=example.com/gone")
	cmd.Dir = ".."
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "example.com/gone") {
		t.Errorf("a missing slow package does not fail the check by name: %v\n%s", err, out)
	}
}
