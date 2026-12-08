package labload

import (
	"testing"

	"github.com/hyperscaleav/omniglass/internal/capacity"
)

// Every standard of the scenario has a shape, and the reference standards
// span the sizes: each makes more datapoints, changes and rule evaluations
// than the one before it.
func TestReferenceStandardsSpanTheSizes(t *testing.T) {
	t.Parallel()
	all, err := Shapes()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) == 0 {
		t.Fatal("no shapes")
	}
	var prev capacity.SystemLoad
	prevSlots := 0
	for i, n := range References {
		s, err := Shape(n)
		if err != nil {
			t.Fatal(err)
		}
		l := capacity.EstimateStandard(s)
		if l.DatapointsPerS <= 0 || l.ChangesPerS <= 0 || l.EventRuleEvalsPerS <= 0 || l.CalcEvalsPerS <= 0 {
			t.Errorf("%s: %+v, want datapoints, changes and both kinds of evaluation", n, l)
		}
		if i > 0 && (len(s.Slots) <= prevSlots || l.DatapointsPerS <= prev.DatapointsPerS || l.EventRuleEvalsPerS < prev.EventRuleEvalsPerS) {
			t.Errorf("%s (%d slots, %+v) is not larger than the reference before it (%d slots, %+v)", n, len(s.Slots), l, prevSlots, prev)
		}
		prev, prevSlots = l, len(s.Slots)
	}
	if _, err := Shape("no-such-standard"); err == nil {
		t.Error("an unknown standard had a shape")
	}
}
