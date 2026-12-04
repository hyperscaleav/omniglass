// Command mcpgen generates the MCP tool catalog from the committed OpenAPI
// document (api/openapi.json), the sibling of cligen in the generation pipeline
// (#1162, ADR-1162). It is run by `make gen`. Every operation stamped with the
// x-omniglass-mcp extension in Go becomes one tool; the builder and renderers
// live in internal/mcp/mcpgen so the drift test can run them too. It writes the
// Go catalog the server serves (internal/mcp/catalog_gen.go) and the docs
// reference pages (an index and one page per resource under
// docs/src/content/docs/reference/mcp/), and the skills reference page
// (reference/mcp/skills.md) from the embedded skills, all
// committed and reviewed like code.
package main

import (
	"log"
	"os"
	"path/filepath"

	"github.com/hyperscaleav/omniglass/internal/mcp/mcpgen"
	"github.com/hyperscaleav/omniglass/internal/mcp/skills"
)

func main() {
	raw, err := os.ReadFile("api/openapi.json")
	if err != nil {
		log.Fatalf("mcpgen: read spec: %v", err)
	}
	defs, err := mcpgen.Build(raw)
	if err != nil {
		log.Fatalf("mcpgen: %v", err)
	}
	src, err := mcpgen.RenderGo(defs)
	if err != nil {
		log.Fatalf("mcpgen: render catalog: %v", err)
	}
	const catalog = "internal/mcp/catalog_gen.go"
	if err := os.WriteFile(catalog, src, 0o644); err != nil {
		log.Fatalf("mcpgen: write catalog: %v", err)
	}
	const dir = "docs/src/content/docs/reference/mcp"
	// The pages are one per resource, so a resource that shrinks away leaves a
	// stale file behind: clear the generated tool pages before writing them.
	if err := os.MkdirAll(filepath.Join(dir, "tools"), 0o755); err != nil {
		log.Fatalf("mcpgen: docs dir: %v", err)
	}
	stale, _ := filepath.Glob(filepath.Join(dir, "tools", "*.md"))
	for _, f := range stale {
		if err := os.Remove(f); err != nil {
			log.Fatalf("mcpgen: remove stale page: %v", err)
		}
	}
	pages := mcpgen.RenderDocs(defs)
	for _, p := range pages {
		if err := os.WriteFile(filepath.Join(dir, p.Path), p.Body, 0o644); err != nil {
			log.Fatalf("mcpgen: write docs page: %v", err)
		}
	}
	skillsPage := filepath.Join(dir, "skills.md")
	if err := os.WriteFile(skillsPage, mcpgen.RenderSkills(defs, skills.All()), 0o644); err != nil {
		log.Fatalf("mcpgen: write skills page: %v", err)
	}
	log.Printf("wrote %s, %d pages under %s and %s (%d tools, %d skills)", catalog, len(pages), dir, skillsPage, len(defs), len(skills.All()))
}
