package scripts

// The one-shot review's verify step must not be able to lose the review
// (#4592): when it runs out of turns or time, every finding it was asked about
// is kept and still blocks.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	verifyStep = "Verify the unsure findings"
	keepStep   = "Keep the findings"
	unsureOne  = `{"summary":"swept","findings":[{"severity":"blocking","path":"a.go","line":1,"rule":"r","title":"unsure","failure":"f","fix":"x","verify":true}],"rechecks":[]}`
	refuted    = `{"summary":"v","results":[{"index":0,"status":"refuted","note":"n"}]}`
	notChecked = "were not verified"
)

func TestAgentReviewNoVerifyAnswerStillBlocks(t *testing.T) {
	kept, code := agentReview(t, `{"oneshot":`+unsureOne+`,"verify":null}`, "oneshot-result")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, kept)
	}
	r := reviewOf(t, `{"head_sha":"h","expected":["oneshot"],"lenses":[`+kept+`]}`)
	if r.Event != "REQUEST_CHANGES" || !strings.Contains(r.Body, "1 blocking") {
		t.Fatalf("event %s: %s", r.Event, r.Body)
	}
}

// Only the verify step may fail its job without failing it: the first call's
// failure still does.
func TestAgentReviewOnlyTheVerifyStepMayFail(t *testing.T) {
	job := readWorkflow(t, "agent-review.yml").Jobs["oneshot"]
	for _, s := range job.Steps {
		soft := s.Soft != nil && s.Soft != false
		if want := s.Name == verifyStep; soft != want {
			t.Errorf("step %q: continue-on-error is %v, want %v", s.Name, s.Soft, want)
		}
	}
}

func TestAgentReviewVerifyHasRoomToFinishAndStillStops(t *testing.T) {
	job := readWorkflow(t, "agent-review.yml").Jobs["oneshot"]
	i := stepNamed(job.Steps, verifyStep)
	if i < 0 {
		t.Fatalf("job oneshot has no step %q", verifyStep)
	}
	s := job.Steps[i]
	args, _ := s.With["claude_args"].(string)
	m := regexp.MustCompile(`--max-turns (\d+)`).FindStringSubmatch(args)
	if m == nil {
		t.Fatalf("no --max-turns in %q", args)
	}
	if n, _ := strconv.Atoi(m[1]); n < 40 {
		t.Errorf("verify may take %d turns, want 40", n)
	}
	// A hang must stop the step, not the job: a job that times out keeps nothing.
	if s.Timeout <= 0 || s.Timeout >= job.Timeout {
		t.Errorf("verify step timeout %d minutes, want one under the job's %d", s.Timeout, job.Timeout)
	}
}

// The Keep the findings step, run for real, with what the verify step left.
func TestAgentReviewKeepsTheFindingsWhateverVerifyLeft(t *testing.T) {
	cases := []struct {
		name, toVerify, outcome, verified string
		kept                              int
		warns                             bool
	}{
		{"verify refuted it", `[{"index":0}]`, "success", refuted, 0, false},
		{"verify settled nothing", `[{"index":0}]`, "success", `{"summary":"v","results":[]}`, 1, false},
		{"failed with no answer", `[{"index":0}]`, "failure", "", 1, true},
		{"failed with an answer", `[{"index":0}]`, "failure", refuted, 1, true},
		{"failed with half an answer", `[{"index":0}]`, "failure", `{"results":[{"ind`, 1, true},
		{"cancelled", `[{"index":0}]`, "cancelled", refuted, 1, true},
		{"no answer", `[{"index":0}]`, "success", "", 1, true},
		{"not JSON", `[{"index":0}]`, "success", "Reached max turns", 1, true},
		{"not an object", `[{"index":0}]`, "success", `"refuted"`, 1, true},
		{"results not a list", `[{"index":0}]`, "success", `{"results":"refuted"}`, 1, true},
		{"two answers", `[{"index":0}]`, "success", refuted + refuted, 1, true},
		{"nothing to verify", `[]`, "skipped", "", 1, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ws := jobWorkspace{root: t.TempDir(), temp: t.TempDir()}
			ws.checkout = ws.root
			script, err := os.ReadFile("agent-review.sh")
			if err != nil {
				t.Fatal(err)
			}
			oneshot := unsureOne
			if c.toVerify == `[]` {
				oneshot = strings.Replace(oneshot, `"verify":true`, `"verify":false`, 1)
			}
			writeFiles(t, ws.temp, map[string]string{
				"agent-review.sh":      string(script),
				"oneshot/oneshot.json": oneshot,
				"oneshot/result.json":  `{}`,
			})
			ws.run(t, "oneshot", keepStep, "PART=oneshot", "TO_VERIFY="+c.toVerify,
				"VERIFY_OUTCOME="+c.outcome, "VERIFIED="+c.verified)
			b, err := os.ReadFile(filepath.Join(ws.temp, "lens", "oneshot.json"))
			if err != nil {
				t.Fatal(err)
			}
			var got struct{ Findings []map[string]any }
			if err := json.Unmarshal(b, &got); err != nil {
				t.Fatalf("%v: %s", err, b)
			}
			if len(got.Findings) != c.kept {
				t.Errorf("kept %d finding(s), want %d: %s", len(got.Findings), c.kept, b)
			}
			if slices.ContainsFunc(got.Findings, func(f map[string]any) bool { return f["severity"] != "blocking" }) {
				t.Errorf("a finding no longer blocks: %s", b)
			}
			summary, err := os.ReadFile(filepath.Join(ws.temp, "summary"))
			if err != nil {
				t.Fatal(err)
			}
			if warned := strings.Contains(string(summary), notChecked); warned != c.warns {
				t.Errorf("summary says %q: %v, want %v\n%s", notChecked, warned, c.warns, summary)
			}
		})
	}
}
