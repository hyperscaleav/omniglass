package correlate_test

import (
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/correlate"
)

// A rule that lists several events on a side is one Rule for each pair, all with
// its ID (#4591). Which pair is named never hangs on the order they come in.

// pairsOf is one rule's pairs over ac_power.
func pairsOf(id string, events, related []string) []correlate.Rule {
	var out []correlate.Rule
	for _, e := range events {
		for _, r := range related {
			out = append(out, correlate.Rule{ID: id, Name: id, Event: e, Related: r, Protocols: []string{"ac_power"}, TimeLimit: time.Hour})
		}
	}
	return out
}

func TestThePairNamedDoesNotHangOnTheOrderOfTheList(t *testing.T) {
	now := time.Now()
	rules := pairsOf("power", []string{"dark", "unreachable"}, []string{"outlet-off", "pdu-unreachable"})
	x := correlate.Alarm{ID: "x", Component: "display", Key: "unreachable", Since: now}
	// The strip between the two has no alarm, so both of the rule's pairs can walk
	// on through it to the UPS: dark-outlet-off never, as x is not dark.
	edges := []correlate.Edge{{Dependent: "display", Upstream: "strip", Protocol: "ac_power"}, {Dependent: "strip", Upstream: "ups", Protocol: "ac_power"}}
	both := []correlate.Alarm{x,
		{ID: "o", Component: "strip", Key: "outlet-off", Since: now},
		{ID: "p", Component: "strip", Key: "pdu-unreachable", Since: now},
	}
	var first correlate.Rooting
	for i := range 40 {
		list := slices.Clone(rules)
		rand.Shuffle(len(list), func(i, j int) { list[i], list[j] = list[j], list[i] })
		got, ok := correlate.Root(x, list, edges, slices.Clone(both))
		if !ok || got.Event != "unreachable" {
			t.Fatalf("rooted %+v, want x's own event in the pair", got)
		}
		if i == 0 {
			first = got
		} else if got != first {
			t.Fatalf("the order of the pairs changed the answer: %+v, then %+v", first, got)
		}
	}
}

func TestOneVerdictForARuleWithSeveralPairs(t *testing.T) {
	now := time.Now()
	rules := pairsOf("power", []string{"dark", "unreachable"}, []string{"outlet-off", "pdu-unreachable"})
	x := correlate.Alarm{ID: "x", Component: "display", Key: "unreachable", Since: now}
	round := correlate.Round{Rules: rules, Edges: []correlate.Edge{{Dependent: "display", Upstream: "pdu", Protocol: "ac_power"}},
		Alarms: []correlate.Alarm{x, {ID: "late", Component: "pdu", Key: "pdu-unreachable", Since: now.Add(-2 * time.Hour)}}}
	got := correlate.Explain(x, round)
	if len(got) != 1 {
		t.Fatalf("%d verdicts for one rule: %+v", len(got), got)
	}
	if v := got[0]; v.Miss != correlate.MissTime || v.Alarm != "late" || v.Event != "unreachable" || v.Related != "pdu-unreachable" {
		t.Errorf("the verdict = %+v, want the closest pair: time_limit, by pdu-unreachable", v)
	}
	x.Key = "hot"
	round.Alarms[0] = x
	if got := correlate.Explain(x, round); len(got) != 1 || got[0].Miss != correlate.MissEvent || got[0].Related != "" {
		t.Errorf("an event the rule does not name: %+v, want one verdict, event", got)
	}
}
