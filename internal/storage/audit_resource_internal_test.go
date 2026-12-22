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
		"identity_binding":             {"identity_binding"},
		"relationship":                 {"relationship"},
		"system_member":                {"relationship"},
		"system_slot_assignment":       {"slot_fill"},
		"slot_fill":                    {"slot_fill"},
		"auth":                         {"auth"},
	} {
		if got := currentAuditResources(in); !slices.Equal(got, want) {
			t.Errorf("currentAuditResources(%q) = %q, want %q", in, got, want)
		}
	}
}

// The retired names, each with the names it now matches, are one map the API
// sends the console, so a typed filter resolves the way the server's does.
func TestRetiredAuditResourceNames(t *testing.T) {
	t.Parallel()
	got := RetiredAuditResourceNames()
	for old := range retiredAuditResources {
		if !slices.Equal(got[old], currentAuditResources(old)) {
			t.Errorf("%s maps to %q, want %q", old, got[old], currentAuditResources(old))
		}
	}
	if !slices.Equal(got["calc_rule"], []string{"component_calc_rule", "system_calc_rule"}) {
		t.Errorf("calc_rule maps to %q, want both calc tiers", got["calc_rule"])
	}
	if len(got) != len(retiredAuditResources)+1 {
		t.Errorf("%d retired names, want %d", len(got), len(retiredAuditResources)+1)
	}
}
