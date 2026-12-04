package docslint

import (
	"path/filepath"
	"testing"
)

func TestScanBuiltOnlyRefusesBadgesAndFences(t *testing.T) {
	clean := "---\ntitle: T\nsidebar:\n  order: 3\n---\n\nProse.\n\n```markdown\n:::design[shown, not used]\n:::\n```\n\n:::note\nAn aside is fine.\n:::\n"
	if fs := scanBuiltOnly("p.md", clean); len(fs) != 0 {
		t.Fatalf("a clean page: %s", texts(fs))
	}
	badged := "---\ntitle: T\nsidebar:\n  badge:\n    text: Partial\n    variant: note\n---\n\nProse.\n"
	wantFinding(t, scanBuiltOnly("p.md", badged), "p.md", "no status badge")
	fenced := "---\ntitle: T\n---\n\nProse.\n\n:::design[A target, tracked in #1]\nLater.\n:::\n"
	wantFinding(t, scanBuiltOnly("p.md", fenced), "p.md", "no :::design fence")
}

// TestScanBuiltOnlyRefusesRecipesInFrontmatter pins #3121: a page's screenshot and
// walkthrough recipes live in its sidecar, so either key in the frontmatter is
// refused and the finding names the sidecar to move it to.
func TestScanBuiltOnlyRefusesRecipesInFrontmatter(t *testing.T) {
	shots := "---\ntitle: T\nscreenshots:\n  - id: a\n    path: /web/x\n    alt: A\n---\n\n::screenshot{#a}\n"
	wantFinding(t, scanBuiltOnly("operator/p.md", shots), "operator/p.md", "docs/src/content/shots/operator/p.yaml")
	walks := "---\ntitle: T\nwalkthroughs:\n  - id: w\n---\n\n::walkthrough{#w}\n"
	wantFinding(t, scanBuiltOnly("admin/q.mdx", walks), "admin/q.mdx", "docs/src/content/shots/admin/q.yaml")
	// The key quoted in the body (this page teaches the format) is not a recipe.
	quoted := "---\ntitle: T\n---\n\n```yaml\nscreenshots:\n  - id: a\n```\n"
	if fs := scanBuiltOnly("p.md", quoted); len(fs) != 0 {
		t.Fatalf("a quoted key: %s", texts(fs))
	}
}

// TestBuiltOnly holds the corpus to it.
func TestBuiltOnly(t *testing.T) {
	findings, err := ScanBuiltOnly()
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	report(t, "built-only", findings, true)
}

// TestRetiredDirFindingsRefusesABuildLogEntry pins the guard against a retired
// content directory coming back: a build-log entry written by a PR that predates
// ADR-3115 renders nowhere, so the lint names it.
func TestRetiredDirFindingsRefusesABuildLogEntry(t *testing.T) {
	root := t.TempDir()
	if fs := retiredDirFindings(root); len(fs) != 0 {
		t.Fatalf("no build-log directory: %s", texts(fs))
	}
	writeFile(t, filepath.Join(root, "build-log", "2026-12-04-x.md"), "---\ntitle: X\n---\n")
	wantFinding(t, retiredDirFindings(root), "build-log/2026-12-04-x.md", "the build log is retired")
}
