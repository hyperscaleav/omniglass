package lab

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
)

// The recorders ride the default world (#2933, ADR-2863): every walkthrough
// and tape names its systems and components as the world's plan names them.
// A name is the plan's (a site, its standard, an ordinal, then a slot and an
// ordinal), so this reads every such name a recording types and refuses one
// the default world at its default size does not place: a renamed slot, a
// resized default or a room the plan moved fails here, naming the file, not
// in a recording on CI.
func TestRecordersNameOnlyTheDefaultWorld(t *testing.T) {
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
	var sites, standards []string
	for _, site := range plan.Sites {
		sites = append(sites, regexp.QuoteMeta(site.Name))
		for _, sys := range site.Systems {
			placed[sys.Name] = true
			for _, fill := range sys.Slots {
				for n := 1; n <= fill.Count; n++ {
					placed[scenario.ComponentName(sys.Name, fill.Slot, n)] = true
				}
			}
		}
	}
	for _, s := range m.Standards {
		standards = append(standards, regexp.QuoteMeta(s.Name.Name))
	}
	// A site's archetype prefix with any ordinal (regional-02 is the world's
	// shape too, at another size), a standard, its ordinal, then optionally a
	// slot and its ordinal.
	prefixes := slices.Clone(sites)
	for _, a := range m.Archetypes {
		prefixes = append(prefixes, regexp.QuoteMeta(a.Name.Name)+`-\d+`)
	}
	name := regexp.MustCompile(`\b(?:` + strings.Join(prefixes, "|") + `)-(?:` + strings.Join(standards, "|") + `)-\d+(?:-[a-z][a-z-]*-\d+)?\b`)
	root := filepath.Join("..", "..")
	var files []string
	for _, glob := range []string{"scripts/demo/*.tape", "web/e2e/walkthroughs/*.yaml", "internal/lab/omnibot/*.yaml"} {
		got, err := filepath.Glob(filepath.Join(root, glob))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, got...)
	}
	if len(files) < 100 {
		t.Fatalf("read %d recordings; the globs no longer find the tapes and walkthroughs", len(files))
	}
	seen := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		// A recording that brings up a lab of its own at another size names
		// that lab's rooms; only the recorders' own lab is held to the default.
		if regexp.MustCompile(`--systems [1-9]`).Match(b) && !strings.Contains(string(b), fmt.Sprintf("--systems %d ", DefaultSystems)) {
			continue
		}
		for _, n := range name.FindAllString(string(b), -1) {
			seen++
			if !placed[n] {
				t.Errorf("%s names %s, which the default world (%s at %d systems) does not place", f, n, DefaultScenario, DefaultSystems)
			}
		}
	}
	if seen == 0 {
		t.Fatal("no recording names a system or component of the default world; the pattern no longer reads them")
	}
}
