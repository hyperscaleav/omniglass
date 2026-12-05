package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/lab"
)

// The script-only flags of lab run (#1197) exist for the demo pipeline's
// recorders and the probe, and stay out of a learner's help.
func TestLabRunScriptFlagsAreHidden(t *testing.T) {
	cmd := newLabRunCmd("test", "")
	for _, name := range []string{"project", "ephemeral", "ready-file", "while-pid", "no-outpost"} {
		f := cmd.Flags().Lookup(name)
		if f == nil {
			t.Errorf("lab run has no --%s", name)
			continue
		}
		if !f.Hidden {
			t.Errorf("--%s shows in a learner's help", name)
		}
	}
	if strings.Contains(cmd.UsageString(), "ready-file") {
		t.Error("the usage names --ready-file")
	}
	// A scale lab's proving knobs are for the integration tests, not a
	// learner's help, and the induced refusal is off unless asked (#1698).
	for _, name := range []string{"host-memory", "ready-timeout", "induce-unregistered", "health-history", "sim-clock-offset"} {
		f := cmd.Flags().Lookup(name)
		if f == nil {
			t.Errorf("lab run has no --%s", name)
			continue
		}
		if !f.Hidden {
			t.Errorf("--%s shows in a learner's help", name)
		}
	}
	for _, name := range []string{"induce-unregistered", "health-history"} {
		if f := cmd.Flags().Lookup(name); f != nil && f.DefValue != "false" {
			t.Errorf("--%s defaults to %s, want off", name, f.DefValue)
		}
	}
}

// Every walkthrough's setup, as the lab guide lists it for a learner, is a
// command this CLI has, with every flag it names: the guide never teaches a
// command that does not run.
func TestWalkthroughSetupCommandsAreRealCommands(t *testing.T) {
	b, err := lab.FactsJSON(os.DirFS("../../web/e2e/walkthroughs"))
	if err != nil {
		t.Fatal(err)
	}
	var facts lab.Facts
	if err := json.Unmarshal(b, &facts); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, w := range facts.Walkthroughs {
		for _, line := range w.Setup {
			n++
			words := strings.Fields(line)
			cmd, rest, err := newRoot("test", "").Find(words[1:])
			if err != nil || cmd.Name() != "create" {
				t.Errorf("%s: %q is not a command: %v", w.ID, line, err)
				continue
			}
			for _, word := range rest {
				if name, ok := strings.CutPrefix(word, "--"); ok && cmd.Flags().Lookup(name) == nil {
					t.Errorf("%s: %q names --%s, which %s lacks", w.ID, line, name, cmd.CommandPath())
				}
			}
		}
	}
	if n == 0 {
		t.Fatal("no walkthrough has a setup to check (set-up-monitoring stages bay-2-display)")
	}
}

// The lab's outpost runs a command this binary has, with every flag it names
// (#1273 added --probe-every to both): a learner's lab and a script's.
func TestLabOutpostCommandIsARealCommand(t *testing.T) {
	for _, ephemeral := range []bool{false, true} {
		s, err := lab.Plan(lab.Options{Image: "omniglass:dev", Project: "check", Port: lab.DefaultPort,
			OutpostToken: "tok", OutpostTokenHash: "abc", Ephemeral: ephemeral})
		if err != nil {
			t.Fatal(err)
		}
		cmd, rest, err := newRoot("test", "").Find(s.Outpost.Cmd)
		if err != nil || cmd.CommandPath() != "omniglass outpost run" {
			t.Fatalf("lab outpost %v is not outpost run: %v", s.Outpost.Cmd, err)
		}
		for _, word := range rest {
			if name, ok := strings.CutPrefix(word, "--"); ok && cmd.Flags().Lookup(name) == nil {
				t.Errorf("the lab's outpost passes --%s, which outpost run lacks", name)
			}
		}
	}
}

// A scale lab scenario's --plan (#1553) prints the resolved plan and starts
// nothing: no Docker is needed, so this runs anywhere.
func TestLabRunScenarioPlan(t *testing.T) {
	for size, sites := range map[string]string{"100": "3", "1000": "18", "3000": "30"} {
		var out strings.Builder
		root := newRoot("test", "")
		root.SetOut(&out)
		root.SetErr(&out)
		root.SetArgs([]string{"lab", "run", "--scenario", "corporate", "--systems", size, "--plan"})
		if err := root.Execute(); err != nil {
			t.Fatalf("--systems %s: %v", size, err)
		}
		for _, want := range []string{"scenario corporate (Corporate): " + size + " systems", "across " + sites + " sites",
			"ARCHETYPE", "regional-01", "huddle-room", "PRODUCT"} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("--systems %s: the plan lacks %q:\n%s", size, want, out.String())
			}
		}
	}
}

