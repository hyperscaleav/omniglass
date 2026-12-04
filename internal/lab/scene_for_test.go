package lab

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/assistant"
	"github.com/hyperscaleav/omniglass/internal/assistant/provider"
	"github.com/hyperscaleav/omniglass/internal/mcp/skills"

	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
)

// A learner's lab carries the scene written for its scenario's world (#3052):
// training on corporate, campus on the university, each a shipped scene that
// layers onto that scenario at the learner's size; the help text says which.
func TestALearnersLabCarriesItsScenariosOwnScene(t *testing.T) {
	t.Parallel()
	if SceneFor(DefaultScenario) != DefaultScene || SceneFor("university") != "campus" || SceneFor(EmptyScenario) != "" {
		t.Fatalf("SceneFor: corporate %q, university %q, empty %q", SceneFor(DefaultScenario), SceneFor("university"), SceneFor(EmptyScenario))
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range scenario.Names() {
		sc := SceneFor(name)
		if sc == "" {
			continue
		}
		m, err := scenario.Shipped(name)
		if err != nil {
			t.Fatal(err)
		}
		p, err := scenario.Resolve(m, cat, DefaultSystems)
		if err != nil {
			t.Fatal(err)
		}
		k, err := devseed.ShippedScene(sc, p)
		if err != nil {
			t.Errorf("the %s learner's lab carries %s: %v", name, sc, err)
			continue
		}
		if len(k.Skipped) > 0 {
			t.Errorf("the %s learner's lab skips %v of %s", name, k.Skipped, sc)
		}
	}
	if got, want := SceneDefaults(), "training on corporate, campus on university"; got != want {
		t.Errorf("SceneDefaults() = %q, want %q", got, want)
	}
}

// A university learner's lab comes back with its scenario named and no scene,
// its own being the default, and plays the campus recording.
func TestAUniversityLearnersLabComesBackWithItsScenario(t *testing.T) {
	t.Parallel()
	o := scaleOptions()
	o.Learner, o.Ephemeral, o.Project = true, false, DefaultProject
	o.Scenario, o.Systems, o.Scene = "university", DefaultSystems, "campus"
	if got := RestartCommand(o); got != "omniglass lab run --scenario university" {
		t.Errorf("the university learner's lab: %q", got)
	}
	if got := OmnibotReplayFor("university", "campus"); got != "campus" {
		t.Errorf("the campus lab plays %q, want campus", got)
	}
}

// The campus recording (#3052) triages the projector the scene faults: to the
// triage-alarm skill's prompt it calls only the skill's tools and ends on an
// assessment of the alarm, its first prompt reads the projector first, and
// every component it names is one the university world places at the
// learner's size.
func TestOmnibotCampusTriagesTheProjector(t *testing.T) {
	t.Parallel()
	raw := mustRecording(t, "campus")
	r, err := provider.ParseReplay(raw)
	if err != nil {
		t.Fatal(err)
	}
	sk, ok := skills.Get("triage-alarm")
	if !ok {
		t.Fatal("no triage-alarm skill")
	}
	prompt, err := sk.Prompt(map[string]string{"component": "main-lecture-hall-1-projection-1"})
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
	assertRecordedPrompts(t, p, "campus", "get-component")

	m, err := scenario.Shipped("university")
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
			for _, fill := range sys.Slots {
				for n := 1; n <= fill.Count; n++ {
					placed[scenario.ComponentName(sys.Name, fill.Slot, n)] = true
				}
			}
		}
	}
	calls := regexp.MustCompile(`arguments:\s*\{name:\s*([^,}\s]+)`).FindAllStringSubmatch(string(raw), -1)
	if len(calls) == 0 {
		t.Fatal("the campus recording calls nothing the pattern reads")
	}
	for _, c := range calls {
		if !placed[c[1]] {
			t.Errorf("the campus recording names %s, which the university world at %d does not place", c[1], DefaultSystems)
		}
	}
}
