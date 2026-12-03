package lab

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// A driver attach aimed at a simulated address (127.60.0.0/16) is a 409 when
// another component's attach on the same outpost already targets it (#2970).
// The probe replays every walkthrough on one stack, so two walkthroughs that
// type the same simulated address collide: the later one's attach is refused,
// nothing is collected, and its wait for samples times out (#3054: the
// set-up-monitoring walkthrough failed at its Vitals wait because
// fix-an-endpoint-in-place, replayed first, held 127.60.9.9). Each simulated
// address a walkthrough types belongs to that walkthrough alone.
func TestWalkthroughsDoNotShareASimulatedAddress(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "web", "e2e", "walkthroughs", "*.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no walkthrough scripts found; the glob or the layout moved")
	}
	addr := regexp.MustCompile(`\b127\.60\.\d{1,3}\.\d{1,3}\b`)
	holders := map[string]map[string]bool{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range addr.FindAllString(string(b), -1) {
			if holders[a] == nil {
				holders[a] = map[string]bool{}
			}
			holders[a][filepath.Base(f)] = true
		}
	}
	for a, by := range holders {
		if len(by) < 2 {
			continue
		}
		var names []string
		for n := range by {
			names = append(names, n)
		}
		sort.Strings(names)
		t.Errorf("%s is typed by %s: on the probe's one stack the later attach is a 409 and collects nothing; give each walkthrough its own simulated address", a, strings.Join(names, ", "))
	}
}
