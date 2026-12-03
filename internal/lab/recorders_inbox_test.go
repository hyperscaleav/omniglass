package lab

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
)

// The unclaimed-source inbox keys a sender by its address (#1146), and every
// simulated component of an outpost posts from that outpost's address. A
// webhook sender the default world seeds on an outpost posts to its claimed
// endpoint every thirty seconds, and each post lets go of the inbox row held
// for that address. A recording that waits on the inbox for a sender of its
// own must therefore add that sender to an outpost the world seeds no webhook
// sender on, or its row is cleared under it a few seconds in (#3059: the
// webhooks demo failed on the nightly run, and passed on the one before).
func TestInboxRecordingsDoNotShareASeededSendersAddress(t *testing.T) {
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
	sending := map[string]bool{} // outposts whose address a seeded webhook sender posts from
	for _, site := range plan.Sites {
		for _, p := range site.Pushers {
			if p.Webhook && p.IsComponent() {
				sending[scenario.SiteOutpost(site.Name)] = true
			}
		}
	}
	if len(sending) == 0 {
		t.Fatal("the default world seeds no webhook sender; the invariant this test holds is gone, or the plan no longer says so")
	}
	root := filepath.Join("..", "..")
	tapes, err := filepath.Glob(filepath.Join(root, "scripts/demo/*.tape"))
	if err != nil {
		t.Fatal(err)
	}
	add := regexp.MustCompile(`simulation add-component (\S+)`)
	seen := 0
	for _, f := range tapes {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), "unclaimed-source list") {
			continue
		}
		seen++
		for _, m := range add.FindAllStringSubmatch(string(b), -1) {
			if sending[m[1]] {
				t.Errorf("%s adds a sender to %s and then waits on the unclaimed-source inbox, but a webhook sender the default world seeds posts from that outpost's address and clears the row the inbox holds for it; add it to an outpost with no seeded sender (not %v)", f, m[1], keys(sending))
			}
		}
	}
	if seen == 0 {
		t.Fatal("no recording reads the unclaimed-source inbox; the pattern no longer finds one")
	}
}

func keys(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
