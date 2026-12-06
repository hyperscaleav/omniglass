package storage

import (
	"slices"
	"testing"
)

// A resource filter matches the name a kind goes by now: a current name is
// itself, a retired one the name its kind writes now, and the calc tiers'
// shared old name both tiers.
func TestCurrentAuditResources(t *testing.T) {
	t.Parallel()
	for in, want := range map[string][]string{
		"component_event_rule":         {"component_event_rule"},
		"event_rule":                   {"component_event_rule"},
		"event_rule_binding":           {"component_event_rule_binding"},
		"component_event_rule_binding": {"component_event_rule_binding"},
		"standard_rule":                {"system_event_rule"},
		"system_event_rule":            {"system_event_rule"},
		"system_event_rule_binding":    {"system_event_rule_binding"},
		"calc_rule":                    {"component_calc_rule", "system_calc_rule"},
		"component_calc_rule":          {"component_calc_rule"},
		"system_calc_rule_binding":     {"system_calc_rule_binding"},
		"auth":                         {"auth"},
	} {
		if got := currentAuditResources(in); !slices.Equal(got, want) {
			t.Errorf("currentAuditResources(%q) = %q, want %q", in, got, want)
		}
	}
}
