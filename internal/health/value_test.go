package health_test

import (
	"testing"

	"github.com/hyperscaleav/omniglass/internal/health"
)

// healthy is a component with no active alarms.
func healthy(name string) health.Component {
	return health.Component{Name: name, Value: health.Healthy}
}

// down is a component an alarm has taken to the given health.
func down(name string, v health.Value) health.Component {
	return health.Component{Name: name, Value: v}
}

// slot is a slot that needs quorum members and has these.
func slot(name string, quorum int, in ...health.Component) health.Slot {
	return health.Slot{Name: name, Quorum: quorum, Assigned: in}
}

func TestOccupies(t *testing.T) {
	for v, want := range map[health.Value]bool{health.Healthy: true, health.Degraded: true, health.Outage: false} {
		if got := down("a", v).Occupies(); got != want {
			t.Errorf("a component in %v works = %v, want %v", v, got, want)
		}
	}
}

// A slot's counts: how many members work, how many are healthy, whether that
// is enough, and what is spare. A slot with quorum 0 is optional, so it is
// never impaired, empty or not.
func TestSlotCounts(t *testing.T) {
	a, b := healthy("a"), healthy("b")
	weak, dead := down("w", health.Degraded), down("d", health.Outage)
	for _, c := range []struct {
		name                string
		slot                health.Slot
		satisfying, healthy int
		impaired, filled    bool
		short, spare        int
	}{
		{"exactly at quorum", slot("mic", 2, a, b), 2, 2, false, true, 0, 0},
		{"one above quorum", slot("mic", 1, a, b), 2, 2, false, true, 0, 1},
		{"never filled", slot("mic", 2), 0, 0, true, false, 2, 0},
		{"a degraded member still works but is not healthy", slot("mic", 2, a, weak), 2, 1, false, true, 0, 0},
		{"a dead member leaves it short, and still filled", slot("mic", 2, a, dead), 1, 1, true, true, 1, 0},
		{"a spare covers a dead member", slot("mic", 1, a, dead), 1, 1, false, true, 0, 0},
		{"optional and empty", slot("mic", 0), 0, 0, false, true, 0, 0},
		{"optional with a dead member", slot("mic", 0, dead), 0, 0, false, true, 0, 0},
	} {
		s := c.slot
		if s.Satisfying() != c.satisfying || s.Healthy() != c.healthy || s.Impaired() != c.impaired ||
			s.Filled() != c.filled || s.Short() != c.short || s.Spare() != c.spare {
			t.Errorf("%s: satisfying %d healthy %d impaired %v filled %v short %d spare %d, want %d %d %v %v %d %d", c.name,
				s.Satisfying(), s.Healthy(), s.Impaired(), s.Filled(), s.Short(), s.Spare(),
				c.satisfying, c.healthy, c.impaired, c.filled, c.short, c.spare)
		}
	}
}

func TestRollUpAndComponentValue(t *testing.T) {
	if got := health.RollUp(nil); got != health.Healthy {
		t.Fatalf("no children = %v, want healthy", got)
	}
	if got := health.RollUp([]health.Value{health.Healthy, health.Degraded, health.Healthy}); got != health.Degraded {
		t.Fatalf("rollup = %v, want degraded", got)
	}
	if got := health.RollUp([]health.Value{health.Degraded, health.Outage}); got != health.Outage {
		t.Fatalf("rollup = %v, want outage", got)
	}

	if got := health.ComponentValue(nil); got != health.Healthy {
		t.Fatalf("no alarms = %v, want healthy", got)
	}
	if got := health.ComponentValue([]string{"none", "none"}); got != health.Healthy {
		t.Fatalf("only none-effect alarms = %v, want healthy", got)
	}
	if got := health.ComponentValue([]string{"none", "degraded"}); got != health.Degraded {
		t.Fatalf("a degraded alarm among none = %v, want degraded", got)
	}
	if got := health.ComponentValue([]string{"degraded", "outage", "none"}); got != health.Outage {
		t.Fatalf("an outage alarm among others = %v, want outage", got)
	}
	if got := health.ComponentValue([]string{"bogus"}); got != health.Degraded {
		t.Fatalf("an unrecognized effect = %v, want degraded", got)
	}
}

