package docslint

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// The label lint (#3145). The sidebar is generated from the docs tree, so a
// page's title is its sidebar label, and the labels follow one convention:
//
//   - a page is a noun phrase: no leading "The", "A" or "Your", no trailing "?";
//   - a page carries no sidebar.label of its own (the title is the label);
//   - the first page of a section or group, by sidebar.order, is "Overview";
//   - a title appears once within a section ("Overview" aside, which every
//     group opens with).
//
// The generated Reference section and the site's splash page are outside it.

// overviewTitle is the title of the page a section or group opens with.
const overviewTitle = "Overview"

// labelExempt is a top-level path the label lint does not read: the generated
// reference, listed by hand in the sidebar config.
var labelExempt = map[string]bool{"reference": true}

// labelPage is one page's sidebar facts.
type labelPage struct {
	rel   string // relative to the docs root, slash-separated
	title string
	label string // sidebar.label, if any
	order float64
}

// readLabelPage reads a page's title, sidebar.label and sidebar.order.
func readLabelPage(rel, content string) (labelPage, error) {
	p := labelPage{rel: rel, order: math.Inf(1)}
	end := frontmatterEnd(content)
	if end < 0 {
		return p, fmt.Errorf("%s: no frontmatter", rel)
	}
	var fm struct {
		Title   string `yaml:"title"`
		Sidebar struct {
			Label string   `yaml:"label"`
			Order *float64 `yaml:"order"`
		} `yaml:"sidebar"`
	}
	if err := yaml.Unmarshal([]byte(content[4:end-len("\n---")]), &fm); err != nil {
		return p, fmt.Errorf("%s: %v", rel, err)
	}
	p.title, p.label = fm.Title, fm.Sidebar.Label
	if fm.Sidebar.Order != nil {
		p.order = *fm.Sidebar.Order
	}
	return p, nil
}

// ScanLabels runs the label lint over the docs tree.
func ScanLabels() ([]Finding, error) {
	var pages []labelPage
	err := filepath.WalkDir(DocsRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(DocsRoot, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if labelExempt[rel] {
				return filepath.SkipDir
			}
			return nil
		}
		ext := filepath.Ext(rel)
		if (ext != ".md" && ext != ".mdx") || !strings.Contains(rel, "/") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		p, err := readLabelPage(rel, string(b))
		if err != nil {
			return err
		}
		pages = append(pages, p)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return scanLabels(pages), nil
}

// scanLabels holds a set of pages (every one inside a section directory) to the
// label convention.
func scanLabels(pages []labelPage) []Finding {
	var findings []Finding
	for _, p := range pages {
		for _, lead := range []string{"The ", "A ", "Your "} {
			if strings.HasPrefix(p.title, lead) {
				findings = append(findings, Finding{p.rel, 1, fmt.Sprintf("title %q starts with %q: a page is a noun phrase, with no leading article or \"your\"", p.title, strings.TrimSpace(lead))})
			}
		}
		if strings.HasSuffix(p.title, "?") {
			findings = append(findings, Finding{p.rel, 1, fmt.Sprintf("title %q is a question: a page is a noun phrase", p.title)})
		}
		if p.label != "" && p.label != p.title {
			findings = append(findings, Finding{p.rel, 1, fmt.Sprintf("sidebar.label %q differs from the title %q: the title is the sidebar label, so drop sidebar.label", p.label, p.title)})
		}
	}

	// Duplicate titles within a section.
	seen := map[string]string{}
	for _, p := range pages {
		if p.title == overviewTitle {
			continue
		}
		key := strings.SplitN(p.rel, "/", 2)[0] + "\x00" + p.title
		if first, ok := seen[key]; ok {
			findings = append(findings, Finding{p.rel, 1, fmt.Sprintf("title %q is already used by %s: a label appears once within a section", p.title, first)})
			continue
		}
		seen[key] = p.rel
	}

	// Each section and group opens with its Overview.
	for _, dir := range labelDirs(pages) {
		first, isPage := firstEntry(pages, dir)
		switch {
		case !isPage:
			findings = append(findings, Finding{dir + "/", 1, fmt.Sprintf("the first entry is the group %s/, not a page: a section or group opens with its %q page (give it the lowest sidebar.order)", first.rel, overviewTitle)})
		case first.title != overviewTitle:
			findings = append(findings, Finding{first.rel, 1, fmt.Sprintf("%s/ opens with %q: a section or group opens with a page titled %q (give it the lowest sidebar.order)", dir, first.title, overviewTitle)})
		}
	}
	return findings
}

// labelDirs is every directory that holds a page, sorted.
func labelDirs(pages []labelPage) []string {
	set := map[string]bool{}
	for _, p := range pages {
		for d := filepath.ToSlash(filepath.Dir(p.rel)); d != "."; d = filepath.ToSlash(filepath.Dir(d)) {
			set[d] = true
		}
	}
	dirs := make([]string, 0, len(set))
	for d := range set {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	return dirs
}

// firstEntry is what the sidebar shows first in dir, sorting as Starlight's
// autogenerate does: by sidebar.order (a subdirectory takes its lowest page's),
// then by path. It returns the page, or, when a subdirectory sorts first, a page
// whose rel names that subdirectory and false.
func firstEntry(pages []labelPage, dir string) (labelPage, bool) {
	type entry struct {
		name   string
		order  float64
		page   labelPage
		isPage bool
	}
	entries := map[string]*entry{}
	for _, p := range pages {
		if !strings.HasPrefix(p.rel, dir+"/") {
			continue
		}
		rest := strings.TrimPrefix(p.rel, dir+"/")
		if i := strings.Index(rest, "/"); i >= 0 {
			name := dir + "/" + rest[:i]
			e := entries[name]
			if e == nil {
				e = &entry{name: name, order: math.Inf(1)}
				entries[name] = e
			}
			e.order = math.Min(e.order, p.order)
			continue
		}
		entries[p.rel] = &entry{name: strings.TrimSuffix(p.rel, filepath.Ext(p.rel)), order: p.order, page: p, isPage: true}
	}
	var best *entry
	for _, e := range entries {
		if best == nil || e.order < best.order || (e.order == best.order && e.name < best.name) {
			best = e
		}
	}
	if best.isPage {
		return best.page, true
	}
	return labelPage{rel: best.name}, false
}
