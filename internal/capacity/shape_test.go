package capacity

import (
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

// ShapeOf over a table of facts: what each fact adds to the estimate.
func TestShapeOfReadsTheFacts(t *testing.T) {
	t.Parallel()
	panel := ProductFacts{Product: "panel", ChangesKnown: true, ChangesPerS: 0.01, EventLinesPerS: 0.1,
		Polls: []PollFacts{{EverySeconds: 30, Keys: []string{"power", "temperature"}}, {EverySeconds: 10, Keys: []string{"power"}}}}
	bar := ProductFacts{Product: "bar", Polls: []PollFacts{{EverySeconds: 20, Keys: []string{"count"}}}}
	for _, c := range []struct {
		name  string
		facts StandardFacts
		want  SystemLoad
		upper bool
	}{
		{"nothing", StandardFacts{Name: "x"}, SystemLoad{}, false},
		{"a product with known changes", StandardFacts{Slots: []SlotFacts{{Slot: "d", Product: panel}}},
			SystemLoad{SamplesPerS: 1.0/30 + 1.0/10 + 1.0/30, ChangesPerS: 0.01, EventLinesPerS: 0.1}, false},
		{"unknown changes are every sample", StandardFacts{Slots: []SlotFacts{{Slot: "b", Product: bar}}},
			SystemLoad{SamplesPerS: 0.05, ChangesPerS: 0.05}, true},
		{"a slot filled twice reports twice", StandardFacts{Slots: []SlotFacts{{Slot: "b", Product: bar, Count: 2, Rules: []KeyRule{{Key: "count"}}}}},
			SystemLoad{SamplesPerS: 0.1, ChangesPerS: 0.1, EventRuleEvalsPerS: 0.1}, true},
		{"rules on the product's keys", StandardFacts{Slots: []SlotFacts{{Slot: "b", Product: bar, Rules: []KeyRule{{Key: "count"}, {Key: "count", Calc: true}, {Key: "count", Window: true}, {Key: "absent"}}}}},
			SystemLoad{SamplesPerS: 0.05, ChangesPerS: 0.05, EventRuleEvalsPerS: 0.05, CalcEvalsPerS: 0.05, WindowEvalsPerS: 0.05}, true},
		{"a system rule reads a key on a slot", StandardFacts{Slots: []SlotFacts{{Slot: "b", Product: bar}}, SystemRules: []SystemRule{{Name: "r", Reads: []SlotRead{{"b", "count"}}}}},
			SystemLoad{SamplesPerS: 0.05, ChangesPerS: 0.05, EventRuleEvalsPerS: 0.05}, true},
		{"a system rule reading an empty slot has no fill", StandardFacts{Slots: []SlotFacts{{Slot: "b", Product: bar}}, SystemRules: []SystemRule{{Name: "r", Reads: []SlotRead{{"b", "count"}, {"missing", "count"}}}}},
			SystemLoad{SamplesPerS: 0.05, ChangesPerS: 0.05}, true},
		{"a system rule on a slot filled twice: two marks, two fills", StandardFacts{Slots: []SlotFacts{{Slot: "b", Product: bar, Count: 2}}, SystemRules: []SystemRule{{Name: "r", Reads: []SlotRead{{"b", "count"}}}}},
			SystemLoad{SamplesPerS: 0.1, ChangesPerS: 0.1, EventRuleEvalsPerS: 2 * 0.1}, true},
		{"a calc rule reads its key on every slot reporting it", StandardFacts{Slots: []SlotFacts{{Slot: "b", Product: bar, Count: 2}, {Slot: "d", Product: panel}},
			CalcRules: []KeyCalcRule{{Name: "c", Keys: []string{"count"}}}},
			SystemLoad{SamplesPerS: 0.1 + 1.0/30 + 1.0/10 + 1.0/30, ChangesPerS: 0.1 + 0.01, CalcEvalsPerS: 0.1, EventLinesPerS: 0.1}, true},
	} {
		s := ShapeOf(c.facts)
		got := EstimateStandard(s)
		for _, k := range WorkKinds() {
			if !near(got.rate(k), c.want.rate(k)) {
				t.Errorf("%s: %s %v, want %v", c.name, k, got.rate(k), c.want.rate(k))
			}
		}
		if s.ChangesUpperBound != c.upper {
			t.Errorf("%s: upper bound %v, want %v", c.name, s.ChangesUpperBound, c.upper)
		}
	}
}

func TestPollsOfDriverCountSamplesNotEvents(t *testing.T) {
	t.Parallel()
	sp := &driver.Spec{Polls: []driver.Poll{
		{Schedule: driver.Schedule{Every: "30s"}, Emits: []driver.Emit{{Name: "power-state"}, {Name: "temperature[intake]"}, {Name: "call-started", Message: &driver.Field{}}}},
		{Schedule: driver.Schedule{Every: "10s"}, Emits: []driver.Emit{{Name: "power-state"}}},
	}}
	got := KeysFromPolls(PollsOfDriver(sp))
	if len(got) != 2 || got[0].Key != "power-state" || !near(got[0].SamplesPerS, 1.0/30+1.0/10) || got[1].Key != "temperature" || !near(got[1].SamplesPerS, 1.0/30) {
		t.Fatalf("keys %+v", got)
	}
	spread := SpreadChanges(got, 0.1)
	if !near(spread[0].ChangesPerS+spread[1].ChangesPerS, 0.1) {
		t.Errorf("spread %+v, want 0.1 in all", spread)
	}
	if s := SpreadChanges(got, 100); !near(s[0].ChangesPerS, s[0].SamplesPerS) {
		t.Errorf("a key changing more than sampled: %+v", s[0])
	}
	if PollsOfDriver(nil) != nil {
		t.Error("no driver has polls")
	}
}

func TestSlotReadsAndWindows(t *testing.T) {
	t.Parallel()
	got := SlotReadsOf(`slot["d"]["power"] == "on" && slot["d"]["signal"] == "absent"`, `slot["d"]["power"] != "on"`)
	if len(got) != 2 || got[0] != (SlotRead{"d", "power"}) || got[1] != (SlotRead{"d", "signal"}) {
		t.Errorf("reads %+v", got)
	}
	// A slot named as a field (slot.projection) is read as one named in
	// brackets; a slot's own fields (expected_input) are not keys.
	got = SlotReadsOf(`slot.projection["power-state"] == "on" && slot.projection["video-input"] == slot.projection.expected_input`,
		`slot["control-system"]["selected-source"][slot.projection.route_instance] != slot.projection["video-input"]`)
	want := []SlotRead{{"projection", "power-state"}, {"projection", "video-input"}, {"control-system", "selected-source"}}
	if !slices.Equal(got, want) {
		t.Errorf("reads %+v, want %+v", got, want)
	}
	if !ReadsWindowOrAge("value > 1", "slope(window) > 0") || ReadsWindowOrAge("value > 1", "windowless == 1") {
		t.Error("ReadsWindowOrAge")
	}
}
