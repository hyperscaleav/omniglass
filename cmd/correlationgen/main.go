// Command correlationgen renders the shipped correlation rules
// (docs/src/generated/correlation-rules.json) from the boot seed, so the docs
// table is the seed's own list (ADR-4174). The committed JSON is reviewed like
// any generated code; TestDocsCorrelationRulesAreCurrent fails when it goes stale.
package main

import (
	"log"
	"os"
	"path/filepath"

	"github.com/hyperscaleav/omniglass/internal/seed"
)

const dst = "docs/src/generated/correlation-rules.json"

func main() {
	facts, err := seed.CorrelationFactsJSON()
	if err != nil {
		log.Fatalf("correlationgen: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		log.Fatalf("correlationgen: mkdir: %v", err)
	}
	if err := os.WriteFile(dst, facts, 0o644); err != nil {
		log.Fatalf("correlationgen: write %s: %v", dst, err)
	}
	log.Printf("wrote the shipped correlation rules to %s", dst)
}
