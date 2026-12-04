package docslint

import "testing"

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

// TestBuiltOnly holds the corpus to it.
func TestBuiltOnly(t *testing.T) {
	findings, err := ScanBuiltOnly()
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	report(t, "built-only", findings, true)
}
