package devseed_test

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/lab"
	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/template"
)

// A shot or walkthrough that names a component by its label waits for exactly
// that label, so one the fleet no longer shows fails at capture, minutes into a
// lab (#2847: #2808 stopped numbering a slot of one, and a dozen references
// still waited for "Video Bar 1" or "Touch Panel 2"). These tests fail it at
// test time: every component label a script names must be one its fleet shows.
//
// A label here is a component type's shipped label, bare or with an ordinal
// ("Video Bar", "Touch Panel 2"). The labels a fleet shows are read from the
// fleet itself, not listed: the corporate scenario's from its resolved plan. A script is checked for a quoted
// string that is exactly a label, and an unquoted "<type label> <n>", on any
// line that is script (a selector, an expectation, a value); a caption, alt or
// description and a comment are prose, and recordings carry their captions, so
// they are neither checked nor used to find the room a script runs in.
//
// A script that names a room, a system or a component (a /systems/<name> path,
// a {...$comp.<name>} address, a quoted room label) is held to the labels those
// show, so "Touch Panel 1" does not pass because some other room has one. A
// script that names none is held to the fleet. A room or system is recognised
// by its name, outside a caption, alt or description line.
const repoRoot = "../.."

var proseLine = regexp.MustCompile(`^\s*(?:#|(?:-\s*)?(?:caption|alt|description|title)\s*:)`)

func componentLabelPattern() *regexp.Regexp {
	var types []string
	seen := map[string]bool{}
	add := func(l string) {
		if l != "" && !seen[l] {
			seen[l] = true
			types = append(types, regexp.QuoteMeta(l))
		}
	}
	for _, l := range seed.ShippedComponentTypeLabels() {
		add(l)
	}
	// A placed component reads by its slot's label (#3192), so a script may name that too.
	for _, st := range labcatalog.Templates().List(template.KindStandard) {
		if st.Standard == nil {
			continue
		}
		for _, sl := range st.Standard.Slots {
			add(sl.Label)
		}
	}
	sort.Slice(types, func(i, j int) bool { return len(types[i]) > len(types[j]) })
	t := `(?:` + strings.Join(types, "|") + `)`
	// 2: a quoted string that is only a label; 3: an unquoted numbered label.
	return regexp.MustCompile(`(['"])(` + t + `(?: \d+)?)['"]|\b(` + t + ` \d+)\b`)
}

// namedLabels is each component label a text names, with its first line.
func namedLabels(re *regexp.Regexp, text string) map[string]int {
	out := map[string]int{}
	for i, line := range strings.Split(text, "\n") {
		if proseLine.MatchString(line) {
			continue
		}
		for _, m := range re.FindAllStringSubmatch(line, -1) {
			l := m[2]
			if l == "" {
				l = m[3]
			}
			if _, ok := out[l]; !ok {
				out[l] = i + 1
			}
		}
	}
	return out
}

var slugBreak = regexp.MustCompile(`[^a-z0-9]+`)

// scopeTokens is every name in a text a room, system or component could be
// found by: its words (outside prose lines) as they are written and run
// together with hyphens, so "Hq Annex 1 03" (a name spelled out) reads as
// hq-annex-1-03.
func scopeTokens(text string) map[string]bool {
	out := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		if proseLine.MatchString(line) {
			continue
		}
		low := strings.ToLower(line)
		for _, tok := range regexp.MustCompile(`[a-z0-9][a-z0-9-]*`).FindAllString(low, -1) {
			out[tok] = true
		}
		for _, q := range regexp.MustCompile(`['"]([^'"]+)['"]`).FindAllStringSubmatch(low, -1) {
			out[strings.Trim(slugBreak.ReplaceAllString(q[1], "-"), "-")] = true
		}
	}
	return out
}

// fleetLabels is what a fleet shows: its labels, and by each room, system and
// component name the labels found under it.
type fleetLabels struct {
	all     map[string]bool
	byScope map[string]map[string]bool
}

func newFleetLabels() *fleetLabels {
	return &fleetLabels{all: map[string]bool{}, byScope: map[string]map[string]bool{}}
}

func (f *fleetLabels) add(label string, scopes ...string) {
	f.all[label] = true
	for _, s := range scopes {
		if s == "" {
			continue
		}
		if f.byScope[s] == nil {
			f.byScope[s] = map[string]bool{}
		}
		f.byScope[s][label] = true
	}
}

// shows is whether the labels a text's scopes show include label; a text that
// names no scope the fleet knows is held to the fleet.
func (f *fleetLabels) shows(label string, tokens map[string]bool) bool {
	scoped := false
	for tok := range tokens {
		if set, ok := f.byScope[tok]; ok {
			scoped = true
			if set[label] {
				return true
			}
		}
	}
	return !scoped && f.all[label]
}

func checkScript(t *testing.T, re *regexp.Regexp, fleet string, f *fleetLabels, path, text string) int {
	t.Helper()
	tokens := scopeTokens(text)
	n := 0
	for label, line := range namedLabels(re, text) {
		n++
		if !f.shows(label, tokens) {
			t.Errorf("%s:%d names the component label %q, which the %s fleet does not show there (a line number is within the script)", path, line, label, fleet)
		}
	}
	return n
}

// systemLabelPattern finds a system a script names by its label: a
// `[data-system-label]:text-is("X")` selector, or a button of the memberships
// card named "X" (#2849). one of the four groups is the label.
var systemLabelPattern = regexp.MustCompile(`data-system-label\][^)]*?text-is\((?:"([^"]+)"|'([^']+)')\)|leaf-memberships[^\n]*?name=(?:"([^"]+)"|'([^']+)')`)