// The university's --plan (#3052) resolves at the learner's size with no
// --systems (the main campus, a satellite and a station, with its own campus
// scene) and at 1,000,
// printing its refresh wave; another scenario's scene is refused.
func TestLabRunUniversityPlan(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{[]string{"--scenario", "university", "--plan"}, []string{"scenario university (University): 20 systems", "across 3 sites", "REFRESH WAVE", "main ", "satellite-01", "station-01"}},
		{[]string{"--scenario", "university", "--systems", "1000", "--plan"}, []string{"1000 systems", "across 9 sites", "satellite-04", "station-04", "REFRESH WAVE"}},
	} {
		var out strings.Builder
		root := newRoot("test", "")
		root.SetOut(&out)
		root.SetErr(&out)
		root.SetArgs(append([]string{"lab", "run"}, tc.args...))
		if err := root.Execute(); err != nil {
			t.Fatalf("lab run %v: %v", tc.args, err)
		}
		for _, want := range tc.want {
			if !strings.Contains(out.String(), want) {
				t.Errorf("lab run %v: the plan lacks %q:\n%s", tc.args, want, out.String())
			}
		}
	}
	root := newRoot("test", "")
	root.SetOut(&strings.Builder{})
	root.SetErr(&strings.Builder{})
	root.SetArgs([]string{"lab", "run", "--scenario", "university", "--scene", "training", "--plan"})
	if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "layers onto the corporate scenario") {
		t.Errorf("the training scene on the university: %v, want a refusal", err)
	}
}

// The forced host memory a scale lab plans against reads as binary sizes.
func TestParseByteSizeReadsBinarySuffixes(t *testing.T) {
	for in, want := range map[string]int64{
		"": 0, "1024": 1024, "2k": 2 << 10, "512m": 512 << 20, "2g": 2 << 30, "12G": 12 << 30,
	} {
		got, err := parseByteSize(in)
		if err != nil || got != want {
			t.Errorf("parseByteSize(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"banana", "-1g", "g", "2t"} {
		if _, err := parseByteSize(in); err == nil {
			t.Errorf("parseByteSize(%q) read as a size", in)
		}
	}
}

// A scale lab scenario at a size it cannot take, or with a forced host memory
// that is no size, refuses with what to do before it starts anything; the
// size knob on a seeded fleet is refused too. With no size it is the
// learner's lab at the default size (TestLabRunDefaultsToTheCorporateWorldWithTheTrainingScene).
func TestLabRunScenarioRefusals(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--scenario", "corporate", "--systems", "100", "--host-memory", "banana"}, "--host-memory"},
		{[]string{"--scenario", "corporate", "--systems", "-3", "--plan"}, "out of range"},
		{[]string{"--scenario", "corporate", "--systems", "2", "--plan"}, "ask for 3 to 10000"},
		{[]string{"--scenario", "empty", "--systems", "100"}, `"empty" is an empty install`},
		{[]string{"--scenario", "empty", "--keep"}, `--keep keeps a scale lab scenario's data`},
		{[]string{"--scenario", "corporate", "--systems", "20", "--keep", "--ephemeral"}, "--keep and --ephemeral"},
		{[]string{"--scenario", "nope", "--plan"}, `unknown scenario "nope" (known: corporate`},
		// The names the hand-seeded dev fleet carried are gone, not aliased
		// (#2935): each is refused naming the scenarios that exist.
		{[]string{"--scenario", "dev"}, `unknown scenario "dev" (known: corporate`},
		{[]string{"--scenario", "dev", "--systems", "100"}, "dev, large, degraded, storm retired"},
		{[]string{"--scenario", "large", "--plan"}, `unknown scenario "large"`},
		{[]string{"--scenario", "degraded"}, `unknown scenario "degraded"`},
		{[]string{"--scenario", "storm"}, `unknown scenario "storm"`},
		{[]string{"--scenario", "empty", "--scene", "training"}, "--scene layers a scene onto a scale lab scenario's world"},
		{[]string{"--scenario", "corporate", "--systems", "20", "--scene", "nope"}, `no scene of that name: "nope" (known: campus, training)`},
		{[]string{"--scenario", "corporate", "--systems", "20", "--plan", "--scene", "nope"}, `no scene of that name: "nope" (known: campus, training)`},
		{[]string{"--scenario", "empty", "--induce-unregistered"}, "--induce-unregistered is a scale lab's"},
		{[]string{"--scenario", "empty", "--sim-clock-offset", "36h"}, "--sim-clock-offset moves a scale lab's calendar"},
		{[]string{"--scenario", "empty", "--health-history"}, "--health-history seeds a scale scenario's storyline"},
		{[]string{"--scenario", "empty", "--omnibot-key-env", "OMNIGLASS_TEST_NO_SUCH_KEY"}, "OMNIGLASS_TEST_NO_SUCH_KEY is not set"},
		{[]string{"--scenario", "empty", "--omnibot-replay", "nope"}, "omnibot recordings: campus, corporate-outage, default"},
		{[]string{"--scenario", "corporate", "--systems", "20", "--omnibot-replay", "nope"}, "omnibot recordings: campus, corporate-outage, default"},
		{[]string{"--scenario", "corporate", "--systems", "20", "--omnibot-key-env", "OMNIGLASS_TEST_NO_SUCH_KEY"}, "OMNIGLASS_TEST_NO_SUCH_KEY is not set"},
	} {
		root := newRoot("test", "")
		var out strings.Builder
		root.SetOut(&out)
		root.SetErr(&out)
		root.SetArgs(append([]string{"lab", "run"}, tc.args...))
		err := root.Execute()
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("lab run %v = %v, want an error containing %q", tc.args, err, tc.want)
		}
	}
}

