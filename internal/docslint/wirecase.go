package docslint

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// The wire-case gate (#3028): the API's query parameters and body fields are
// snake_case (page_token, validate_only), while a custom method's verb in the
// URL is lowerCamelCase (:checkName). A docs page that names the camelCase
// spelling of a served parameter teaches a contributor to break that
// convention, so the names are read from the generated OpenAPI document (never
// a hand-kept list that has to grow with the API) and a page that writes the
// camelCase variant of any of them fails.
//
// A variant the API itself serves (the AG-UI run input's threadId, a protocol's
// own shape) is not a finding, and the append-only log fragments are historical
// (vocabularyAllowed), as for the vocabulary lint.

// OpenAPIPath is the generated OpenAPI document, relative to this package.
var OpenAPIPath = filepath.Join("..", "..", "api", "openapi.json")

// codeSpan is an inline code span holding one bare identifier: the way a page
// names a parameter or field (`page_token`). Fenced code is skipped (it holds
// the console's and the server's own identifiers), and so is an identifier
// inside a longer span such as `EffectiveProperties(ownerKind, ownerID)`, a
// function signature rather than a wire name.
var codeSpan = regexp.MustCompile("`([A-Za-z][A-Za-z0-9]*)`")

// wireCaseAllowed excuses a bare span that is a code identifier, not a wire
// name, with the reason. Keyed by page (relative to the docs root) and name.
var wireCaseAllowed = map[string]string{
	filepath.Join("..", "..", "..", "..", ".claude", "skills", "assess-ui", "references", "design-system.md") + "|labelGenerated": "a retired console function, named to say it is gone",
}

// plannedNames are the snake_case names the API pages describe as its target
// (architecture/api.md, the AIP list parameters, #522 and #1011) but that no
// route serves yet, so the OpenAPI document cannot supply them. They are the
// names #3028 was filed for; once a route serves one, it is in the document and
// its entry here is redundant, not wrong.
var plannedNames = []string{"order_by", "page_size", "update_mask", "validate_only", "expected_name"}

// servedNames reads every query parameter name and every schema property name
// from an OpenAPI document.
func servedNames(doc []byte) (map[string]bool, error) {
	var d struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
		Comps struct {
			Schemas map[string]struct {
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"schemas"`
			Parameters map[string]struct {
				Name string `json:"name"`
				In   string `json:"in"`
			} `json:"parameters"`
		} `json:"components"`
	}
	if err := json.Unmarshal(doc, &d); err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, s := range d.Comps.Schemas {
		for name := range s.Properties {
			out[name] = true
		}
	}
	for _, p := range d.Comps.Parameters {
		if p.In == "query" {
			out[p.Name] = true
		}
	}
	for _, item := range d.Paths {
		for _, op := range item {
			var o struct {
				Parameters []struct {
					Name string `json:"name"`
					In   string `json:"in"`
				} `json:"parameters"`
			}
			if json.Unmarshal(op, &o) != nil {
				continue
			}
			for _, p := range o.Parameters {
				if p.In == "query" {
					out[p.Name] = true
				}
			}
		}
	}
	return out, nil
}

// camelVariants maps each camelCase spelling of a served snake_case name to that
// name. A name with no underscore has no variant, and a variant that is itself a
// served name is dropped.
func camelVariants(served map[string]bool) map[string]string {
	out := map[string]string{}
	for name := range served {
		if !strings.Contains(name, "_") {
			continue
		}
		parts := strings.Split(name, "_")
		var b strings.Builder
		b.WriteString(parts[0])
		for _, p := range parts[1:] {
			if p == "" {
				continue
			}
			b.WriteString(strings.ToUpper(p[:1]) + p[1:])
		}
		v := b.String()
		if v != name && !served[v] {
			out[v] = name
		}
	}
	return out
}

// scanWireCase returns one message per bare code span on a line that is a
// camelCase variant of a served name. Pure, so the rule is testable without a
// corpus.
func scanWireCase(line string, variants map[string]string) []string {
	var out []string
	for _, m := range codeSpan.FindAllStringSubmatch(line, -1) {
		if snake, ok := variants[m[1]]; ok {
			out = append(out, m[1]+" is not a name the API serves: write "+snake+" (parameters and fields are snake_case; only a custom verb in the URL is lowerCamelCase)")
		}
	}
	return out
}

// ScanWireCase runs the gate over the docs corpus.
func ScanWireCase() ([]Finding, error) {
	doc, err := os.ReadFile(OpenAPIPath)
	if err != nil {
		return nil, err
	}
	served, err := servedNames(doc)
	if err != nil {
		return nil, err
	}
	for _, n := range plannedNames {
		served[n] = true
	}
	variants := camelVariants(served)
	var findings []Finding
	err = walkDocs(func(rel, content string) error {
		if vocabularyAllowed(rel) {
			return nil
		}
		fenced := false
		for i, line := range strings.Split(content, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "```") {
				fenced = !fenced
				continue
			}
			if fenced {
				continue
			}
			for _, text := range scanWireCase(line, variants) {
				if _, ok := wireCaseAllowed[rel+"|"+strings.Fields(text)[0]]; ok {
					continue
				}
				findings = append(findings, Finding{File: rel, Line: i + 1, Text: text})
			}
		}
		return nil
	})
	return findings, err
}
