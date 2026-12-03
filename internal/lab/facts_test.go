package lab

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
)

// TestLabFactsMatchCommitted is the drift gate for the lab guide's generated
// topology table and walkthrough list: a change to the planner, or a
// walkthrough added or retitled, without make gen fails here.
func TestLabFactsMatchCommitted(t *testing.T) {
	fresh, err := FactsJSON(os.DirFS("../../web/e2e/walkthroughs"))
	if err != nil {
		t.Fatal(err)
	}
	committed, err := os.ReadFile("../../docs/src/generated/lab.json")
	if err != nil {
		t.Fatalf("read committed lab.json (run make gen and commit it): %v", err)
	}
	if string(committed) != string(fresh) {
		t.Error("docs/src/generated/lab.json drifted from the planner or the walkthroughs: run make gen and commit the result")
	}
	for _, want := range []string{`"cadences"`, `"walkthrough"`, `"probe_every"`, `"30s"`} {
		if !strings.Contains(string(fresh), want) {
			t.Fatalf("the facts lack the cadence profiles (%s)", want)
		}
	}
}

// The topology table is the learner's lab's (ADR-2863): the seed lays down
// the default world at its default size with its scene, and each site of
// that world has its outpost, with the NET_ADMIN its impairments need.
func TestLabFactsAreTheLearnersLab(t *testing.T) {
	b, err := FactsJSON(fstest.MapFS{})
	if err != nil {
		t.Fatal(err)
	}
	var f Facts
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	m, err := scenario.Shipped(DefaultScenario)
	if err != nil {
		t.Fatal(err)
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	p, err := scenario.Resolve(m, cat, DefaultSystems)
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]FactService{}
	for _, c := range f.Containers {
		rows[c.Name] = c
	}
	seed := rows["seed"].Command
	for _, want := range []string{"--scenario " + DefaultScenario, "--systems " + strconv.Itoa(DefaultSystems), "--scene " + DefaultScene} {
		if !strings.Contains(seed, want) {
			t.Errorf("the seed row %q lacks %q", seed, want)
		}
	}
	for _, site := range p.Sites {
		name := scenario.SiteOutpost(site.Name)
		row, ok := rows[name]
		if !ok {
			t.Errorf("the topology lacks the outpost %s of the site %s", name, site.Name)
			continue
		}
		if !slices.Contains(row.Caps, "NET_ADMIN") {
			t.Errorf("the outpost %s carries caps %v, want NET_ADMIN", name, row.Caps)
		}
	}
	if _, ok := rows["outpost"]; ok {
		t.Error("the topology still lists the dev fleet's one outpost")
	}
	// A run sizes Postgres's buffers to its host (#1930), so the table says
	// so rather than printing the size for a host not read.
	if db := rows["db"].Command; !strings.Contains(db, "shared_buffers="+hostSized) {
		t.Errorf("the db row %q does not say its buffers are sized to the host", db)
	}
	// The scene and method tables resolve at the learner's size too: the
	// lab's default and the docs' scene size are one number.
	if devseed.SceneFactsSystems != DefaultSystems {
		t.Errorf("the docs read scenes at %d systems, the learner's lab runs %d", devseed.SceneFactsSystems, DefaultSystems)
	}
}

