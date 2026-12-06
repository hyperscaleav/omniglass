package storage

import (
	"slices"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

func ptr[T any](v T) *T { return &v }

// A rule applies where a binding reaches it, and its bindings merge field by
// field, the most specific set override winning: the component's, then the
// product's or the transport's, then the rule's own (#3252). The rule's own
// enabled stays the global switch.
func TestEffectiveRuleMergesMostSpecificFirst(t *testing.T) {
	t.Parallel()
	r := EventRule{ID: "r", Enabled: true, Severity: "high", FireCriteria: rules.Criteria{Expr: "value == 1"}, FireSustain: time.Second}
	comp := &bindingRow{ID: "c", Rule: "r", Level: bindComponent, Severity: ptr("warning"), AtUs: 7}
	prod := &bindingRow{ID: "p", Rule: "r", Level: bindProduct, Severity: ptr("low"), FireUs: ptr(int64(60_000_000)),
		Fire: &rules.Criteria{Expr: "value == 2"}, AtUs: 9}
	for name, tc := range map[string]struct {
		rule     EventRule
		levels   []*bindingRow
		on       bool
		severity string
		sustain  time.Duration
		fire     string
		from     string
	}{
		"unbound evaluates nowhere":            {r, []*bindingRow{nil, nil, nil}, false, "high", time.Second, "value == 1", ""},
		"a product binding inherits the rule":  {r, []*bindingRow{nil, {ID: "p", Rule: "r", Level: bindProduct}, nil}, true, "high", time.Second, "value == 1", ""},
		"the product's overrides":              {r, []*bindingRow{nil, prod, nil}, true, "low", time.Minute, "value == 2", "p@9|"},
		"the component's over the product's":   {r, []*bindingRow{comp, prod, nil}, true, "warning", time.Minute, "value == 2", "p@9|"},
		"a component disables it":              {r, []*bindingRow{{ID: "c", Rule: "r", Level: bindComponent, Enabled: ptr(false)}, prod, nil}, false, "low", time.Minute, "value == 2", "p@9|"},
		"a component re-enables a product off": {r, []*bindingRow{{ID: "c", Rule: "r", Level: bindComponent, Enabled: ptr(true)}, {ID: "p", Rule: "r", Level: bindProduct, Enabled: ptr(false)}, nil}, true, "high", time.Second, "value == 1", ""},
		"the rule off is off everywhere":       {EventRule{ID: "r", Severity: "high", FireCriteria: r.FireCriteria, FireSustain: time.Second}, []*bindingRow{comp, nil, nil}, false, "warning", time.Second, "value == 1", ""},
	} {
		e, on := effectiveRule(tc.rule, tc.levels)
		if on != tc.on || e.Severity != tc.severity || e.FireSustain != tc.sustain || e.FireCriteria.Expr != tc.fire || e.criteriaFrom != tc.from {
			t.Errorf("%s: on %v severity %s sustain %s fire %q from %q; want %v %s %s %q %q", name, on, e.Severity, e.FireSustain,
				e.FireCriteria.Expr, e.criteriaFrom, tc.on, tc.severity, tc.sustain, tc.fire, tc.from)
		}
	}
}

// A transport binding reaches an instance only through the component's
// endpoint of that name on the transport, for any rule, official or not.
func TestLevelsForATransport(t *testing.T) {
	t.Parallel()
	rows := []bindingRow{
		{ID: "t", Rule: "r", Level: bindTransport, Transport: "tcp", Endpoints: []string{"tcp"}},
		{ID: "p", Rule: "other", Level: bindProduct},
	}
	official := EventRule{ID: "r", Official: true}
	if l := levelsFor(rows, official, "tcp"); l[2] == nil || l[0] != nil || l[1] != nil {
		t.Errorf("the official rule on its endpoint's instance: %v", l)
	}
	if l := levelsFor(rows, official, "ssh"); l[2] != nil {
		t.Errorf("an instance no endpoint on the transport names: %v", l)
	}
	if l := levelsFor(rows, EventRule{ID: "r"}, "tcp"); l[2] == nil {
		t.Errorf("an operator rule through a transport: %v, want the transport's binding", l)
	}
}

// The rules a reselect considers are those whose bindings reaching the
// component moved; one bound the same either side is never read.
func TestReselectConsidersOnlyMovedBindings(t *testing.T) {
	t.Parallel()
	before := []bindingRow{{ID: "1", Rule: "a", Level: bindProduct}, {ID: "2", Rule: "b", Level: bindComponent}}
	after := []bindingRow{{ID: "3", Rule: "c", Level: bindProduct}, {ID: "2", Rule: "b", Level: bindComponent}}
	var moved []string
	for _, id := range boundRuleIDs(slices.Concat(before, after)) {
		if !sameBindings(before, after, id) {
			moved = append(moved, id)
		}
	}
	if !slices.Equal(moved, []string{"a", "c"}) {
		t.Errorf("moved rules %v, want [a c]", moved)
	}
}
