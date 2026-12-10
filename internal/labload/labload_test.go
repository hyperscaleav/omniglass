package labload

import (
	"reflect"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/capacity"
)

// Every standard of the scenario has a shape, and the reference standards
// span the sizes: each fills at least as many slots and makes more samples
// than the one before it. Its rule evaluations follow the rules it binds,
// not its size: the engine evaluates every system event rule of a system on
// each mark (#3454), so a classroom with two projection rules can make more
// than a larger room with fewer. A standard
// whose products report no key a room calc rule reads (a sign, a flat-panel
// classroom) makes no calc evaluation.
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
		if l.SamplesPerS <= 0 || l.ChangesPerS <= 0 || l.EventRuleEvalsPerS <= 0 {
			t.Errorf("%s: %+v, want samples, changes and event rule evaluations", n, l)
		}
		if i > 0 && (len(s.Slots) < prevSlots || l.SamplesPerS <= prev.SamplesPerS) {
			t.Errorf("%s (%d slots, %+v) is not larger than the reference before it (%d slots, %+v)", n, len(s.Slots), l, prevSlots, prev)
		}
		prev, prevSlots = l, len(s.Slots)
	}
	if _, err := Shape("no-such-standard"); err == nil {
		t.Error("an unknown standard had a shape")
	}
}

// The classroom is one standard in three sizes (#3391), so each size has an
// estimate of its own, read from what that variant holds: the large
// classroom's four ceiling speakers and two wireless microphones are slots of
// its shape, each reporting, and its estimate is larger than the medium's,
// which is larger than the small's. A reference names a standard or its
// variant (classroom/small), and either names the same shape.
func TestEachClassroomSizeHasItsOwnEstimate(t *testing.T) {
	t.Parallel()
	count := func(s capacity.StandardShape, slot string) int {
		n := 0
		for _, f := range s.Slots {
			if f.Slot == slot || strings.HasPrefix(f.Slot, slot+"#") {
				n++
			}
		}
		return n
	}
	var prev capacity.SystemLoad
	for i, ref := range []string{"classroom/small", "classroom/medium", "classroom/large"} {
		s, err := Shape(ref)
		if err != nil {
			t.Fatal(err)
		}
		l := capacity.EstimateStandard(s)
		if i > 0 && (l.SamplesPerS <= prev.SamplesPerS || l.ChangesPerS <= prev.ChangesPerS) {
			t.Errorf("%s (%+v) is not larger than the size below it (%+v)", ref, l, prev)
		}
		prev = l
	}
	large, err := Shape("classroom/large")
	if err != nil {
		t.Fatal(err)
	}
	if large.Name != "large-classroom" || count(large, "speakers") != 4 || count(large, "instructor-mic") != 2 {
		t.Errorf("classroom/large is %s with %d speakers and %d wireless microphones, want large-classroom with 4 and 2", large.Name, count(large, "speakers"), count(large, "instructor-mic"))
	}
	byName, err := Shape("large-classroom")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(byName, large) {
		t.Error("large-classroom and classroom/large have other shapes")
	}
	if _, err := Shape("classroom/huge"); err == nil {
		t.Error("a size the classroom does not come in had a shape")
	}
}

// Every reference is a standard of the university scenario, named as the
// variant it is when it is one.
func TestTheReferencesAreTheUniversitysStandards(t *testing.T) {
	t.Parallel()
	if Scenario != "university" {
		t.Errorf("the lab's load is read from %s, want the university", Scenario)
	}
	v, err := Variants()
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"small-classroom": "classroom/small", "lecture-hall": "auditorium/lecture-hall", "training-room": "training-room", "ds55": "digital-sign/ds55"} {
		if v[name] != want {
			t.Errorf("%s is named %q, want %q", name, v[name], want)
		}
	}
	for _, r := range References {
		if _, err := Shape(r); err != nil {
			t.Errorf("reference %s: %v", r, err)
		}
	}
}