// A walkthrough's setup is listed for a learner as the CLI command that makes
// it, so a learner's own lab can stage the same scene the recording shows.
func TestSetupCommandIsTheCLICreate(t *testing.T) {
	got, err := SetupCommand("/components", map[string]any{
		"name": "bay-2-display", "label": "Bay 2 Display", "product": "acme-panel", "location": "bay-2",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `omniglass component create --label 'Bay 2 Display' --location bay-2 --name bay-2-display --product acme-panel`
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	nested, err := SetupCommand("/components/panel-2/alarms", map[string]any{"severity": "high", "dedup_key": "walkthrough"})
	if err != nil {
		t.Fatal(err)
	}
	if want := `omniglass component alarm create panel-2 --dedup-key walkthrough --severity high`; nested != want {
		t.Fatalf("got  %s\nwant %s", nested, want)
	}
	// A copied command runs as written: an address's $ and a message's quote
	// reach the CLI rather than being expanded or ending the word.
	quoted, err := SetupCommand("/components/hq.west.$comp.videobar-1/alarms", map[string]any{"message": "Video's $feed lost"})
	if err != nil {
		t.Fatal(err)
	}
	if want := `omniglass component alarm create 'hq.west.$comp.videobar-1' --message 'Video'\''s $feed lost'`; quoted != want {
		t.Fatalf("got  %s\nwant %s", quoted, want)
	}
	// An object value is the JSON the CLI's flag takes, not Go's map spelling.
	object, err := SetupCommand("/endpoints", map[string]any{"transport": "icmp", "params": map[string]any{"target": "127.0.0.1"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := `omniglass endpoint create --params '{"target":"127.0.0.1"}' --transport icmp`; object != want {
		t.Fatalf("got  %s\nwant %s", object, want)
	}
	for _, bad := range []string{"components", "/components/x", "/", "/auth/me/tokens", "/components//alarms", "/a/b/c/d"} {
		if _, err := SetupCommand(bad, map[string]any{"name": "x"}); err == nil {
			t.Errorf("SetupCommand(%q) made a command, want a refusal", bad)
		}
	}
}

// The topology table names a container's caps as a learner reads them, and
// an uncapped container as none (#1892).
func TestFormatLimits(t *testing.T) {
	for _, tc := range []struct {
		cpus   float64
		memory int64
		want   string
	}{
		{1, 512 << 20, "1 CPU, 512 MiB"},
		{2, 2969 << 20, "2 CPUs, 2969 MiB"},
		{0.5, 0, "0.5 CPUs"},
		{0, 0, ""},
	} {
		if got := FormatLimits(tc.cpus, tc.memory); got != tc.want {
			t.Errorf("FormatLimits(%g, %d) = %q, want %q", tc.cpus, tc.memory, got, tc.want)
		}
	}
}

// What a walkthrough's lab runs beyond the dev fleet (#2362) reaches the lab
// guide, so it can say a walkthrough on the identity provider is a script
// lab's; a walkthrough that names none lists none.
func TestLabFactsCarryWhatAWalkthroughsLabRuns(t *testing.T) {
	b, err := FactsJSON(fstest.MapFS{
		"plain.yaml": {Data: []byte("title: Plain\nsteps: []\n")},
		"sso.yaml":   {Data: []byte("title: SSO\nlab: [sso]\nsteps: []\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Walkthroughs []Walkthrough `json:"walkthroughs"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, w := range f.Walkthroughs {
		got[w.ID] = w.Lab
	}
	if !reflect.DeepEqual(got, map[string][]string{"plain": {}, "sso": {"sso"}}) {
		t.Fatalf("walkthrough labs = %v, want plain none and sso the identity provider", got)
	}
}

// A setup's fault, a command it issues and its waits (#2425: put, a :verb
// post, until, pause) stage a moment, not
// a thing a learner's lab can make with a create, so the facts list only the
// creates and read the rest without failing.
func TestSetupFactsListOnlyTheCreates(t *testing.T) {
	fsys := fstest.MapFS{"w.yaml": {Data: []byte(`title: W
setup:
  - post: /components
    body: { name: bay-2-display, product: any-product }
  - put: /components/bay-2-display/impairment
    body: { unplugged: true }
  - until: { get: /components/bay-2-display/alarms, contains: raised_at }
  - post: /components/bay-2-display/commands:issue
    body: { command_type: reboot }
  - pause: 30
steps:
  - wait: { text: x }
    caption: x
`)}}
	b, err := FactsJSON(fsys)
	if err != nil {
		t.Fatal(err)
	}
	var f Facts
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Walkthroughs) != 1 || len(f.Walkthroughs[0].Setup) != 1 || !strings.Contains(f.Walkthroughs[0].Setup[0], "component create") {
		t.Fatalf("setup facts = %+v, want the one create", f.Walkthroughs)
	}
}

// The smoke size's reason is generated (#2892): the sizes just under it that
// drop products, and which, read from the shipped manifest. The lab guide's
// sentence once said three products while the room carried many more.
func TestSmokeGapNamesWhatTheSizesBelowDrop(t *testing.T) {
	g, err := SmokeGapFacts()
	if err != nil {
		t.Fatal(err)
	}
	if g.Smoke != SmokeSystems {
		t.Errorf("smoke = %d, want %d", g.Smoke, SmokeSystems)
	}
	if !reflect.DeepEqual(g.Drops, []int{16, 17}) || g.SeedsFrom != 18 {
		t.Errorf("drops %v, seeds every product from %d; want [16 17] and 18", g.Drops, g.SeedsFrom)
	}
	// What the sizes below drop is every product the divisible conference
	// room alone carries, read from the shipped manifest, never pinned here.
	m, err := scenario.Shipped(MeasureScenario)
	if err != nil {
		t.Fatal(err)
	}
	elsewhere := map[string]bool{}
	var only []string
	for _, st := range m.Standards {
		for _, ref := range st.Products {
			if st.Name.Name != "divisible-conference" {
				elsewhere[ref.Name] = true
			}
		}
	}
	for _, st := range m.Standards {
		for _, ref := range st.Products {
			if st.Name.Name == "divisible-conference" && !elsewhere[ref.Name] && !slices.Contains(only, ref.Name) {
				only = append(only, ref.Name)
			}
		}
	}
	slices.Sort(only)
	if len(only) == 0 || !reflect.DeepEqual(g.Products, only) {
		t.Errorf("products %v, want the divisible conference room's own %v", g.Products, only)
	}
}
