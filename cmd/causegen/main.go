// Command causegen renders the defined causes of an alarm
// (docs/src/generated/causes.json) from internal/correlate, the list the server
// names a root alarm by (ADR-3737), so the docs table is the code's own list.
// The committed JSON is reviewed like any generated code; TestDocsCausesAreCurrent
// fails when it goes stale.
package main

import (
	"log"
	"os"
	"path/filepath"

	"github.com/hyperscaleav/omniglass/internal/correlate"
)

const dst = "docs/src/generated/causes.json"

func main() {
	facts, err := correlate.FactsJSON()
	if err != nil {
		log.Fatalf("causegen: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		log.Fatalf("causegen: mkdir: %v", err)
	}
	if err := os.WriteFile(dst, facts, 0o644); err != nil {
		log.Fatalf("causegen: write %s: %v", dst, err)
	}
	log.Printf("wrote the defined causes to %s", dst)
}
