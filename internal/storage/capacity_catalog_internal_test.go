package storage

import (
	"reflect"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// lampOut is a component rule on lamp-state, firing on its value.
func lampOut() EventRule {
	return EventRule{ID: "r1", Name: "lamp-out", SampleKey: "lamp-state", Enabled: true, Severity: "average",
		FireCriteria: rules.Criteria{Expr: `value == "off"`}, FireSustain: 30 * time.Second}
}

var catalogEffects = map[string]string{"average": "degraded", "high": "outage"}

// A rule applies to the products it is bound to (#3619): bound to a and b,
// its snapshot names a and b, and no product it is not bound to.
func TestACatalogRuleNamesTheProductsItIsBoundTo(t *testing.T) {
	t.Parallel()
	got := boundComponentRules([]EventRule{lampOut()}, []catalogEventBinding{
		{RuleID: "r1", Product: "b"}, {RuleID: "r1", Product: "a"},
	}, catalogEffects)
	if len(got) != 1 || !reflect.DeepEqual(got[0].Products, []string{"a", "b"}) || len(got[0].Transports) != 0 {
		t.Fatalf("got %+v, want one rule bound to a and b", got)
	}
	if got[0].Key != "lamp-state" || !got[0].Fires || got[0].Effect != "degraded" || got[0].FireSustainS != 30 {
		t.Errorf("rule %+v", got[0])
	}
}

// A binding switched off for a product drops that product; a rule switched
// off everywhere, or bound nowhere, is left out.
func TestACatalogRuleDropsAProductItIsSwitchedOffFor(t *testing.T) {
	t.Parallel()
	off, on := false, true
	got := boundComponentRules([]EventRule{lampOut()}, []catalogEventBinding{
		{RuleID: "r1", Product: "a"}, {RuleID: "r1", Product: "b", Enabled: &off},
	}, catalogEffects)
	if len(got) != 1 || !reflect.DeepEqual(got[0].Products, []string{"a"}) {
		t.Fatalf("got %+v, want lamp-out bound to a alone", got)
	}
	disabled := lampOut()
	disabled.Enabled = false
	if got := boundComponentRules([]EventRule{disabled}, []catalogEventBinding{{RuleID: "r1", Product: "a", Enabled: &on}}, catalogEffects); len(got) != 0 {
		t.Errorf("a rule switched off globally: %+v, want none", got)
	}
	if got := boundComponentRules([]EventRule{lampOut()}, []catalogEventBinding{{RuleID: "r1", Product: "a", Enabled: &off}}, catalogEffects); len(got) != 0 {
		t.Errorf("a rule switched off at its one binding: %+v, want none", got)
	}
	if got := boundComponentRules([]EventRule{lampOut()}, nil, catalogEffects); len(got) != 0 {
		t.Errorf("a rule bound nowhere: %+v, want none", got)
	}
}

// A binding's overrides are honored: a product whose binding names another
// severity, or criteria and a sustain of its own, gets its own entry of the
// rule, read as that binding makes it.
func TestACatalogRuleReadsEachBindingsOverrides(t *testing.T) {
	t.Parallel()
	high := "high"
	byInstance := rules.Criteria{Expr: `value == "off" && instance == "lamp-1"`}
	hold := int64(90 * time.Second / time.Microsecond)
	got := boundComponentRules([]EventRule{lampOut()}, []catalogEventBinding{
		{RuleID: "r1", Product: "a"},
		{RuleID: "r1", Product: "b", Severity: &high},
		{RuleID: "r1", Product: "c", Severity: &high},
		{RuleID: "r1", Product: "d", Fire: &byInstance, FireUs: &hold},
		{RuleID: "r1", Transport: "icmp"},
	}, catalogEffects)
	if len(got) != 3 {
		t.Fatalf("got %+v, want three entries", got)
	}
	if !reflect.DeepEqual(got[0].Products, []string{"a"}) || !reflect.DeepEqual(got[0].Transports, []string{"icmp"}) || got[0].Effect != "degraded" {
		t.Errorf("the rule as written: %+v", got[0])
	}
	if !reflect.DeepEqual(got[1].Products, []string{"b", "c"}) || got[1].Effect != "outage" || len(got[1].Transports) != 0 {
		t.Errorf("the rule at high severity: %+v", got[1])
	}
	if !reflect.DeepEqual(got[2].Products, []string{"d"}) || got[2].Fires || got[2].FireSustainS != 90 {
		t.Errorf("the rule reading the instance: %+v", got[2])
	}
}
