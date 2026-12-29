package build

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/evalhash"
)

// evaluatorStampX is the linker flag every build of the server stamps the
// hash of its evaluation code with (#3620). The capacity gate reads it back
// (capacity.BuildEvaluatorHash) and shows the evaluation forecast only when
// the cost model was measured on that same code.
const evaluatorStampX = "-X github.com/hyperscaleav/omniglass/internal/capacity.evaluatorHash="

// Every place that builds the server binary for someone to run stamps the
// evaluator hash: the Makefile's go builds and release snapshot, both go
// builds in the Dockerfile (the image and the host binary the bare make
// exports, which every lab, story and CI image build goes through), and the
// release binaries. A build path that forgets serves a page that always reads
// "not current".
func TestEveryBuildPathStampsTheEvaluatorHash(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..")
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	mk := read("Makefile")
	if !strings.Contains(mk, "EVALUATOR_HASH_X := "+strings.TrimSuffix(evaluatorStampX, "=")+"\n") {
		t.Errorf("the Makefile does not define EVALUATOR_HASH_X as %q", strings.TrimSuffix(evaluatorStampX, "="))
	}
	builds := 0
	for _, line := range strings.Split(mk, "\n") {
		if strings.Contains(line, "go build") && strings.Contains(line, "./cmd/omniglass") && strings.HasPrefix(line, "\t") {
			builds++
			if !strings.Contains(line, "$(EVALUATOR_HASH_X)=$$h") || !strings.Contains(line, "h=$$(go run ./cmd/evaluatorhash) &&") {
				t.Errorf("a Makefile build of the server does not stamp the evaluator hash: %s", strings.TrimSpace(line))
			}
		}
	}
	if builds < 2 {
		t.Errorf("found %d Makefile builds of the server, want build and build-web", builds)
	}
	if !regexp.MustCompile(`(?m)^release-snapshot:\n\tEVALUATOR_HASH=\$\$\(go run \./cmd/evaluatorhash\) && export EVALUATOR_HASH && goreleaser `).MatchString(mk) {
		t.Error("make release-snapshot does not set EVALUATOR_HASH for goreleaser")
	}

	df := read("Dockerfile")
	if n := strings.Count(df, "go build -trimpath"); n != 2 || strings.Count(df, evaluatorStampX+"${h}") != n ||
		strings.Count(df, "h=$(CGO_ENABLED=0 go run ./cmd/evaluatorhash) &&") != n {
		t.Errorf("the Dockerfile's %d go builds do not each stamp the evaluator hash read by cmd/evaluatorhash", n)
	}

	gr := read(".goreleaser.yaml")
	if !strings.Contains(gr, evaluatorStampX+"{{ .Env.EVALUATOR_HASH }}") {
		t.Error(".goreleaser.yaml does not stamp the evaluator hash from EVALUATOR_HASH")
	}
	for _, wf := range []string{".github/workflows/release.yml", ".github/workflows/goreleaser.yml"} {
		if !strings.Contains(read(wf), `echo "EVALUATOR_HASH=$h" >> "$GITHUB_ENV"`) {
			t.Errorf("%s runs goreleaser without setting EVALUATOR_HASH", wf)
		}
	}
}

// The stamp is what the build computes, and lands in the variable the gate
// reads: the go build line make build would run, with the hash
// cmd/evaluatorhash prints, builds a binary whose capacity.BuildEvaluatorHash
// is the hash of this tree's evaluation code. It builds the capacity test
// binary with those flags and runs its probe (capacity.TestStampProbe).
func TestTheMakefileStampsTheEvaluatorHash(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a stamped test binary")
	}
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make is not installed")
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	want, _, err := evalhash.Hash(root)
	if err != nil {
		t.Fatal(err)
	}

	dry := exec.Command("make", "-s", "-n", "build")
	dry.Dir = root
	out, err := dry.Output()
	if err != nil {
		t.Fatalf("make -n build: %v", err)
	}
	m := regexp.MustCompile(`go build -ldflags "([^"]*)"`).FindStringSubmatch(string(out))
	if m == nil {
		t.Fatalf("make -n build ran no go build with ldflags:\n%s", out)
	}
	hashCmd := exec.Command("go", "run", "./cmd/evaluatorhash")
	hashCmd.Dir = root
	h, err := hashCmd.Output()
	if err != nil {
		t.Fatalf("go run ./cmd/evaluatorhash: %v", err)
	}
	ldflags := strings.ReplaceAll(m[1], "$h", strings.TrimSpace(string(h)))
	if !strings.Contains(ldflags, evaluatorStampX+want) {
		t.Fatalf("make build's ldflags %q do not stamp %s%s", ldflags, evaluatorStampX, want)
	}

	probe := exec.Command("go", "test", "-count=1", "-v", "-ldflags="+ldflags, "-run", "^TestStampProbe$", "./internal/capacity")
	probe.Dir = root
	probe.Env = append(os.Environ(), "OMNIGLASS_STAMP_PROBE_EVALUATOR_HASH="+want)
	if out, err := probe.CombinedOutput(); err != nil {
		t.Fatalf("the stamped probe failed: %v\n%s", err, out)
	} else if !strings.Contains(string(out), "--- PASS: TestStampProbe") {
		t.Fatalf("the stamped probe did not run:\n%s", out)
	}
}
