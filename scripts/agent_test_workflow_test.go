package scripts

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// agent-test (#3944, ADR-3944) runs a pull request's code and a model in one
// workflow. What keeps them apart is the shape of the file, so the shape is
// held here: which job holds which key, and that no step holds one next to the
// pull request's code.

type testStep struct {
	Name string         `yaml:"name"`
	ID   string         `yaml:"id"`
	If   string         `yaml:"if"`
	Uses string         `yaml:"uses"`
	Run  string         `yaml:"run"`
	Env  map[string]any `yaml:"env"`
	With map[string]any `yaml:"with"`
}

type testJob struct {
	Name        string            `yaml:"name"`
	If          string            `yaml:"if"`
	Permissions map[string]string `yaml:"permissions"`
	Env         map[string]string `yaml:"env"`
	Outputs     map[string]string `yaml:"outputs"`
	Steps       []testStep        `yaml:"steps"`
}

type testWorkflow struct {
	On          map[string]struct{ Types []string } `yaml:"on"`
	Permissions map[string]string                   `yaml:"permissions"`
	Env         map[string]string                   `yaml:"env"`
	Jobs        map[string]testJob                  `yaml:"jobs"`
}

func readAgentTest(t *testing.T) (testWorkflow, map[string]string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "agent-test.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf testWorkflow
	if err := yaml.Unmarshal(b, &wf); err != nil {
		t.Fatal(err)
	}
	// Each job as text, to look for a word anywhere in it.
	var raw struct {
		Jobs map[string]yaml.Node `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	text := map[string]string{}
	for name, node := range raw.Jobs {
		out, err := yaml.Marshal(&node)
		if err != nil {
			t.Fatal(err)
		}
		text[name] = string(out)
	}
	return wf, text
}

func TestAgentTestStartsOnlyOnItsLabelInThisRepo(t *testing.T) {
	wf, _ := readAgentTest(t)
	if len(wf.On) != 1 || !slices.Equal(wf.On["pull_request"].Types, []string{"labeled"}) {
		t.Fatalf("agent-test starts on %v, want pull_request labeled and nothing else", wf.On)
	}
	for _, want := range []string{"vars.AGENT_CI_ENABLED == 'true'", "github.event.label.name == 'run:agent-test'", "github.event.pull_request.head.repo.full_name == github.repository"} {
		if !strings.Contains(wf.Jobs["plan"].If, want) {
			t.Errorf("the plan job does not check %s", want)
		}
	}
	// Every other job waits for the plan's answer, so a refused label starts
	// no build, no lab and no agent.
	for name, want := range map[string]string{
		"build": "decision == 'run'", "try": "decision == 'run'", "post": "decision != 'refuse'", "private": "needs.try.outputs.out != ''",
	} {
		if !strings.Contains(wf.Jobs[name].If, want) {
			t.Errorf("job %s runs without %s: %q", name, want, wf.Jobs[name].If)
		}
	}
	// A check named like a required one would answer for it.
	for name, job := range wf.Jobs {
		if !strings.HasPrefix(job.Name, "agent-test "+name) {
			t.Errorf("job %s shows up as the check %q, want agent-test %s", name, job.Name, name)
		}
	}
	if len(wf.Jobs) != 5 {
		t.Errorf("agent-test has %d jobs; hold the new one to these rules too", len(wf.Jobs))
	}
}

// The job that runs the PR's build steps, with the internet, holds nothing.
func TestAgentTestBuildJobHoldsNothing(t *testing.T) {
	wf, text := readAgentTest(t)
	job := wf.Jobs["build"]
	if job.Permissions == nil || len(job.Permissions) != 0 {
		t.Errorf("the build job has permissions %v, want {}", job.Permissions)
	}
	if len(wf.Permissions) != 0 {
		t.Errorf("the workflow has permissions %v, want {}", wf.Permissions)
	}
	if regexp.MustCompile(`secrets\.|vars\.|github\.token|GITHUB_TOKEN|GH_TOKEN|actions/cache|actions/checkout|setup-`).MatchString(text["build"]) {
		t.Error("the build job names a secret, a token, a cache or a checkout that keeps credentials")
	}
	for k, v := range wf.Env {
		if strings.Contains(v, "secrets.") {
			t.Errorf("the workflow gives every job %s=%s", k, v)
		}
	}
}

// besideThePR says whether a step runs the PR's app.
func besideThePR(s testStep) bool {
	return regexp.MustCompile(`agenttest\.mjs (look|play|base)\b`).MatchString(s.Run)
}

func TestAgentTestGivesTheModelsTokenOnlyToTheStepsThatAsk(t *testing.T) {
	wf, text := readAgentTest(t)
	asks, plays := 0, 0
	for _, s := range wf.Jobs["try"].Steps {
		ask := regexp.MustCompile(`^node web/e2e/agenttest\.mjs ask (plan|review|opinions)$`).MatchString(strings.TrimSpace(s.Run))
		_, holds := s.Env["CLAUDE_CODE_OAUTH_TOKEN"]
		if ask != holds {
			t.Errorf("step %q: asks the model %v, holds its token %v", s.Name, ask, holds)
		}
		if ask {
			asks++
		}
		if besideThePR(s) {
			plays++
			if len(s.Env) != 0 {
				t.Errorf("step %q runs the PR's app with %v set", s.Name, s.Env)
			}
		}
	}
	if asks == 0 || plays == 0 {
		t.Fatalf("found %d steps that ask and %d that play", asks, plays)
	}
	job := wf.Jobs["try"]
	if len(job.Permissions) != 1 || job.Permissions["contents"] != "read" {
		t.Errorf("the try job has permissions %v, want contents: read", job.Permissions)
	}
	if n := strings.Count(text["try"], "secrets."); n != asks {
		t.Errorf("the try job names a secret %d times, want once for each of its %d asks", n, asks)
	}
	if regexp.MustCompile(`GH_TOKEN|github\.token|APP_PRIVATE_KEY|actions/cache|cache: (pnpm|true)`).MatchString(text["try"]) {
		t.Error("the try job holds a GitHub token, or reads a cache a pull request can write")
	}
	for name, body := range text {
		if name != "try" && strings.Contains(body, "CLAUDE_CODE_OAUTH_TOKEN") {
			t.Errorf("job %s names the model's token", name)
		}
	}
}

// Every script but the build's own steps comes from the default branch.
func TestAgentTestChecksOutOnlyTheDefaultBranch(t *testing.T) {
	wf, _ := readAgentTest(t)
	for name, job := range wf.Jobs {
		for _, s := range job.Steps {
			if strings.HasPrefix(s.Uses, "actions/checkout@") {
				if ref, _ := s.With["ref"].(string); ref != "${{ github.event.repository.default_branch }}" {
					t.Errorf("job %s checks out %q", name, ref)
				}
				if keep := s.With["persist-credentials"]; name != "post" && keep != false {
					t.Errorf("job %s keeps the checkout's credentials", name)
				}
			}
			// By number: a name could be taken by the job that runs the PR's code.
			if strings.HasPrefix(s.Uses, "actions/download-artifact@") {
				if ids, _ := s.With["artifact-ids"].(string); ids == "" || s.With["name"] != nil || s.With["pattern"] != nil {
					t.Errorf("job %s takes an artifact by name: %v", name, s.With)
				}
			}
			// Untrusted text reaches a shell through env only.
			if regexp.MustCompile(`\$\{\{[^}]*(\.title|\.body|head\.ref|head\.label|sender)`).MatchString(s.Run) {
				t.Errorf("job %s, step %q puts the PR's text into its script", name, s.Name)
			}
		}
	}
}

// Nothing public says whether the sealed report held something: the job that
// opens it prints one line and never fails over it.
func TestAgentTestPrivateJobReadsTheSameWhateverItFinds(t *testing.T) {
	wf, text := readAgentTest(t)
	steps := wf.Jobs["private"].Steps
	last := steps[len(steps)-1]
	for _, want := range []string{"} >/dev/null 2>&1 || true", `echo "agent-test: the sealed report is handled"`} {
		if !strings.Contains(last.Run, want) {
			t.Errorf("the last step of the private job lost %q", want)
		}
	}
	if strings.Contains(text["private"], "upload-artifact") || strings.Contains(text["private"], "GITHUB_STEP_SUMMARY") {
		t.Error("the private job leaves something public behind")
	}
	for name, body := range text {
		if name != "private" && strings.Contains(body, "SEAL_PRIVATE_KEY") {
			t.Errorf("job %s names the private sealing key", name)
		}
	}
}

// agent-test is a comment and nothing more: it starts no fix and sets no
// check, and the two workflows it sits beside do not know it.
func TestAgentTestTouchesNoCheckAndNoFix(t *testing.T) {
	wf, text := readAgentTest(t)
	for name, body := range text {
		if regexp.MustCompile(`check-runs|statuses/|pr review|/reviews|permission-(checks|statuses|workflows)`).MatchString(body) {
			t.Errorf("job %s sets a check or a review", name)
		}
	}
	for _, s := range wf.Jobs["post"].Steps {
		for k := range s.With {
			if strings.HasPrefix(k, "permission-") && k != "permission-contents" && k != "permission-pull-requests" {
				t.Errorf("the post job asks for %s", k)
			}
		}
	}
	for _, f := range []string{"agent-review.yml", "agent-fix.yml"} {
		b, err := os.ReadFile(filepath.Join("..", ".github", "workflows", f))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "agent-test") {
			t.Errorf("%s names agent-test", f)
		}
	}
}
