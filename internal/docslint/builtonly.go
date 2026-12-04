package docslint

import (
	"regexp"
	"strings"
)

// The built-only lint (#3115). The docs describe what Omniglass does today: a
// plan lives in its issue, and a limit of the current build is stated plainly,
// usually as a `Limits today` bullet that links its issue. So a page carries no
// status badge (there is nothing to grade) and no `:::design` fence (there is
// no target prose to set apart). Either one coming back reintroduces the second
// axis the site retired.

var (
	sidebarBadge = regexp.MustCompile(`^\s+badge:`)
	designFence  = regexp.MustCompile(`^\s*:{3,}design\b`)
)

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

// scanBuiltOnly reports a sidebar badge in the frontmatter and a design fence
// opener outside a code block.
func scanBuiltOnly(rel, content string) []Finding {
	var findings []Finding
	end := frontmatterEnd(content)
	inCode := false
	offset := 0
	for i, line := range strings.Split(content, "\n") {
		start := offset
		offset += len(line) + 1
		if end >= 0 && start < end {
			if sidebarBadge.MatchString(line) {
				findings = append(findings, Finding{rel, i + 1, "a page carries no status badge: the docs describe only what is built (#3115)"})
			}
			continue
		}
		if codeFenceDelim.MatchString(line) {
			inCode = !inCode
			continue
		}
		if !inCode && designFence.MatchString(line) {
			findings = append(findings, Finding{rel, i + 1, "no :::design fence: a plan lives in its issue, and a current limit is a `Limits today` bullet linking it (#3115)"})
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
	return findings, err
}
