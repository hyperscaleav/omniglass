package storage

import "testing"

// The most specific override set wins, field by field, and names its
// binding; a field no level sets is the rule's own (#3253).
func TestTheMostSpecificOverrideWinsFieldByField(t *testing.T) {
	t.Parallel()
	high, low := "high", "low"
	if got := overrideValue("rule", nil, &high, &low); got != "high" {
		t.Errorf("value = %q, want the most specific set one", got)
	}
	if got := overrideValue("rule", nil, nil); got != "rule" {
		t.Errorf("value = %q, want the rule's own", got)
	}
	off, on := false, true
	if boundOn(true, true, &off, &on) || !boundOn(true, true, nil, &on) || boundOn(false, true) || boundOn(true, false, &on) {
		t.Error("enabled does not merge: the most specific override, under the rule's own switch, and only where bound")
	}
	sys := &boundLevel{level: "system", bindingID: "b1", sets: map[string]bool{"severity": true}}
	std := &boundLevel{level: "standard", bindingID: "b2", sets: map[string]bool{"severity": true, "fire_criteria": true}}
	got := fieldProvenance(overrideFields, []*boundLevel{sys, std})
	if got["severity"] != (EffectiveField{From: "system", BindingID: "b1"}) || got["fire_criteria"] != (EffectiveField{From: "standard", BindingID: "b2"}) ||
		got["enabled"] != (EffectiveField{From: "rule"}) {
		t.Errorf("provenance = %+v", got)
	}
}
