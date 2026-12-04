package docslint

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// The built-only lint (#3115). The docs describe what Omniglass does today: a
// plan lives in its issue, and a limit of the current build is stated plainly,
// usually as a `Limits today` bullet that links its issue. So a page carries no
// status badge (there is nothing to grade) and no `:::design` fence (there is
// no target prose to set apart). Either one coming back reintroduces the second
// axis the site retired.
//
// The same scan keeps a page's frontmatter free of screenshot and walkthrough
// recipes (#3121): they are selectors and step lists that bury the prose, so they
// live in the page's sidecar.

var sidebarBadge = regexp.MustCompile(`^\s+badge:`)

// recipeKey is a screenshot or walkthrough recipe declared in a page's
// frontmatter: those live in the page's sidecar (#3121).
var recipeKey = regexp.MustCompile(`^(screenshots|walkthroughs):`)

// frontmatterEnd returns the byte offset of the end of the leading YAML
// frontmatter block (just past its closing `---`), or -1 when the document has
// none.
func frontmatterEnd(content string) int {
	if !strings.HasPrefix(content, "---\n") {
		return -1
	}
	i := strings.Index(content[4:], "\n---")
	if i < 0 {
		return -1
	}
	return 4 + i + len("\n---")
}

// scanBuiltOnly reports a sidebar badge in the frontmatter and every design
// fence, found by Regions so a fence shown inside a code block is not one.
func scanBuiltOnly(rel, content string) []Finding {
	var findings []Finding
	if end := frontmatterEnd(content); end >= 0 {
		for i, line := range strings.Split(content[:end], "\n") {
			if sidebarBadge.MatchString(line) {
				findings = append(findings, Finding{rel, i + 1, "a page carries no status badge: the docs describe only what is built (#3115)"})
			}
			if m := recipeKey.FindStringSubmatch(line); m != nil {
				findings = append(findings, Finding{rel, i + 1, "a page's frontmatter carries no `" + m[1] + ":` recipe: it lives in the sidecar " + filepath.ToSlash(sidecarRel(rel)) + " (#3121)"})
			}
		}
	}
	for _, r := range Regions(content) {
		if r.Fenced {
			findings = append(findings, Finding{rel, r.StartLine, "no :::design fence: a plan lives in its issue, and a current limit is a `Limits today` bullet linking it (#3115)"})
		}
	}
	return findings
}

// ScanBuiltOnly runs the built-only lint over every docs page.
func ScanBuiltOnly() ([]Finding, error) {
	var findings []Finding
	err := walkDocs(func(rel, content string) error {
		if isFragmentFile(rel) {
			return nil
		}
		findings = append(findings, scanBuiltOnly(rel, content)...)
		return nil
	})
	if err != nil {
		return findings, err
	}
	return append(findings, retiredDirFindings(filepath.Join(DocsRoot, ".."))...), nil
}

// retiredContentDirs are content directories the docs retired (ADR-3115): a
// file there renders nowhere, so one coming back is a PR written against the
// old process.
var retiredContentDirs = map[string]string{
	"build-log": "the build log is retired (ADR-3115): the release notes carry what shipped, so delete this entry",
}

// retiredDirFindings reports every file under a retired content directory
// beside contentRoot (docs/src/content).
func retiredDirFindings(contentRoot string) []Finding {
	var findings []Finding
	for dir, why := range retiredContentDirs {
		entries, err := os.ReadDir(filepath.Join(contentRoot, dir))
		if err != nil {
			continue
		}
		for _, e := range entries {
			findings = append(findings, Finding{filepath.ToSlash(filepath.Join("..", dir, e.Name())), 1, why})
		}
	}
	return findings
}
