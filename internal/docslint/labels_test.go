package docslint

import (
	"math"
	"testing"
)

// page is a test page: its path, title and sidebar.order.
func page(rel, title string, order float64) labelPage {
	return labelPage{rel: rel, title: title, order: order}
}

// cleanSection is a section that keeps the convention: an Overview first, then
// a group that opens with its own Overview.
func cleanSection() []labelPage {
	return []labelPage{
		page("guide/index.md", "Overview", 0),
		page("guide/basics/index.mdx", "Overview", 100),
		page("guide/basics/sign-in.md", "Sign-in", 101),
		page("guide/basics/search.md", "Search", 102),
		page("guide/setup/index.mdx", "Overview", 200),
		page("guide/setup/templates.md", "Templates", 201),
	}
}

func TestScanLabelsPassesTheConvention(t *testing.T) {
	if fs := scanLabels(cleanSection()); len(fs) != 0 {
		t.Errorf("a clean section has findings:\n%s", texts(fs))
	}
}

func TestScanLabelsRefusesALeadingArticleOrYourOrAQuestion(t *testing.T) {
	for _, title := range []string{"The lab", "A first look", "Your inbox", "What is a lab?"} {
		pages := append(cleanSection(), page("guide/setup/x.md", title, 202))
		wantFinding(t, scanLabels(pages), "guide/setup/x.md", title)
	}
	// A word that only starts like an article is a noun.
	pages := append(cleanSection(), page("guide/setup/x.md", "Audit trail", 202), page("guide/setup/y.md", "Theming", 203))
	if fs := scanLabels(pages); len(fs) != 0 {
		t.Errorf("a noun phrase was refused:\n%s", texts(fs))
	}
}

func TestScanLabelsRefusesASidebarLabelThatDiffers(t *testing.T) {
	pages := cleanSection()
	pages[2].label = "Sign in"
	wantFinding(t, scanLabels(pages), "guide/basics/sign-in.md", `sidebar.label "Sign in" differs`)
	pages[2].label = "Sign-in"
	if fs := scanLabels(pages); len(fs) != 0 {
		t.Errorf("a label equal to the title was refused:\n%s", texts(fs))
	}
}

func TestScanLabelsRefusesAGroupWithoutItsOverviewFirst(t *testing.T) {
	// The overview is titled otherwise.
	pages := cleanSection()
	pages[1].title = "Basics"
	wantFinding(t, scanLabels(pages), "guide/basics/index.mdx", `guide/basics/ opens with "Basics"`)

	// A page sorts before the overview.
	pages = cleanSection()
	pages[3].order = 99
	wantFinding(t, scanLabels(pages), "guide/basics/search.md", `guide/basics/ opens with "Search"`)

	// A group with no order at all sorts by path, and its pages carry none.
	pages = append(cleanSection(), page("guide/extra/alpha.md", "Alpha", math.Inf(1)), page("guide/extra/index.md", "Overview", math.Inf(1)))
	wantFinding(t, scanLabels(pages), "guide/extra/alpha.md", `guide/extra/ opens with "Alpha"`)

	// A subgroup sorts before the section's overview.
	pages = cleanSection()
	pages[0].order = 150
	wantFinding(t, scanLabels(pages), "guide/", "the first entry is the group guide/basics")
}

func TestScanLabelsRefusesADuplicateTitleWithinASection(t *testing.T) {
	pages := append(cleanSection(), page("guide/setup/search.md", "Search", 202))
	wantFinding(t, scanLabels(pages), "guide/setup/search.md", `title "Search" is already used by guide/basics/search.md`)

	// The same title in another section, and Overview anywhere, are fine.
	pages = append(cleanSection(), page("other/index.md", "Overview", 0), page("other/search.md", "Search", 1))
	if fs := scanLabels(pages); len(fs) != 0 {
		t.Errorf("a title reused across sections was refused:\n%s", texts(fs))
	}
}

func TestReadLabelPageReadsTheFrontmatter(t *testing.T) {
	p, err := readLabelPage("guide/x.md", "---\ntitle: \"Roles, groups and grants\"\ndescription: x\nsidebar:\n  label: Roles\n  order: 102\n---\n\nBody.\n")
	if err != nil {
		t.Fatal(err)
	}
	if p.title != "Roles, groups and grants" || p.label != "Roles" || p.order != 102 {
		t.Errorf("read %+v", p)
	}
	p, err = readLabelPage("guide/y.md", "---\ntitle: Y\n---\n")
	if err != nil {
		t.Fatal(err)
	}
	if !math.IsInf(p.order, 1) {
		t.Errorf("a page with no order sorts last, got %v", p.order)
	}
}

// TestLabels holds the corpus to the label convention.
func TestLabels(t *testing.T) {
	findings, err := ScanLabels()
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	report(t, "label", findings, true)
}
