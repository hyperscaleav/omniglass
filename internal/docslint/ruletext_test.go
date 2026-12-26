package docslint

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestQuotedRuleIsTheShippedOne holds the part of component-outage that the
// expressions page quotes to the rule as it ships, so the page can't teach an
// old expression after the seed changes (#3756).
func TestQuotedRuleIsTheShippedOne(t *testing.T) {
	root := filepath.Join("..", "..")
	page, err := os.ReadFile(filepath.Join(root, "docs", "src", "content", "docs", "concepts", "rules", "expressions.mdx"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile("(?s)part of `component-outage` that reads the\\s+slots: `([^`]+)`").FindSubmatch(page)
	if m == nil {
		t.Fatal("the expressions page no longer quotes component-outage: drop this test with the quote")
	}
	raw, err := os.ReadFile(filepath.Join(root, "docs", "src", "generated", "seed.json"))
	if err != nil {
		t.Fatal(err)
	}
	var seed struct {
		Rules []struct{ Name, Fire string } `json:"system_event_rules"`
	}
	if err := json.Unmarshal(raw, &seed); err != nil {
		t.Fatal(err)
	}
	for _, r := range seed.Rules {
		if r.Name != "component-outage" {
			continue
		}
		if quoted := string(m[1]); !strings.Contains(r.Fire, quoted) {
			t.Errorf("the expressions page quotes\n  %s\nbut component-outage ships as\n  %s", quoted, r.Fire)
		}
		return
	}
	t.Fatal("the seed ships no component-outage rule")
}
