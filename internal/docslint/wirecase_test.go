package docslint

import (
	"strings"
	"testing"
)

// TestCamelVariants pins how a served snake_case name becomes the camelCase
// spelling a docs page must not use (#3028): only names with an underscore have
// one, and a variant the API itself serves (an AG-UI field) is not a finding.
func TestCamelVariants(t *testing.T) {
	got := camelVariants(map[string]bool{
		"page_token": true, "include_cleared": true, "name": true, "limit": true,
		"thread_id": true, "threadId": true,
	})
	for want, from := range map[string]string{"pageToken": "page_token", "includeCleared": "include_cleared"} {
		if got[want] != from {
			t.Errorf("variant %q = %q, want %q (all: %v)", want, got[want], from, got)
		}
	}
	for _, not := range []string{"name", "limit", "threadId"} {
		if _, ok := got[not]; ok {
			t.Errorf("%q must not be a variant: %v", not, got)
		}
	}
}

// TestPlannedNamesHaveVariants pins that the target names no route serves yet
// (order_by, page_size) still have their camelCase spelling refused, the pair the
// ticket was filed for, which an OpenAPI-only derivation would miss.
func TestPlannedNamesHaveVariants(t *testing.T) {
	served := map[string]bool{}
	for _, n := range plannedNames {
		served[n] = true
	}
	v := camelVariants(served)
	for _, want := range []string{"orderBy", "pageSize"} {
		if _, ok := v[want]; !ok {
			t.Errorf("%q is not refused: %v", want, v)
		}
	}
}

// TestScanWireCase pins the line rule: a camelCase variant of a served name is a
// finding; the snake_case name, a longer identifier containing it, a
// component prop, bare prose and a function signature are not (only a bare
// inline code span names a parameter).
func TestScanWireCase(t *testing.T) {
	v := map[string]string{"pageToken": "page_token", "pageSize": "page_size", "includeCleared": "include_cleared"}
	cases := []struct {
		line string
		want int
	}{
		{"Lists take `includeCleared` to show history.", 1},
		{"`orderBy` / `pageSize`", 1},
		{"Lists take `include_cleared`.", 0},
		{"the pageTokenCache key", 0},
		{"<ListShell pageSize={PAGE_SIZE}>", 0},
		{"A bare mention of pageSize in prose is not a named parameter", 0},
		{"`EffectiveProperties(ownerKind, ownerID)`", 0},
	}
	for _, c := range cases {
		if got := scanWireCase(c.line, v); len(got) != c.want {
			t.Errorf("scanWireCase(%q) = %v, want %d", c.line, got, c.want)
		}
	}
	if !strings.Contains(scanWireCase("`pageToken`", v)[0], "page_token") {
		t.Errorf("a finding names the snake_case spelling to use")
	}
}

// TestDocsNameNoCamelCaseWireParameter runs the rule over the real docs, with
// the names read from the generated OpenAPI document, enforced (#3028).
func TestDocsNameNoCamelCaseWireParameter(t *testing.T) {
	findings, err := ScanWireCase()
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	report(t, "wire-case", findings, true)
}
