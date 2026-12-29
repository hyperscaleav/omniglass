package storage

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/connection"
)

// The page tells an operator which protocols a rule names for each kind of
// edge. A protocol left out there makes a rule match more than its author
// meant, so the words are held to the catalog.
func TestThePageSaysWhatEachEdgeCarries(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("../../docs/src/content/docs/concepts/fleet/core-entities.mdx")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(strings.Fields(string(b)), " ")
	for _, w := range dependencyWords {
		k, ok := connection.KindByName(w.connection)
		if !ok {
			t.Fatalf("no kind %q in the catalog", w.connection)
		}
		var names []string
		for _, c := range k.Carries {
			names = append(names, "`"+c.Protocol+"`")
		}
		slices.Sort(names)
		edge := "`" + w.kind + "`"
		if w.role != "" {
			edge += " with the role `" + w.role + "`"
		}
		if want := "| " + edge + " | " + strings.Join(names, ", ") + " |"; !strings.Contains(text, want) {
			t.Errorf("core-entities.mdx does not say %q", want)
		}
	}
}