// A scale lab's --plan ends with its preflight (#1554): the estimate, what
// the Docker host can spare, and the decision bring-up would make, a refusal
// naming the largest size that fits; without a Docker host, the estimate
// alone. It starts nothing either way.
func TestLabRunScenarioPlanPreflight(t *testing.T) {
	host := func(_ context.Context, forced int64) (lab.HostResources, error) {
		mem := int64(32 << 30)
		if forced > 0 {
			mem = forced
		}
		return lab.HostResources{MemBytes: mem, CPUs: 12}, nil
	}
	plan := func(t *testing.T, systems int, mem string, readHost hostReader) string {
		t.Helper()
		var out strings.Builder
		if err := runLab(context.Background(), &out, "test", labFlags{scenario: "corporate", systems: systems, plan: true,
			scale: labScale{hostMemory: mem}, readHost: readHost}); err != nil {
			t.Fatal(err)
		}
		return out.String()[strings.Index(out.String(), "\nPreflight"):]
	}
	need := lab.MeasuredCost.Estimate(18, 3164)
	for name, tc := range map[string]struct {
		systems  int
		mem      string
		readHost hostReader
		want     []string
	}{
		"fits": {1000, "", host, []string{
			fmt.Sprintf("Preflight: about %s of memory and %.1f cores (the server and Postgres, an outpost for each of 18 sites, 3164 simulated components)",
				lab.FormatMiB(need.MemMiB), need.CPU),
			fmt.Sprintf("Postgres's shared buffers, sized to this host and fleet, come to 8.0 GiB: about %s in all.", lab.FormatMiB(need.MemMiB+8<<10)),
			"This Docker host can spare 25.6 GiB and 9.6 cores (80% of its 32.0 GiB and 12 cores)", "Decision: fits."}},
		// The corporate 3,000 runs on a 12 GB laptop: the buffers take what
		// the fleet leaves spare rather than a quarter of the host.
		"3,000 on a laptop": {3000, "12g", host, []string{"Decision: fits."}},
		"refused": {3000, "4g", host, []string{"Decision: refused. A scale lab of 3000 systems (30 sites, 9218 simulated components)",
			"this Docker host has 4.0 GiB and 12 cores", ", the largest that fits"}},
		"none fits": {100, "64m", host, []string{"Decision: refused.", "Not even the smallest size fits", "the smallest scale lab, --systems 3"}},
		"no docker": {100, "", func(context.Context, int64) (lab.HostResources, error) {
			return lab.HostResources{}, errors.New("no daemon")
		},
			[]string{"Preflight: about ", "No decision: no daemon"}},
	} {
		t.Run(name, func(t *testing.T) {
			out := plan(t, tc.systems, tc.mem, tc.readHost)
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Errorf("the plan lacks %q:\n%s", want, out)
				}
			}
		})
	}
	// The size a refusal names is the largest that fits: it fits, and the
	// next does not.
	refusal := plan(t, 3000, "4g", host)
	var largest int
	if _, err := fmt.Sscanf(refusal[strings.Index(refusal, "run --systems "):], "run --systems %d,", &largest); err != nil {
		t.Fatalf("no size named: %v\n%s", err, refusal)
	}
	if out := plan(t, largest, "4g", host); !strings.Contains(out, "Decision: fits.") {
		t.Errorf("the named --systems %d does not fit:\n%s", largest, out)
	}
	if out := plan(t, largest+1, "4g", host); !strings.Contains(out, "Decision: refused.") {
		t.Errorf("--systems %d, one past the named size, fits:\n%s", largest+1, out)
	}
}