// namedSystems is each system label a text names, with its first line.
func namedSystems(text string) map[string]int {
	out := map[string]int{}
	for i, line := range strings.Split(text, "\n") {
		if proseLine.MatchString(line) {
			continue
		}
		for _, m := range systemLabelPattern.FindAllStringSubmatch(line, -1) {
			l := m[1] + m[2] + m[3] + m[4]
			if _, ok := out[l]; !ok {
				out[l] = i + 1
			}
		}
	}
	return out
}

func repoFiles(t *testing.T, glob string) map[string]string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(repoRoot, glob))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no files match %s: %v", glob, err)
	}
	out := map[string]string{}
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		out[filepath.ToSlash(strings.TrimPrefix(p, repoRoot+"/"))] = string(b)
	}
	return out
}

// sidecarFiles reads every screenshot sidecar under docs/src/content/shots, at
// any depth: a sidecar mirrors its page's path, and pages sit in section and
// group directories (#3145).
func sidecarFiles(t *testing.T) map[string]string {
	t.Helper()
	root := filepath.Join(repoRoot, "docs", "src", "content", "shots")
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(p) != ".yaml" {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(strings.TrimPrefix(p, repoRoot+"/"))] = string(b)
		return nil
	})
	if err != nil || len(out) == 0 {
		t.Fatalf("no sidecars under %s: %v", root, err)
	}
	return out
}

// The docs shots ride the default world (#2934, ADR-2863), as the
// walkthroughs do: each page's shots, declared in its sidecar (docs/src/content/shots), held to the
// labels of the rooms, systems and components they name in the corporate
// scenario's plan at the default size.
func TestDocsShotsNameOnlyLabelsTheDefaultWorldShows(t *testing.T) {
	t.Parallel()
	f, systems := defaultWorldLabels(t)
	re := componentLabelPattern()
	checked := 0
	for p, text := range sidecarFiles(t) {
		checked += checkScript(t, re, lab.DefaultScenario, f, p, text)
		for label, line := range namedSystems(text) {
			checked++
			if !systems[label] {
				t.Errorf("%s:%d names the system %q, which the default world does not show", p, line, label)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no component label was named in any docs shot: the guard reads nothing")
	}
}

// defaultWorldLabels is the component labels the default world shows, by the
// room, system and component each sits under, and its system labels: read from
// the corporate scenario's plan at the default size.
func defaultWorldLabels(t *testing.T) (*fleetLabels, map[string]bool) {
	t.Helper()
	plan := corporatePlan(t, lab.DefaultSystems)
	f := newFleetLabels()
	for _, c := range devseed.PlannedComponentLabels(plan) {
		f.add(c.Label, c.Room, c.System, c.Component)
	}
	systems := map[string]bool{}
	for _, site := range plan.Sites {
		for _, s := range site.Systems {
			systems[s.Label] = true
		}
	}
	return f, systems
}

// The walkthroughs ride the default world (#2933, ADR-2863): the corporate
// scenario at the default size, read from its resolved plan, each script held
// to the labels of the rooms, systems and components it names.
func TestWalkthroughsNameOnlyLabelsTheDefaultWorldShows(t *testing.T) {
	t.Parallel()
	f, systems := defaultWorldLabels(t)
	re := componentLabelPattern()
	files := repoFiles(t, "web/e2e/walkthroughs/*.yaml")
	checked := 0
	for p, text := range files {
		checked += checkScript(t, re, lab.DefaultScenario, f, p, text)
		for label, line := range namedSystems(text) {
			checked++
			if !systems[label] {
				t.Errorf("%s:%d names the system %q, which the default world does not show", p, line, label)
			}
		}
	}
	if len(namedSystems(files["web/e2e/walkthroughs/watch-a-rule-raise-an-alarm.yaml"])) == 0 {
		t.Fatal("the guard reads no system a walkthrough names")
	}
	if checked == 0 {
		t.Fatal("no component label was named in any walkthrough: the guard reads nothing")
	}
}

// The marketing shots run on the scenario their shot list names; each shot is
// held to the labels of the rooms it names.
func TestMarketingShotsNameOnlyLabelsTheirFleetShows(t *testing.T) {
	t.Parallel()
	text := repoFiles(t, "web/e2e/marketing/shots.yaml")["web/e2e/marketing/shots.yaml"]
	scenario := regexp.MustCompile(`(?m)^lab:\n\s+scenario:\s*(\S+)\n\s+systems:\s*(\d+)`).FindStringSubmatch(text)
	if scenario == nil || scenario[1] != "corporate" {
		t.Fatalf("the shot list's lab is not the corporate scenario at a size: %v", scenario)
	}
	size, _ := strconv.Atoi(scenario[2])
	f := newFleetLabels()
	for _, c := range devseed.PlannedComponentLabels(corporatePlan(t, size)) {
		f.add(c.Label, c.Room, c.System, c.Component)
	}
	re := componentLabelPattern()
	head, shots, ok := strings.Cut(text, "\nshots:\n")
	if !ok {
		t.Fatal("the shot list has no shots: section")
	}
	offset := strings.Count(head, "\n") + 2
	checked := 0
	starts := regexp.MustCompile(`(?m)^  - id: (\S+)`).FindAllStringSubmatchIndex(shots, -1)
	for i, m := range starts {
		end := len(shots)
		if i+1 < len(starts) {
			end = starts[i+1][0]
		}
		id := shots[m[2]:m[3]]
		checked += checkScript(t, re, "corporate", f, "shot "+id+" (web/e2e/marketing/shots.yaml, from line "+strconv.Itoa(offset+strings.Count(shots[:m[0]], "\n"))+")", shots[m[0]:end])
	}
	if checked == 0 {
		t.Fatal("no component label was named in any shot: the guard reads nothing")
	}
}