// A level made without an effect gets one from its rank: below average it
// moves no health, as the shipped Warning does not (#3645).
func TestDefaultEffect(t *testing.T) {
	for rank, want := range map[int]string{1: "none", 20: "none", 29: "none", 30: "degraded", 39: "degraded", 40: "outage", 90: "outage"} {
		if got := health.DefaultEffect(rank); got != want {
			t.Errorf("DefaultEffect(%d) = %q, want %q", rank, got, want)
		}
	}
}

// An alternate's shares count only the slots it needs, and an alternate that
// needs nothing has a share of nothing, never all of it.
func TestAlternateShares(t *testing.T) {
	for _, c := range []struct {
		name                string
		slots               []health.Slot
		installed, fraction float64
	}{
		{"no slots", nil, 0, 0},
		{"only optional slots", []health.Slot{slot("a", 0, healthy("x"))}, 0, 0},
		{"one of two filled", []health.Slot{slot("a", 1, healthy("x")), slot("b", 1)}, 0.5, 0.5},
		{"an optional empty slot beside a filled one", []health.Slot{slot("a", 1, healthy("x")), slot("b", 0)}, 1, 1},
		{"filled with a dead member", []health.Slot{slot("a", 1, down("x", health.Outage))}, 1, 0},
	} {
		a := health.Alternate{Name: c.name, Slots: c.slots}
		if a.Installed() != c.installed || a.Fraction() != c.fraction {
			t.Errorf("%s: installed %v fraction %v, want %v %v", c.name, a.Installed(), a.Fraction(), c.installed, c.fraction)
		}
	}
}

// Which alternate the system was built to: what was put in decides it, then
// what works, then the order they were declared in.
func TestChoiceActive(t *testing.T) {
	bar := func(in ...health.Component) health.Alternate {
		return health.Alternate{Name: "all-in-one", Slots: []health.Slot{slot("bar", 1, in...)}}
	}
	parts := func(codec, camera []health.Component) health.Alternate {
		return health.Alternate{Name: "parts", Slots: []health.Slot{slot("codec", 1, codec...), slot("camera", 1, camera...)}}
	}
	one := func(n string) []health.Component { return []health.Component{healthy(n)} }
	dead := down("bar-1", health.Outage)
	for _, c := range []struct {
		name string
		alts []health.Alternate
		want string
	}{
		{"nothing declared", nil, ""},
		{"only an alternate with no slots", []health.Alternate{{Name: "unbuilt"}}, ""},
		{"an empty declared alternate beats one with no slots", []health.Alternate{{Name: "unbuilt"}, parts(nil, nil)}, "parts"},
		{"the filled one", []health.Alternate{parts(nil, nil), bar(healthy("bar-1"))}, "all-in-one"},
		// Both read no working slot, and parts is declared first: the dead bar
		// must not hand the choice to it and hide its own outage.
		{"a dead video bar keeps the choice", []health.Alternate{parts(nil, nil), bar(dead)}, "all-in-one"},
		{"a dead video bar beats a half-filled alternate that works", []health.Alternate{parts(one("codec-1"), nil), bar(dead)}, "all-in-one"},
		{"both filled, the working one", []health.Alternate{bar(dead), parts(one("codec-1"), one("cam-1"))}, "parts"},
		{"a tie goes to the first declared", []health.Alternate{parts(nil, nil), bar()}, "parts"},
	} {
		got, ok := health.Choice{Name: "conferencing", Alternates: c.alts}.Active()
		if got.Name != c.want || ok != (c.want != "") {
			t.Errorf("%s: active = %q (%v), want %q", c.name, got.Name, ok, c.want)
		}
	}
}

// The recorded string round-trips, since the transition log stores it as text
// and a misread would silently change a fleet's history. Incomplete is only
// in old rows now (#3645), and still reads as it did, between healthy and
// degraded.
func TestValueRoundTrip(t *testing.T) {
	for _, v := range []health.Value{health.Healthy, health.Incomplete, health.Degraded, health.Outage} {
		if got := health.ParseValue(v.String()); got != v {
			t.Fatalf("round trip %v -> %q -> %v", v, v.String(), got)
		}
	}
	if got := health.ParseValue("garbage"); got != health.Healthy {
		t.Fatalf("unrecognized recorded value = %v, want healthy (a stray row cannot break a fleet)", got)
	}
	if health.Worse(health.Healthy, health.Incomplete) != health.Incomplete || health.Worse(health.Incomplete, health.Degraded) != health.Degraded {
		t.Fatal("incomplete ranks between healthy and degraded")
	}
}