// One world (#2933, ADR-2863): `lab run` with no flags plans the corporate
// scenario at 20 systems with the training scene, a lab the learner keeps in
// their own project, an outpost per site. --systems makes a scale lab as
// before: throwaway unless --keep, in the scale lab's project, with no scene.
// The run is captured, so no Docker is needed.
func TestLabRunDefaultsToTheCorporateWorldWithTheTrainingScene(t *testing.T) {
	cmd := newLabRunCmd("test", "")
	defaults := labFlags{}
	for name, into := range map[string]*string{"scenario": &defaults.scenario, "project": &defaults.project, "listen": &defaults.listen, "scene": &defaults.scene} {
		*into = cmd.Flags().Lookup(name).DefValue
	}
	if defaults.scenario != "corporate" || cmd.Flags().Lookup("systems").DefValue != "0" {
		t.Fatalf("lab run defaults to scenario %q, systems %s; want corporate, sized by the default", defaults.scenario, cmd.Flags().Lookup("systems").DefValue)
	}
	var got lab.Config
	var out strings.Builder
	defaults.start = func(_ context.Context, _ io.Writer, cfg lab.Config) error { got = cfg; return nil }
	if err := runLab(context.Background(), &out, "test", defaults); err != nil {
		t.Fatal(err)
	}
	if got.Scenario != "corporate" || got.Systems != 20 || got.Scene != "training" || !got.Learner {
		t.Errorf("a bare lab run plans scenario %q at %d systems, scene %q, learner %v; want corporate at 20 with training", got.Scenario, got.Systems, got.Scene, got.Learner)
	}
	if got.Ephemeral || got.Project != lab.DefaultProject || len(got.SiteOutposts) != 3 || got.ScaleRun == nil {
		t.Errorf("a bare lab run: ephemeral %v, project %q, %d site outposts; want the learner's kept lab in %s, an outpost per site",
			got.Ephemeral, got.Project, len(got.SiteOutposts), lab.DefaultProject)
	}
	if !strings.Contains(out.String(), "Starting your omniglass lab") {
		t.Errorf("a bare lab run does not greet a learner:\n%s", out.String())
	}
	// A script's lab (web/e2e/lib/lab.sh) asks for the default world and is
	// throwaway: the same world and scene, its data gone with it.
	got = lab.Config{}
	script := defaults
	script.project, script.script = "ogwalk-1-ab", labScript{ephemeral: true}
	if err := runLab(context.Background(), io.Discard, "test", script); err != nil {
		t.Fatal(err)
	}
	if !got.Ephemeral || got.Scene != "training" || got.Systems != 20 || got.Project != "ogwalk-1-ab" {
		t.Errorf("a script's default lab: ephemeral %v, scene %q, %d systems, project %q", got.Ephemeral, got.Scene, got.Systems, got.Project)
	}
	// A script's throwaway lab runs at the walkthrough cadence its recordings
	// are timed to, as the dev lab's did; the learner's kept lab at the lab's.
	if c, err := lab.LookupCadence(got.Cadence, got.Ephemeral); err != nil || c.Name != lab.CadenceWalkthrough {
		t.Errorf("a script's default lab runs cadence %q (%v), want %s", got.Cadence, err, lab.CadenceWalkthrough)
	}
	// A sized lab is a scale lab, as before: bare, throwaway, its own project.
	got = lab.Config{}
	sized := defaults
	sized.systems = 20
	if err := runLab(context.Background(), io.Discard, "test", sized); err != nil {
		t.Fatal(err)
	}
	if got.Learner || got.Scene != "" || !got.Ephemeral || got.Project != lab.ScaleProject {
		t.Errorf("--systems 20: learner %v, scene %q, ephemeral %v, project %q; want a bare throwaway scale lab", got.Learner, got.Scene, got.Ephemeral, got.Project)
	}
	// The plan prints at the default size too.
	out.Reset()
	planned := defaults
	planned.plan = true
	planned.readHost = func(context.Context, int64) (lab.HostResources, error) {
		return lab.HostResources{}, errors.New("no daemon")
	}
	if err := runLab(context.Background(), &out, "test", planned); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "scenario corporate (Corporate): 20 systems") {
		t.Errorf("a bare --plan:\n%s", out.String())
	}
}

