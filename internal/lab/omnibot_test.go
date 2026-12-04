package lab

import (
	"context"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/assistant"
	"github.com/hyperscaleav/omniglass/internal/assistant/provider"
	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/mcp/skills"
)

func serverEnv(t *testing.T, o Options) map[string]string {
	t.Helper()
	s, err := Plan(o)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	env := map[string]string{}
	for _, kv := range s.Server.Env {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	return env
}

// A lab's server plays the lab's omnibot recording (#2121), so a run on the
// server works with no live provider; a scale lab plays one too (#2298), so a
// demo of a corporate-size fleet needs no model.
func TestLabServerPlaysTheOmnibotRecording(t *testing.T) {
	t.Parallel()
	for name, o := range map[string]Options{"seeded": testOptions(), "scale": scaleOptions()} {
		if got := serverEnv(t, o)["OMNIGLASS_OMNIBOT_REPLAY"]; got != OmnibotReplayPath {
			t.Errorf("%s lab server OMNIGLASS_OMNIBOT_REPLAY = %q, want %q", name, got, OmnibotReplayPath)
		}
	}
}

// A lab carrying a scene plays that scene's recording (#2933), written for the
// world it is layered on, so the learner's lab and the recorders' lab answer
// its prompts; the bare corporate world a capture stages its outage on keeps
// corporate-outage, and the empty install keeps default.
func TestALabWithASceneWritesItsScenesRecording(t *testing.T) {
	t.Parallel()
	o := scaleOptions()
	o.Scene = DefaultScene
	s, err := Plan(o)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Seed.Cmd[slices.Index(s.Seed.Cmd, "--omnibot-replay")+1]; got != DefaultScene {
		t.Errorf("a corporate lab with the %s scene plays %q, want %q", DefaultScene, got, DefaultScene)
	}
}

// Every scene ships the recording its labs play, so a scene added without one
// fails here rather than at a lab's seed.
func TestEverySceneShipsItsRecording(t *testing.T) {
	t.Parallel()
	for _, scene := range scenario.SceneNames() {
		if err := CheckOmnibotReplay(scene); err != nil {
			t.Errorf("scene %s: %v", scene, err)
		}
	}
}

// The seed is told which recording to write: the default one, or the one the
// run names (#2298), on a seeded and a scale lab alike.
func TestLabSeedWritesTheNamedRecording(t *testing.T) {
	t.Parallel()
	// With none named, a lab plays the recording written for its scenario's
	// fleet, so its calls resolve: the empty install's default, corporate its
	// outage (#2312's review).
	want := map[string]string{"seeded": DefaultOmnibotReplay, "scale": "corporate-outage"}
	for name, o := range map[string]Options{"seeded": testOptions(), "scale": scaleOptions()} {
		s, err := Plan(o)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(s.Seed.Cmd, "--omnibot-replay") || s.Seed.Cmd[slices.Index(s.Seed.Cmd, "--omnibot-replay")+1] != want[name] {
			t.Errorf("%s seed %v, want --omnibot-replay %s", name, s.Seed.Cmd, want[name])
		}
		o.OmnibotReplay = DefaultOmnibotReplay
		if s, err = Plan(o); err != nil || s.Seed.Cmd[slices.Index(s.Seed.Cmd, "--omnibot-replay")+1] != DefaultOmnibotReplay {
			t.Errorf("%s seed %v (%v), want a named recording to win over the scenario's", name, s.Seed.Cmd, err)
		}
		o.OmnibotReplay = "corporate-outage"
		if s, err = Plan(o); err != nil {
			t.Fatal(err)
		}
		if s.Seed.Cmd[slices.Index(s.Seed.Cmd, "--omnibot-replay")+1] != "corporate-outage" {
			t.Errorf("%s seed %v, want --omnibot-replay corporate-outage", name, s.Seed.Cmd)
		}
	}
	o := testOptions()
	o.OmnibotReplay = "no-such-recording"
	if _, err := Plan(o); err == nil || !strings.Contains(err.Error(), "campus, corporate-outage, default") {
		t.Errorf("an unknown recording: err = %v, want one naming the recordings", err)
	}
}

// Every recording the lab ships is one the server can play, and the seed
// writes the one it is named where the server reads it; an unknown name is
// refused, naming the ones there are.
func TestWriteOmnibotReplayWritesAPlayableRecording(t *testing.T) {
	t.Parallel()
	if filepath.Join(dataDir, filepath.Base(OmnibotReplayPath)) != OmnibotReplayPath {
		t.Fatalf("OmnibotReplayPath %q is not in the data directory", OmnibotReplayPath)
	}
	names := OmnibotReplays()
	if !slices.Contains(names, DefaultOmnibotReplay) || !slices.Contains(names, "corporate-outage") {
		t.Fatalf("recordings %v, want default and corporate-outage", names)
	}
	for _, name := range names {
		dir := t.TempDir()
		if err := WriteOmnibotReplay(dir, name); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		if _, err := provider.LoadReplay(filepath.Join(dir, filepath.Base(OmnibotReplayPath))); err != nil {
			t.Fatalf("the server would refuse recording %s: %v", name, err)
		}
	}
	for scenario, name := range scenarioOmnibotReplay {
		if err := CheckOmnibotReplay(name); err != nil {
			t.Errorf("scenario %s defaults to a recording the lab lacks: %v", scenario, err)
		}
	}
	if err := WriteOmnibotReplay(t.TempDir(), "no-such-recording"); err == nil || !strings.Contains(err.Error(), "campus, corporate-outage, default") {
		t.Errorf("an unknown recording: err = %v, want one naming the recordings", err)
	}
}

// The recording plays the triage conversation to the triage-alarm skill's own
// prompt, calling only tools the skill names and ending on an assessment, and
// the tag conversation to any other prompt (#2163).
func TestOmnibotReplayTriagesTheTriageSkill(t *testing.T) {
	t.Parallel()
	r, err := provider.ParseReplay(mustRecording(t, "training"))
	if err != nil {
		t.Fatal(err)
	}
	sk, ok := skills.Get("triage-alarm")
	if !ok {
		t.Fatal("no triage-alarm skill")
	}
	prompt, err := sk.Prompt(map[string]string{"component": "hq-mr86-1-video-bar-1"})
	if err != nil {
		t.Fatal(err)
	}
	p := r.Positioned()
	msgs := []provider.Message{{Role: provider.RoleUser, Text: assistant.HandedOver(prompt, nil)}}
	for {
		turn, err := p.Next(context.Background(), msgs, nil)
		if err != nil {
			t.Fatalf("triage run: %v", err)
		}
		msgs = append(msgs, provider.Message{Role: provider.RoleAssistant, Text: turn.Text, ToolCalls: turn.ToolCalls})
		if len(turn.ToolCalls) == 0 {
			if !strings.Contains(turn.Text, "alarm") {
				t.Errorf("triage ends on %q, want an assessment of the alarm", turn.Text)
			}
			break
		}
		for _, c := range turn.ToolCalls {
			if !slices.Contains(sk.Tools, c.Name) {
				t.Errorf("triage calls %s, which the skill does not name", c.Name)
			}
			msgs = append(msgs, provider.Message{Role: provider.RoleTool, ToolCallID: c.ID, Text: "{}"})
		}
	}

	assertRecordedPrompts(t, p, "training", "get-component")
}

// assertRecordedPrompts holds a recording to the contract the panel relies on
// (#2443): it lists prompts, its first plays a read of tool first, each
// listed prompt is played, and a question it was not recorded for is not.
func assertRecordedPrompts(t *testing.T, p provider.Provider, name, first string) {
	t.Helper()
	sc, ok := p.(provider.Scripted)
	if !ok || len(sc.Prompts()) == 0 {
		t.Fatalf("%s lists no prompts, want the questions it answers", name)
	}
	for _, q := range sc.Prompts() {
		if !sc.Plays(q) {
			t.Errorf("%s lists %q but does not play it", name, q)
		}
	}
	got, err := p.Next(context.Background(), []provider.Message{{Role: provider.RoleUser, Text: sc.Prompts()[0]}}, nil)
	if err != nil || len(got.ToolCalls) != 1 || got.ToolCalls[0].Name != first {
		t.Fatalf("%s's first prompt plays %+v, %v, want %s", name, got, err, first)
	}
	if sc.Plays("Which alarm is worst?") {
		t.Errorf("%s plays a question it was not recorded for", name)
	}
}

func mustRecording(t *testing.T, name string) []byte {
	t.Helper()
	b, err := omnibotRecordings.ReadFile("omnibot/" + name + ".yaml")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The corporate outage recording (#2298) triages the display a marketing
// capture unplugs: to the triage-alarm skill's prompt it calls only the
// skill's tools and ends on an assessment of the alarm, and to any other
// prompt it reads the room's health first.
func TestOmnibotCorporateOutageTriagesTheDisplay(t *testing.T) {
	t.Parallel()
	r, err := provider.ParseReplay(mustRecording(t, "corporate-outage"))
	if err != nil {
		t.Fatal(err)
	}
	sk, ok := skills.Get("triage-alarm")
	if !ok {
		t.Fatal("no triage-alarm skill")
	}
	const display = "hq.hq-annex.hq-annex-1.hq-annex-1-05.$comp.display-1"
	prompt, err := sk.Prompt(map[string]string{"component": display})
	if err != nil {
		t.Fatal(err)
	}
	p := r.Positioned()
	msgs := []provider.Message{{Role: provider.RoleUser, Text: assistant.HandedOver(prompt, nil)}}
	for {
		turn, err := p.Next(context.Background(), msgs, nil)
		if err != nil {
			t.Fatalf("triage run: %v", err)
		}
		msgs = append(msgs, provider.Message{Role: provider.RoleAssistant, Text: turn.Text, ToolCalls: turn.ToolCalls})
		if len(turn.ToolCalls) == 0 {
			if !strings.Contains(turn.Text, "alarm") {
				t.Errorf("triage ends on %q, want an assessment of the alarm", turn.Text)
			}
			break
		}
		for _, c := range turn.ToolCalls {
			if !slices.Contains(sk.Tools, c.Name) {
				t.Errorf("triage calls %s, which the skill does not name", c.Name)
			}
			msgs = append(msgs, provider.Message{Role: provider.RoleTool, ToolCallID: c.ID, Text: "{}"})
		}
	}
	assertRecordedPrompts(t, p, "corporate-outage", "get-system-health")
}

// Whatever recording a lab plays names only places its world has (#2935): the
// empty install's names none and calls nothing; the corporate world's, with or
// without the training scene, call only components of the default world's plan.
func TestEveryLabsRecordingNamesOnlyPlacesItsWorldHas(t *testing.T) {
	t.Parallel()
	m, err := scenario.Shipped(DefaultScenario)
	if err != nil {
		t.Fatal(err)
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := scenario.Resolve(m, cat, DefaultSystems)
	if err != nil {
		t.Fatal(err)
	}
	placed := map[string]bool{}
	for _, site := range plan.Sites {
		for _, sys := range site.Systems {
			placed[sys.Name] = true
			for _, fill := range sys.Slots {
				for n := 1; n <= fill.Count; n++ {
					placed[scenario.ComponentName(sys.Name, fill.Slot, n)] = true
				}
			}
		}
	}
	callName := regexp.MustCompile(`arguments:\s*\{name:\s*([^,}\s]+)`)
	for _, c := range []struct{ scenario, scene string }{{EmptyScenario, ""}, {DefaultScenario, ""}, {DefaultScenario, DefaultScene}} {
		name := OmnibotReplayFor(c.scenario, c.scene)
		calls := callName.FindAllStringSubmatch(string(mustRecording(t, name)), -1)
		if c.scenario == EmptyScenario && len(calls) > 0 {
			t.Errorf("the empty lab plays %s, which calls %d tools on a world it does not have", name, len(calls))
		}
		if c.scenario != EmptyScenario && len(calls) == 0 {
			t.Errorf("the %s lab (scene %q) plays %s, whose tool calls the pattern no longer reads", c.scenario, c.scene, name)
		}
		for _, call := range calls {
			ref := call[1]
			if i := strings.LastIndex(ref, "$comp."); i >= 0 {
				ref = ref[i+len("$comp."):]
			}
			if !placed[ref] {
				t.Errorf("the %s lab (scene %q) plays %s, which names %s; the default world does not place it", c.scenario, c.scene, name, call[1])
			}
		}
	}
}
