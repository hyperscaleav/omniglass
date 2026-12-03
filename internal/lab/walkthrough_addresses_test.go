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
	// Only what a step types counts, never a comment: a full address, or a
	// host typed short (127.60.9) that a later step completes with a suffix (.11).
	typed := regexp.MustCompile(`text:\s*['"]?(\S+?)['"]?\s*\}`)
	full := regexp.MustCompile(`^127\.60\.\d{1,3}\.\d{1,3}$`)
	short := regexp.MustCompile(`^127\.60\.\d{1,3}$`)
	suffix := regexp.MustCompile(`^\.\d{1,3}$`)
	holders := map[string]map[string]bool{}
	hold := func(a, file string) {
		if holders[a] == nil {
			holders[a] = map[string]bool{}
		}
		holders[a][file] = true
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var prefixes, suffixes []string
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "#") {
				continue
			}
			m := typed.FindStringSubmatch(line)
			if m == nil {
				if strings.Contains(line, "127.60.") {
					t.Errorf("%s: a simulated address on a line this guard cannot read as a typed value: %q (write it as `text: <value> }` on one line)", f, strings.TrimSpace(line))
				}
				continue
			}
			switch v := m[1]; {
			case full.MatchString(v):
				hold(v, filepath.Base(f))
			case short.MatchString(v):
				prefixes = append(prefixes, v)
			case suffix.MatchString(v):
				suffixes = append(suffixes, v)
			}
		}
		for i, p := range prefixes {
			if i < len(suffixes) {
				hold(p+suffixes[i], filepath.Base(f))
			} else {
				t.Errorf("%s types the short host %s and no later step completes it", f, p)
			}
		}
	}
	if len(holders) == 0 {
		t.Fatal("no simulated address found in any walkthrough; the pattern no longer reads the scripts")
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
