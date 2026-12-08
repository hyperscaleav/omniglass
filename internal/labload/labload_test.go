package labload

import (
	"testing"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/driver"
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

func TestPolledKeysCountDatapointsNotEvents(t *testing.T) {
	t.Parallel()
	sp := &driver.Spec{Polls: []driver.Poll{
		{Schedule: driver.Schedule{Every: "30s"}, Emits: []driver.Emit{{Name: "power-state"}, {Name: "temperature[intake]"}, {Name: "call-started", Message: &driver.Field{}}}},
		{Schedule: driver.Schedule{Every: "10s"}, Emits: []driver.Emit{{Name: "power-state"}}},
	}}
	got := PolledKeys(sp)
	if len(got) != 2 || got[0].Key != "power-state" || !near(got[0].DatapointsPerS, 1.0/30+1.0/10) || got[1].Key != "temperature" || !near(got[1].DatapointsPerS, 1.0/30) {
		t.Fatalf("keys %+v", got)
	}
	spread := SpreadChanges(got, 0.1)
	var sum float64
	for _, k := range spread {
		sum += k.ChangesPerS
		if k.ChangesPerS > k.DatapointsPerS {
			t.Errorf("%s changes more often than it is sampled", k.Key)
		}
	}
	if !near(sum, 0.1) {
		t.Errorf("spread %v changes, want 0.1", sum)
	}
	if s := SpreadChanges(got, 100); !near(s[0].ChangesPerS, s[0].DatapointsPerS) {
		t.Errorf("a key changing more than sampled: %+v", s[0])
	}
}

func near(a, b float64) bool { return a-b < 1e-9 && b-a < 1e-9 }
