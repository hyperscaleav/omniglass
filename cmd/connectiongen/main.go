// Command connectiongen renders the connection catalog
// (internal/connection/catalog.yaml) for the two places that name its kinds to
// a person: the docs table (docs/src/generated/connections.json) and the
// console (web/src/lib/connections.gen.ts). Both are committed and reviewed
// like any generated code; TestTheRenderedCatalogIsCurrent fails when one goes
// stale.
package main

import (
	"log"
	"os"

	"github.com/hyperscaleav/omniglass/internal/connection"
)

func main() {
	facts, err := connection.FactsJSON()
	if err != nil {
		log.Fatalf("connectiongen: %v", err)
	}
	for dst, body := range map[string][]byte{
		"docs/src/generated/connections.json": facts,
		"web/src/lib/connections.gen.ts":      connection.WordsTS(),
	} {
		if err := os.WriteFile(dst, body, 0o644); err != nil {
			log.Fatalf("connectiongen: write %s: %v", dst, err)
		}
		log.Printf("wrote the connection catalog to %s", dst)
	}
}