// --keep (#1633) makes a scale lab one that keeps its data: the run is not
// throwaway, and --fresh, which the scale path used to drop, reaches the run.
// Without --keep a scale lab stays throwaway. The run is captured, so no
// Docker is needed.
func TestLabRunScaleKeepReachesTheRunConfig(t *testing.T) {
	for _, tc := range []struct {
		keep, fresh   bool
		wantEphemeral bool
	}{
		{keep: false, fresh: false, wantEphemeral: true},
		{keep: true, fresh: true, wantEphemeral: false},
		{keep: true, fresh: false, wantEphemeral: false},
	} {
		var got lab.Config
		var out strings.Builder
		err := runLab(context.Background(), &out, "test", labFlags{scenario: "corporate", systems: 20, keep: tc.keep, fresh: tc.fresh,
			project: lab.DefaultProject, listen: lab.DefaultListen, port: lab.DefaultPort,
			start: func(_ context.Context, _ io.Writer, cfg lab.Config) error { got = cfg; return nil }})
		if err != nil {
			t.Fatalf("keep %v fresh %v: %v", tc.keep, tc.fresh, err)
		}
		if got.Ephemeral != tc.wantEphemeral || got.Fresh != tc.fresh {
			t.Errorf("keep %v fresh %v: run config Ephemeral %v Fresh %v, want Ephemeral %v Fresh %v",
				tc.keep, tc.fresh, got.Ephemeral, got.Fresh, tc.wantEphemeral, tc.fresh)
		}
		if got.Project != lab.ScaleProject || got.ScaleRun == nil || len(got.SiteOutposts) == 0 {
			t.Errorf("keep %v: project %q, scale run %v, %d site outposts; want the scale lab's own project and its outposts",
				tc.keep, got.Project, got.ScaleRun != nil, len(got.SiteOutposts))
		}
	}
}

