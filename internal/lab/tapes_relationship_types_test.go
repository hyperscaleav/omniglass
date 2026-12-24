package lab

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/relationship"
)

// A recorded demo is a test, but a tape is only played when someone records it.
// A type the CLI no longer takes (the old observation type, #4024) stayed in two
// tapes until a person read them. Each tape's relationship create commands must
// name a type a person can make by hand: a shipped type, and not membership,
// which is made through a system's members.
func TestTapesMakeRelationshipsOfATypeTheCLITakes(t *testing.T) {
	var takes []string
	for _, name := range relationship.Names() {
		if name != "membership" {
			takes = append(takes, name)
		}
	}
	tapes, err := filepath.Glob(filepath.Join("..", "..", "scripts/demo/*.tape"))
	if err != nil {
		t.Fatal(err)
	}
	create := regexp.MustCompile(`omniglass relationship create\b[^\n]*`)
	typeFlag := regexp.MustCompile(`--type[ =]([A-Za-z0-9_-]+)`)
	seen := 0
	for _, f := range tapes {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, cmd := range create.FindAllString(string(b), -1) {
			seen++
			m := typeFlag.FindStringSubmatch(cmd)
			if m == nil {
				t.Errorf("%s makes a relationship with no --type: %s", f, strings.TrimSpace(cmd))
			} else if !slices.Contains(takes, m[1]) {
				t.Errorf("%s makes a relationship of type %q, which the CLI does not take; use one of %v", f, m[1], takes)
			}
		}
	}
	if seen == 0 {
		t.Fatal("no tape makes a relationship; the pattern no longer finds one")
	}
}
