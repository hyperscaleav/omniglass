package connection_test

import (
	"os"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/connection"
)

func TestTheRenderedCatalogIsCurrent(t *testing.T) {
	t.Parallel()
	facts, err := connection.FactsJSON()
	if err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string][]byte{
		"../../docs/src/generated/connections.json": facts,
		"../../web/src/lib/connections.gen.ts":      connection.WordsTS(),
	} {
		got, err := os.ReadFile(file)
		if err != nil {
			t.Error(err)
			continue
		}
		if string(got) != string(want) {
			t.Errorf("%s is stale: run make gen", file)
		}
	}
}