// A scale lab forwards the shell's settings variables to its server as a
// seeded lab does (#2223), and names them on its start line. The run is
// captured, so no Docker is needed.
func TestLabRunScaleForwardsSettingsEnv(t *testing.T) {
	t.Setenv("OMNIGLASS_SETTING__ASSISTANT__MODEL", "openai.gpt-oss-20b-1:0")
	var got lab.Config
	var out strings.Builder
	err := runLab(context.Background(), &out, "test", labFlags{scenario: "corporate", systems: 20,
		project: lab.DefaultProject, listen: lab.DefaultListen, port: lab.DefaultPort,
		start: func(_ context.Context, _ io.Writer, cfg lab.Config) error { got = cfg; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got.ServerEnv, "OMNIGLASS_SETTING__ASSISTANT__MODEL=openai.gpt-oss-20b-1:0") {
		t.Errorf("scale run ServerEnv = %q, want the shell's settings variable", got.ServerEnv)
	}
	if !strings.Contains(out.String(), "OMNIGLASS_SETTING__ASSISTANT__MODEL") || strings.Contains(out.String(), "gpt-oss") {
		t.Errorf("start line should name the variable and not its value:\n%s", out.String())
	}
}

// A scale lab run with --omnibot-key-env reads the key from the host and
// hands it to the plan (#2298), as a seeded lab run does. The run is
// captured, so no Docker is needed.
func TestLabRunScaleTakesOmnibotKey(t *testing.T) {
	t.Setenv("OMNIGLASS_TEST_LAB_MODEL_KEY", "ghp-scale-key")
	var got lab.Config
	var out strings.Builder
	err := runLab(context.Background(), &out, "test", labFlags{scenario: "corporate", systems: 20,
		project: lab.DefaultProject, listen: lab.DefaultListen, port: lab.DefaultPort, omnibotKeyEnv: "OMNIGLASS_TEST_LAB_MODEL_KEY",
		start: func(_ context.Context, _ io.Writer, cfg lab.Config) error { got = cfg; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	if got.OmnibotKey != "ghp-scale-key" {
		t.Errorf("scale run OmnibotKey = %q, want the host's key", got.OmnibotKey)
	}
	if strings.Contains(out.String(), "ghp-scale-key") {
		t.Errorf("the start line printed the key:\n%s", out.String())
	}
}

// A release binary's lab runs the image its release was built with, pulled by
// the digest stamped into the binary (#1257); one with no digest is refused
// before anything starts, naming --image. The run is captured, so no Docker
// is needed.
func TestLabRunReleasePullsByStampedDigest(t *testing.T) {
	const digest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	run := func(digest string) (lab.Config, bool, error) {
		var got lab.Config
		started := false
		var out strings.Builder
		err := runLab(context.Background(), &out, "0.4.1", labFlags{scenario: "corporate", systems: 20, imageDigest: digest,
			project: lab.DefaultProject, listen: lab.DefaultListen, port: lab.DefaultPort,
			start: func(_ context.Context, _ io.Writer, cfg lab.Config) error { got, started = cfg, true; return nil }})
		return got, started, err
	}
	got, _, err := run(digest)
	if err != nil {
		t.Fatal(err)
	}
	if want := lab.ReleaseRepo + "@" + digest; got.Image.Ref != want || got.Options.Image != want {
		t.Errorf("image %q (options %q), want %q", got.Image.Ref, got.Options.Image, want)
	}
	_, started, err := run("")
	if err == nil || !strings.Contains(err.Error(), "--image") || started {
		t.Errorf("no digest: started %v, err %v; want a refusal naming --image before anything starts", started, err)
	}
}

// A lab's server takes the host's settings variables (#2223): only the
// OMNIGLASS_SETTING__ ones, in name order, and a variable the server would
// refuse at boot stops the run here, naming it and never its value.
func TestLabSettingsEnvForwardsOnlySettings(t *testing.T) {
	got, err := labServerEnv([]string{
		"PATH=/usr/bin",
		"OMNIGLASS_SETTING__ASSISTANT__MODEL=openai.gpt-oss-20b-1:0",
		"OMNIGLASS_TEST_MODEL_KEY=sk-test",
		"OMNIGLASS_SETTING__ASSISTANT__BASE_URL=https://bedrock-runtime.us-west-2.amazonaws.com/openai/v1",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"OMNIGLASS_SETTING__ASSISTANT__BASE_URL=https://bedrock-runtime.us-west-2.amazonaws.com/openai/v1",
		"OMNIGLASS_SETTING__ASSISTANT__MODEL=openai.gpt-oss-20b-1:0",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("forwarded %q, want %q", got, want)
	}
	if names := labServerEnvNames(got); strings.Join(names, ",") != "OMNIGLASS_SETTING__ASSISTANT__BASE_URL,OMNIGLASS_SETTING__ASSISTANT__MODEL" {
		t.Fatalf("names %q", names)
	}
	_, err = labServerEnv([]string{"OMNIGLASS_SETTING__RETENTION__METRIC_DAYS=soon-secret"})
	if err == nil || !strings.Contains(err.Error(), "OMNIGLASS_SETTING__RETENTION__METRIC_DAYS") {
		t.Fatalf("a value that does not parse: err = %v, want one naming the variable", err)
	}
	if strings.Contains(err.Error(), "soon-secret") {
		t.Fatalf("the refusal quotes the value: %v", err)
	}
	if _, err := labServerEnv([]string{"OMNIGLASS_SETTING__ASSISTANT__NOPE=x"}); err == nil {
		t.Fatal("a variable naming no setting is forwarded")
	}
	if got, err := labServerEnv(nil); err != nil || len(got) != 0 {
		t.Fatalf("no settings variables: %q, %v", got, err)
	}
}

// A lab's server takes the host's env secrets too (#2223), so the Bedrock
// five exported in the shell are the whole setup; a secret whose JSON does
// not parse stops the run naming the variable, never its value.
func TestLabServerEnvForwardsSecrets(t *testing.T) {
	key := `OMNIGLASS_SECRET__BEDROCK_KEY={"type":"api-key","fields":{"key":"sk-b"}}`
	got, err := labServerEnv([]string{
		"OMNIGLASS_SETTING__ASSISTANT__KEY_SECRET=bedrock-key",
		key,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got, key) || len(got) != 2 {
		t.Fatalf("forwarded %q, want the secret and the setting", got)
	}
	_, err = labServerEnv([]string{"OMNIGLASS_SECRET__BEDROCK_KEY=sk-bare"})
	if err == nil || !strings.Contains(err.Error(), "OMNIGLASS_SECRET__BEDROCK_KEY") || strings.Contains(err.Error(), "sk-bare") {
		t.Fatalf("a bare key: err = %v, want a refusal naming the variable alone", err)
	}
}

// A seeded lab run with the Bedrock five exported hands them to its server
// and names them, never their values, on the start line.
func TestLabRunForwardsTheBedrockFive(t *testing.T) {
	for k, v := range map[string]string{
		"OMNIGLASS_SETTING__ASSISTANT__PROVIDER":   "openai",
		"OMNIGLASS_SETTING__ASSISTANT__BASE_URL":   "https://bedrock-runtime.us-west-2.amazonaws.com/openai/v1",
		"OMNIGLASS_SETTING__ASSISTANT__MODEL":      "openai.gpt-oss-20b-1:0",
		"OMNIGLASS_SETTING__ASSISTANT__KEY_SECRET": "bedrock-key",
		"OMNIGLASS_SECRET__BEDROCK_KEY":            `{"type":"api-key","fields":{"key":"sk-bedrock"}}`,
	} {
		t.Setenv(k, v)
	}
	var got lab.Config
	var out strings.Builder
	err := runLab(context.Background(), &out, "test", labFlags{scenario: "corporate", systems: 20,
		project: lab.DefaultProject, listen: lab.DefaultListen, port: lab.DefaultPort,
		start: func(_ context.Context, _ io.Writer, cfg lab.Config) error { got = cfg; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.ServerEnv) != 5 {
		t.Fatalf("ServerEnv = %q, want the five", got.ServerEnv)
	}
	if !strings.Contains(out.String(), "OMNIGLASS_SECRET__BEDROCK_KEY") || strings.Contains(out.String(), "sk-bedrock") {
		t.Errorf("start line should name the secret variable and not its value:\n%s", out.String())
	}
}

// --plan says which of the scenario's health storyline a lab of its size
// tells (#2932): at the learner's 20 systems, the stretches its rooms hold,
// and the size each other one is told from; a size whose plan lacks a room a
// stretch it tells names is refused before anything starts.
func TestLabRunPlanTellsTheStorylineAtItsSize(t *testing.T) {
	noHost := func(context.Context, int64) (lab.HostResources, error) {
		return lab.HostResources{}, errors.New("no daemon")
	}
	var out strings.Builder
	if err := runLab(context.Background(), &out, "test", labFlags{scenario: "corporate", systems: 20, plan: true, readHost: noHost,
		scale: labScale{healthHistory: true}}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Health storyline (--health-history): 2 of 3 stretches at 20 systems", "hq-mr65-59 from 335 systems"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the plan lacks %q:\n%s", want, out.String())
		}
	}
	err := runLab(context.Background(), io.Discard, "test", labFlags{scenario: "corporate", systems: 3, readHost: noHost,
		scale: labScale{healthHistory: true}, start: func(context.Context, io.Writer, lab.Config) error { return nil }})
	if err == nil || !strings.Contains(err.Error(), "hq-mr86-1") {
		t.Fatalf("a 3-system lab with --health-history: %v, want a refusal naming the storyline's missing room", err)
	}
}

// The scale path takes the dev lab's options (#2932, ADR-2863): a throwaway
// corporate lab with no outpost plans none and no pusher, takes platform
// history and single sign-on, and with --scene seeds its scene, waiting on
// neither its planted faults nor its impaired components.
func TestLabRunScaleTakesTheDevLabsOptions(t *testing.T) {
	var got lab.Config
	err := runLab(context.Background(), io.Discard, "test", labFlags{scenario: "corporate", systems: 20,
		project: "omniglass-shots", listen: lab.DefaultListen, port: lab.DefaultPort, scene: "training",
		script: labScript{ephemeral: true, noOutpost: true, platformHistory: true, sso: true},
		start:  func(_ context.Context, _ io.Writer, cfg lab.Config) error { got = cfg; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	if !got.NoOutpost || len(got.SiteOutposts) != 0 || len(got.Pushers) != 0 || !got.PlatformHistory || !got.SSO || got.Scene != "training" || !got.Ephemeral {
		t.Fatalf("run config: no outpost %v, %d site outposts, %d pushers, platform history %v, sso %v, scene %v, ephemeral %v",
			got.NoOutpost, len(got.SiteOutposts), len(got.Pushers), got.PlatformHistory, got.SSO, got.Scene, got.Ephemeral)
	}
	got = lab.Config{}
	if err := runLab(context.Background(), io.Discard, "test", labFlags{scenario: "corporate", systems: 20, scene: "training",
		project: lab.DefaultProject, listen: lab.DefaultListen, port: lab.DefaultPort,
		start: func(_ context.Context, _ io.Writer, cfg lab.Config) error { got = cfg; return nil }}); err != nil {
		t.Fatal(err)
	}
	slices.Sort(got.PlantedFaults)
	slices.Sort(got.Faulted)
	if strings.Join(got.PlantedFaults, ",") != "Panel SNMP,Panel SSH,Panel console" ||
		strings.Join(got.Faulted, ",") != "hq-auditorium-1-amplifier-1,hq-auditorium-1-dsp-1,hq-ds55-1-panel-1" || len(got.SiteOutposts) != 3 {
		t.Fatalf("a corporate lab with its scene waits on planted %v and faulted %v across %d sites", got.PlantedFaults, got.Faulted, len(got.SiteOutposts))
	}
}

// --presentation (#3225) says how the lab's console renders: lab (the default)
// or showcase, the same world with the lab-only surfaces hidden. It reaches the
// run config of a scale lab and of an empty install alike, and a value that is
// neither is refused before anything starts.
func TestLabRunPresentationReachesTheRunConfig(t *testing.T) {
	cmd := newLabRunCmd("test", "")
	if def := cmd.Flags().Lookup("presentation"); def == nil || def.DefValue != "lab" {
		t.Fatalf("--presentation default = %v, want lab", def)
	}
	for _, tc := range []struct {
		scenario, presentation, want string
	}{
		{"corporate", "", "lab"},
		{"corporate", "showcase", "showcase"},
		{"corporate", "lab", "lab"},
	} {
		f := labFlags{scenario: tc.scenario, listen: "127.0.0.1", project: lab.DefaultProject, presentation: tc.presentation}
		var got lab.Config
		f.start = func(_ context.Context, _ io.Writer, cfg lab.Config) error { got = cfg; return nil }
		if err := runLab(context.Background(), io.Discard, "test", f); err != nil {
			t.Fatalf("%+v: %v", tc, err)
		}
		if got.Presentation != tc.want {
			t.Errorf("--presentation %q reaches the run as %q, want %q", tc.presentation, got.Presentation, tc.want)
		}
	}
	bad := labFlags{scenario: "corporate", listen: "127.0.0.1", project: lab.DefaultProject, presentation: "demo"}
	bad.start = func(context.Context, io.Writer, lab.Config) error {
		t.Fatal("a refused presentation started a lab")
		return nil
	}
	err := runLab(context.Background(), io.Discard, "test", bad)
	if err == nil || !strings.Contains(err.Error(), "showcase") {
		t.Fatalf("--presentation demo = %v, want a refusal naming showcase", err)
	}
}

// The server takes --presentation only as a lab: a showcase is always a lab.
func TestServerPresentationNeedsALab(t *testing.T) {
	if err := checkServerPresentation(false, "showcase"); err == nil {
		t.Error("a server that is not a lab accepts --presentation showcase")
	}
	if err := checkServerPresentation(false, ""); err != nil {
		t.Errorf("no presentation on a real server: %v", err)
	}
	if err := checkServerPresentation(true, "showcase"); err != nil {
		t.Errorf("a lab takes showcase: %v", err)
	}
	if err := checkServerPresentation(true, "demo"); err == nil {
		t.Error("a lab accepts --presentation demo")
	}
}
