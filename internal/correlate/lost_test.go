package correlate_test

import (
	"math/rand"
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/correlate"
)

// without is the shipped rules with the named ones off.
func without(names ...string) []correlate.Rule {
	return slices.DeleteFunc(slices.Clone(shipped), func(r correlate.Rule) bool { return slices.Contains(names, r.Name) })
}

// Lost power, lost network and a lost host each have a rule (#4574). With all three
// on, an outage groups the alarms one rule over all three would, and each alarm
// names the rule for what its relationship carries.
func TestThreeRulesGroupWhatOneOverAllOfThemWould(t *testing.T) {
	t.Parallel()
	named := map[string]string{"ac_power": "r-upstream-power-lost", "network": "r-upstream-network-lost", "host": "r-host-down"}
	one := append(without("upstream-power-lost", "upstream-network-lost", "host-down"), lost("one", "network", "ac_power", "host"))
	said := map[string]int{}
	for seed := range int64(1500) {
		rng := rand.New(rand.NewSource(seed))
		edges, alarms := tangle(rng)
		for i := range edges {
			if rng.Intn(4) == 0 {
				edges[i].Protocol, edges[i].Port = "host", ""
			}
		}
		three, single := &opener{edges: edges}, &opener{edges: edges, rules: one}
		for k, i := range rng.Perm(len(alarms)) {
			a := alarms[i]
			a.Since = at(k * 1500 / len(alarms))
			three.open(a)
			single.open(a)
			for j, got := range three.alarms {
				if want := single.alarms[j]; got.Root != want.Root || got.Cause.Alarm != want.Cause.Alarm || got.Cause.Via != want.Cause.Via || got.Cause.Protocol != want.Cause.Protocol || got.Cause.Port != want.Cause.Port {
					t.Fatalf("seed %d, edges %v: %s is under %q by %+v, and one rule puts it under %q by %+v", seed, edges, got.ID, got.Root, got.Cause, want.Root, want.Cause)
				}
				if got.Root == "" || got.Key != correlate.ReachableKey || got.Cause.Rule == "r-switch-port-down" {
					continue
				}
				if said[got.Cause.Rule]++; got.Cause.Rule != named[got.Cause.Protocol] {
					t.Fatalf("seed %d, edges %v: %s says %s over %s", seed, edges, got.ID, got.Cause.Rule, got.Cause.Protocol)
				}
			}
		}
	}
	for _, rule := range named {
		if said[rule] < 100 {
			t.Errorf("%s was named %d times: the fleets prove too little", rule, said[rule])
		}
	}
}

// Switching one of the shipped rules about a lost upstream off leaves the others
// working, and power with no power claim still groups.
func TestOneShippedUpstreamRuleOffLeavesTheOthers(t *testing.T) {
	t.Parallel()
	for protocol, rule := range map[string]string{"ac_power": "upstream-power-lost", "network": "upstream-network-lost", "host": "host-down"} {
		x := outage("x", "down", 60)
		for _, off := range []string{"", "upstream-power-lost", "upstream-network-lost", "host-down"} {
			got, _ := correlate.Root(x, without(off), []correlate.Edge{edge("down", "up", protocol)}, []correlate.Alarm{outage("u", "up", 0), x})
			want := correlate.Rooting{Root: "u", Cause: correlate.Cause{Alarm: "u", Rule: "r-" + rule, Via: "up", Protocol: protocol, Event: correlate.ReachableKey, Related: correlate.ReachableKey}}
			switch {
			case off == rule && rule == "upstream-power-lost":
				want.Cause.Rule = "r-upstream-down"
			case off == rule:
				want = correlate.Rooting{}
			}
			if got != want {
				t.Errorf("over %s with %q off = %+v, want %+v", protocol, off, got, want)
			}
		}
	}
}

// A component that gets its power and its network from the same one fits two rules.
// It says the same one on every install, whatever ids the rules have there.
func TestAnAlarmTwoRulesFitNamesTheSameOneEverywhere(t *testing.T) {
	t.Parallel()
	x := outage("x", "camera", 60)
	for _, ids := range [][2]string{{"1", "2"}, {"2", "1"}} {
		rules := without()
		for i := range rules {
			switch rules[i].Name {
			case "upstream-power-lost":
				rules[i].ID = ids[0]
			case "upstream-network-lost":
				rules[i].ID = ids[1]
			}
		}
		got, _ := correlate.Root(x, rules, []correlate.Edge{edge("camera", "switch", "network"), edge("camera", "switch", "ac_power")}, []correlate.Alarm{outage("s", "switch", 0), x})
		if got.Cause.Rule != ids[0] || got.Cause.Protocol != "ac_power" {
			t.Errorf("with the ids %v the cause is %+v, want lost power", ids, got.Cause)
		}
	}
}
