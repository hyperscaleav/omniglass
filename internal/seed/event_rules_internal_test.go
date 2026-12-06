package seed

import (
	"testing"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// TestSeedRulesMeetTheBackfill proves an upgraded fleet's official rules
// meet the seed unchanged (#957): the backfill lowers each stored short form
// to exactly the expression event_rules.yaml now ships, so the first boot
// after the upgrade writes nothing (no version bump, no settle).
func TestSeedRulesMeetTheBackfill(t *testing.T) {
	// The short forms the seed shipped before #957.
	was := map[string][2]rules.Criteria{
		"reachability-lost": {{Op: "eq", Value: []byte(`"down"`)}, {Op: "eq", Value: []byte(`"up"`)}},
	}
	doc, err := parseEventRules(eventRulesYAML)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range doc.Rules {
		old, ok := was[r.Name]
		if !ok {
			continue // a rule new since #957 has no short form to meet
		}
		fire, err := rules.Lower(old[0], rules.LaneProperty, "string")
		if err != nil {
			t.Fatal(err)
		}
		clear, err := rules.Lower(old[1], rules.LaneProperty, "string")
		if err != nil {
			t.Fatal(err)
		}
		if r.FireCriteria.Expr != fire.Expr || r.ClearCriteria == nil || r.ClearCriteria.Expr != clear.Expr {
			t.Errorf("%s ships fire %+v clear %+v, want the backfill's %q and %q", r.Name, r.FireCriteria, r.ClearCriteria, fire.Expr, clear.Expr)
		}
	}
}

// The boot seed spells a rule as the API does (#3329, one model):
// fire_criteria and clear_criteria objects with expr, sustains Go durations.
// The old fire: and clear: strings are refused at load, naming the key.
func TestSeedEventRulesTakeTheAPIShape(t *testing.T) {
	doc, err := parseEventRules(eventRulesYAML)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range doc.Rules {
		if r.FireCriteria.Expr == "" {
			t.Errorf("%s ships no fire_criteria expr", r.Name)
		}
	}
	for _, old := range []string{
		"rules:\n  - name: x\n    sample_key: k\n    fire: 'value > 1'\n    fire_event_type: rule-fired\n",
		"rules:\n  - name: x\n    sample_key: k\n    fire_criteria: {expr: 'value > 1'}\n    clear: 'value < 1'\n    fire_event_type: rule-fired\n",
	} {
		if _, err := parseEventRules([]byte(old)); err == nil {
			t.Errorf("parsed the old spelling %q, want it refused", old)
		}
	}
	got, err := parseEventRules([]byte("rules:\n  - name: x\n    sample_key: k\n    fire_criteria: {expr: 'value > 1'}\n    clear_criteria: {expr: 'value < 1'}\n    fire_sustain: 15s\n    fire_event_type: rule-fired\n"))
	if err != nil {
		t.Fatal(err)
	}
	if r := got.Rules[0]; r.FireCriteria.Expr != "value > 1" || r.ClearCriteria == nil || r.ClearCriteria.Expr != "value < 1" || r.FireSustain != "15s" {
		t.Fatalf("parsed %+v", r)
	}
}
