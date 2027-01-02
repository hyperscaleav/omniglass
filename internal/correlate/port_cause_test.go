package correlate_test

import (
	"fmt"
	"maps"
	"math/rand"
	"slices"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/correlate"
)

// The rule connected-component-down (#4166): a component's outage explains link
// down on the port it is plugged into, only when that outage has a cause of its
// own.

// plugged is a component plugged into a port of a switch, and fed one on an
// outlet of a power strip.
func plugged(comp, sw, port string) correlate.Edge {
	return correlate.Edge{Dependent: comp, Upstream: sw, Protocol: "network", Port: port}
}

func fed(comp, strip, outlet string) correlate.Edge {
	return correlate.Edge{Dependent: comp, Upstream: strip, Protocol: "ac_power", Port: outlet}
}

// linkDown is a port with no link, at a level that leaves its switch working.
func linkDown(sw, port string, since int) correlate.Alarm {
	return correlate.Alarm{ID: sw + ":" + port, Component: sw, Key: correlate.LinkKey, Instance: port, Since: at(since), Effect: correlate.EffectDegraded}
}

// gone is a component that stopped answering, its alarm named after it.
func gone(comp string, since int) correlate.Alarm { return outage(comp, comp, since) }

// inEveryOrder opens the alarms one at a time in every order there is, and all
// at once in one round in every order, and holds each to want: every alarm that
// has a root, to it. An alarm want leaves out must be a root.
func inEveryOrder(t *testing.T, name string, rules []correlate.Rule, edges []correlate.Edge, alarms []correlate.Alarm, want map[string]string) {
	t.Helper()
	for _, order := range permutations(len(alarms)) {
		for _, together := range []bool{false, true} {
			o := &opener{rules: rules, edges: edges}
			var round []correlate.Alarm
			for _, i := range order {
				round = append(round, alarms[i])
				if !together {
					o.open(alarms[i])
				}
			}
			if together {
				o.open(round...)
			}
			got := o.roots()
			maps.DeleteFunc(got, func(_, root string) bool { return root == "" })
			if !maps.Equal(got, want) {
				t.Fatalf("%s: opened in order %v (in one round: %v): roots %v, want %v", name, order, together, got, want)
			}
		}
	}
}

// A power strip loses its mains: one root, and the port facing each dark
// component is caused by it, through that component.
func TestAPowerStripLosingPowerIsOneRoot(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{fed("display", "strip", "1"), fed("codec", "strip", "2"), plugged("display", "switch", "ge1"), plugged("codec", "switch", "ge2")}
	alarms := []correlate.Alarm{gone("strip", 0), gone("display", 5), gone("codec", 3), linkDown("switch", "ge1", 1), linkDown("switch", "ge2", 6)}
	inEveryOrder(t, "a strip with two components", nil, edges, alarms,
		map[string]string{"display": "strip", "codec": "strip", "switch:ge1": "strip", "switch:ge2": "strip"})

	o := &opener{edges: edges}
	o.open(alarms...)
	for _, a := range o.alarms {
		if a.ID == "switch:ge1" && a.Cause != (correlate.Cause{Alarm: "display", Rule: "r-connected-component-down", Via: "display", Protocol: "network", Port: "ge1", Event: "link-state", Related: "endpoint-reachable"}) {
			t.Errorf("the port's cause = %+v, want the display on ge1", a.Cause)
		}
	}
}

// With nothing else to explain the component, the port stays the root: a pulled
// cable, a component that stops on its own, an access switch cut off with what
// is behind it.
func TestAPortIsTheRootWhenNothingElseExplainsItsComponent(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{fed("display", "strip", "1"), plugged("display", "switch", "ge1")}
	inEveryOrder(t, "a pulled cable, or a component that stopped", nil, edges,
		[]correlate.Alarm{gone("display", 5), linkDown("switch", "ge1", 0)}, map[string]string{"display": "switch:ge1"})
	inEveryOrder(t, "the port alone", nil, edges, []correlate.Alarm{linkDown("switch", "ge1", 0)}, map[string]string{})
	inEveryOrder(t, "an access switch cut off", nil,
		[]correlate.Edge{plugged("access", "core", "ge9"), plugged("display", "access", "p1"), plugged("codec", "access", "p2")},
		[]correlate.Alarm{linkDown("core", "ge9", 0), gone("access", 2), gone("display", 1), gone("codec", 3)},
		map[string]string{"access": "core:ge9", "display": "core:ge9", "codec": "core:ge9"})
}

// Two displays on one switch. The first is dark because its strip died, the
// second fails on its own: it is under its own port, never the first's strip.
func TestAFailureOnAnotherPortIsNotBlamedOnTheStrip(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{fed("display-1", "strip", "1"), plugged("display-1", "switch", "ge1"), plugged("display-2", "switch", "ge2")}
	inEveryOrder(t, "both ports dark", nil, edges,
		[]correlate.Alarm{gone("strip", 0), gone("display-1", 2), linkDown("switch", "ge1", 1), gone("display-2", 4), linkDown("switch", "ge2", 3)},
		map[string]string{"display-1": "strip", "switch:ge1": "strip", "display-2": "switch:ge2"})
	inEveryOrder(t, "the second display's port still has its link", nil, edges,
		[]correlate.Alarm{gone("strip", 0), gone("display-1", 2), linkDown("switch", "ge1", 1), gone("display-2", 4)},
		map[string]string{"display-1": "strip", "switch:ge1": "strip"})
}

// The walk never passes through a component that is up: a display on two strips,
// one of them dead, and its cable pulled, before the display's own alarm opens.
func TestAPortIsNotExplainedThroughAComponentThatIsUp(t *testing.T) {
	t.Parallel()
	inEveryOrder(t, "the display is up", nil,
		[]correlate.Edge{fed("display", "strip-a", "1"), fed("display", "strip-b", "1"), plugged("display", "switch", "ge1")},
		[]correlate.Alarm{gone("strip-a", 0), linkDown("switch", "ge1", 60)}, map[string]string{})
}

// A dead strip is not why a display is down while another of its feeds shows no
// outage (architect, 2026-12-30). The display itself goes under the strip, as
// it always did, and its port stays a root. With one supply, or with the second
// strip down too, the strip explains both.
func TestADeadStripIsNoCauseWhileAnotherFeedIsLive(t *testing.T) {
	t.Parallel()
	one := []correlate.Edge{fed("display", "strip-a", "1"), plugged("display", "switch", "ge1")}
	two := append(slices.Clone(one), fed("display", "strip-b", "1"))
	for _, m := range []int{0, 3, 9, 11} {
		now := minutes(m)
		alarms := []correlate.Alarm{gone("strip-a", 0), gone("display", now), linkDown("switch", "ge1", now)}
		both := append(slices.Clone(alarms), gone("strip-b", now))
		oneWant, twoWant, bothWant := map[string]string{"display": "strip-a", "switch:ge1": "strip-a"}, map[string]string{"display": "strip-a"},
			map[string]string{"display": "strip-a", "switch:ge1": "strip-a"}
		if m > 10 {
			// The strip died too long ago to explain anything.
			oneWant = map[string]string{"display": "switch:ge1"}
			twoWant, bothWant = oneWant, map[string]string{"display": "strip-b", "switch:ge1": "strip-b"}
		}
		inEveryOrder(t, fmt.Sprintf("one supply, %d min", m), nil, one, alarms, oneWant)
		inEveryOrder(t, fmt.Sprintf("two supplies, %d min", m), nil, two, alarms, twoWant)
		inEveryOrder(t, fmt.Sprintf("both strips down, %d min", m), nil, two, both, bothWant)
	}
	// The second strip dies long after the cable was pulled: it says nothing of
	// why the display went down.
	inEveryOrder(t, "the second strip dies later", nil, two,
		[]correlate.Alarm{gone("strip-a", 0), gone("display", 60), linkDown("switch", "ge1", 60), gone("strip-b", minutes(20))}, map[string]string{"display": "strip-a"})
	// Both strips are silent and hang off one PDU: its outage is above both.
	above := append(slices.Clone(two), fed("strip-a", "pdu", "1"), fed("strip-b", "pdu", "2"))
	inEveryOrder(t, "an outage above both feeds", nil, above,
		[]correlate.Alarm{gone("pdu", 0), gone("display", 3), linkDown("switch", "ge1", 1)}, map[string]string{"display": "pdu", "switch:ge1": "pdu"})
	// The second strip hangs off another PDU, which is fine.
	apart := append(slices.Clone(two), fed("strip-a", "pdu", "1"), fed("strip-b", "ups", "2"))
	inEveryOrder(t, "an outage above one feed", nil, apart,
		[]correlate.Alarm{gone("pdu", 0), gone("display", 3), linkDown("switch", "ge1", 1)}, map[string]string{"display": "pdu"})
	// A transfer switch on two PDUs is up while one of them is: it is live, though
	// an outage is above it. With both PDUs out it is dead.
	ats := append(slices.Clone(two), fed("strip-a", "pdu-1", "1"), fed("strip-b", "pdu-1", "2"), fed("strip-b", "pdu-2", "1"))
	oneOut := []correlate.Alarm{gone("pdu-1", 0), gone("display", 3), linkDown("switch", "ge1", 1)}
	inEveryOrder(t, "the other feed has a live feed of its own", nil, ats, oneOut, map[string]string{"display": "pdu-1"})
	inEveryOrder(t, "the other feed has lost both of its own", nil, ats, append(slices.Clone(oneOut), gone("pdu-2", 3)), map[string]string{"display": "pdu-1", "switch:ge1": "pdu-1"})
	// Two cords from one strip are both dead with it.
	inEveryOrder(t, "two cords on one strip", nil, append(slices.Clone(one), fed("display", "strip-a", "2")),
		[]correlate.Alarm{gone("strip-a", 0), gone("display", 3), linkDown("switch", "ge1", 1)}, map[string]string{"display": "strip-a", "switch:ge1": "strip-a"})
}

// The strip is plugged into the same switch. Nothing else explains the strip, so
// its port is the root, and the other ports go under it though they are alarms
// on the same switch.
func TestAStripOnTheSameSwitchLeavesItsPortTheRoot(t *testing.T) {
	t.Parallel()
	inEveryOrder(t, "a strip on ge9", nil,
		[]correlate.Edge{plugged("strip", "switch", "ge9"), fed("display", "strip", "1"), plugged("display", "switch", "ge1"), fed("codec", "strip", "2"), plugged("codec", "switch", "ge2")},
		[]correlate.Alarm{linkDown("switch", "ge9", 1), gone("strip", 0), gone("display", 3), linkDown("switch", "ge1", 2), gone("codec", 4), linkDown("switch", "ge2", 5)},
		map[string]string{"strip": "switch:ge9", "display": "switch:ge9", "switch:ge1": "switch:ge9", "codec": "switch:ge9", "switch:ge2": "switch:ge9"})
}

// A PDU feeds the switch its own management port is on. The one that went first
// stays the root, as it does with no dark port about, whatever their names.
func TestAnOutageInALoopStaysTheRootBesideADarkPort(t *testing.T) {
	t.Parallel()
	for _, n := range [][2]string{{"a-pdu", "b-switch"}, {"b-pdu", "a-switch"}} {
		pdu, sw := n[0], n[1]
		edges := []correlate.Edge{fed(sw, pdu, "1"), plugged(pdu, sw, "mgmt"), plugged("display", sw, "ge1")}
		dark, display := linkDown(sw, "ge1", 0), gone("display", 0)
		dark.Since, display.Since = at(0).Add(-2*time.Hour), at(0).Add(-2*time.Hour)
		alarms := []correlate.Alarm{dark, display, gone(pdu, 0), gone(sw, 20)}
		o := &opener{edges: edges}
		for _, a := range alarms {
			o.open(a)
		}
		if got := o.roots(); got[pdu] != "" || got[sw] != pdu {
			t.Errorf("%s feeds %s: roots %v, want the first outage the root of the second", pdu, sw, got)
		}
		all := &opener{edges: edges}
		all.open(alarms...)
		if got := all.roots(); got[pdu] != "" || got[sw] != pdu {
			t.Errorf("%s feeds %s, in one round: roots %v, want the first outage the root of the second", pdu, sw, got)
		}
	}
}

// Deeper chains: the strip takes down an access switch and what is behind it,
// and a strip nobody can monitor passes its PDU's outage on, though the port is
// nearer.
func TestAPortIsExplainedThroughADeeperChain(t *testing.T) {
	t.Parallel()
	inEveryOrder(t, "a strip, an access switch and a display", nil,
		[]correlate.Edge{fed("access", "strip", "1"), plugged("access", "core", "ge9"), plugged("display", "access", "p1")},
		[]correlate.Alarm{gone("strip", 0), gone("access", 1), linkDown("core", "ge9", 2), gone("display", 3)},
		map[string]string{"access": "strip", "core:ge9": "strip", "display": "strip"})
	inEveryOrder(t, "a silent strip under a PDU", nil,
		[]correlate.Edge{fed("display", "strip", "1"), fed("strip", "pdu", "1"), plugged("display", "switch", "ge1")},
		[]correlate.Alarm{gone("pdu", 0), gone("display", 1), linkDown("switch", "ge1", 2)},
		map[string]string{"display": "pdu", "switch:ge1": "pdu"})
	inEveryOrder(t, "three switches in a row", nil,
		[]correlate.Edge{fed("a", "strip", "1"), plugged("a", "core", "1"), plugged("b", "a", "1"), plugged("c", "b", "1")},
		[]correlate.Alarm{gone("strip", 0), linkDown("core", "1", 1), gone("a", 2), linkDown("a", "1", 3), gone("b", 4), gone("c", 5)},
		map[string]string{"core:1": "strip", "a": "strip", "a:1": "strip", "b": "strip", "c": "strip"})
}

// A component plugged into two switches, and two components on one port.
func TestAPortAmongSeveralIsExplainedInOneWay(t *testing.T) {
	t.Parallel()
	twice := []correlate.Edge{plugged("display", "s1", "1"), plugged("display", "s2", "1")}
	inEveryOrder(t, "two ports, the component stops", nil, twice,
		[]correlate.Alarm{gone("display", 0), linkDown("s1", "1", 1), linkDown("s2", "1", 2)}, map[string]string{"display": "s1:1", "s2:1": "s1:1"})
	inEveryOrder(t, "two ports, its strip dies", nil, append(slices.Clone(twice), fed("display", "strip", "1")),
		[]correlate.Alarm{gone("strip", 0), gone("display", 0), linkDown("s1", "1", 1), linkDown("s2", "1", 2)},
		map[string]string{"display": "strip", "s1:1": "strip", "s2:1": "strip"})
	inEveryOrder(t, "one port, two components, one strip", nil,
		[]correlate.Edge{plugged("a", "s", "1"), plugged("b", "s", "1"), fed("b", "strip", "1")},
		[]correlate.Alarm{gone("strip", 0), gone("a", 1), gone("b", 2), linkDown("s", "1", 3)}, map[string]string{"a": "strip", "b": "strip", "s:1": "strip"})
	// b hangs off a too, so a alone looks like a cause until its port does.
	inEveryOrder(t, "one port, one component behind the other", nil,
		[]correlate.Edge{plugged("a", "s", "1"), plugged("b", "s", "1"), {Dependent: "b", Upstream: "a", Protocol: "host"}, fed("b", "strip", "1")},
		[]correlate.Alarm{gone("strip", 0), gone("a", 1), gone("b", 2), linkDown("s", "1", 3)}, map[string]string{"a": "strip", "b": "strip", "s:1": "strip"})
	// a shares the port with b and feeds it too: the port is b's to explain only
	// once a is dark, and a then follows the port.
	inEveryOrder(t, "one port, one component that feeds the other", nil,
		[]correlate.Edge{plugged("a", "s", "1"), plugged("b", "s", "1"), fed("b", "strip", "1"), fed("b", "a", "1")},
		[]correlate.Alarm{gone("strip", 0), gone("a", 1), gone("b", 2), linkDown("s", "1", 3)}, map[string]string{"a": "strip", "b": "strip", "s:1": "strip"})
}

// Switched off, the rule changes nothing: the port is a root as before.
func TestWithTheRuleOffAPortIsARoot(t *testing.T) {
	t.Parallel()
	inEveryOrder(t, "the rule is off", shipped[:len(shipped)-1], []correlate.Edge{fed("display", "strip", "1"), plugged("display", "switch", "ge1")},
		[]correlate.Alarm{gone("strip", 0), gone("display", 1), linkDown("switch", "ge1", 2)}, map[string]string{"display": "strip"})
}

// The display's cord is taken off the strip while both are dark: nothing but its
// port explains it now, so the port is released and the display goes under it.
// The cord put on record late does the reverse.
func TestARecheckAsksAPortAgain(t *testing.T) {
	t.Parallel()
	cord, cable := fed("display", "strip", "1"), plugged("display", "switch", "ge1")
	for _, order := range permutations(3) {
		for _, c := range []struct {
			before, after []correlate.Edge
			want          map[string]string
		}{
			{[]correlate.Edge{cord, cable}, []correlate.Edge{cable}, map[string]string{"strip": "", "display": "switch:ge1", "switch:ge1": ""}},
			{[]correlate.Edge{cord, cable}, []correlate.Edge{cord}, map[string]string{"strip": "", "display": "strip", "switch:ge1": ""}},
			{[]correlate.Edge{cable}, []correlate.Edge{cord, cable}, map[string]string{"strip": "", "display": "strip", "switch:ge1": "strip"}},
		} {
			o := &opener{edges: c.before}
			var ids []string
			for _, i := range order {
				a := []correlate.Alarm{gone("strip", 0), gone("display", 1), linkDown("switch", "ge1", 2)}[i]
				o.open(a)
				ids = append(ids, a.ID)
			}
			moved := correlate.Recheck(correlate.Round{Rules: shipped, Edges: c.after, Alarms: o.alarms, Raised: ids})
			got := o.roots()
			for id, r := range moved {
				got[id] = r.Root
			}
			if !maps.Equal(got, c.want) {
				t.Fatalf("opened %v, edges %v then %v: roots %v, want %v", order, c.before, c.after, got, c.want)
			}
		}
	}
}

// Why is this port not grouped: the first thing about the rule that did not fit.
func TestExplainSaysWhyAPortStandsAlone(t *testing.T) {
	t.Parallel()
	port := linkDown("switch", "ge1", minutes(20))
	cable := plugged("display", "switch", "ge1")
	caused := func(a correlate.Alarm, by string) correlate.Alarm {
		a.Root, a.Cause = by, correlate.Cause{Alarm: by, Via: by, Protocol: "ac_power", Port: "1"}
		return a
	}
	degraded := gone("display", minutes(20))
	degraded.Effect = correlate.EffectDegraded
	strip := gone("strip", minutes(19))
	for _, c := range []struct {
		name  string
		edges []correlate.Edge
		open  []correlate.Alarm
		miss  correlate.Miss
		alarm string
		via   string
	}{
		{"nothing plugged in", nil, nil, correlate.MissRelationship, "", ""},
		{"only on another port", []correlate.Edge{plugged("display", "switch", "ge2")}, []correlate.Alarm{caused(gone("display", minutes(20)), "strip"), strip}, correlate.MissRelationship, "", ""},
		{"it answers", []correlate.Edge{cable}, nil, correlate.MissRelated, "", "display"},
		{"not an outage", []correlate.Edge{cable}, []correlate.Alarm{degraded}, correlate.MissEffect, "display", "display"},
		{"nothing explains it", []correlate.Edge{cable}, []correlate.Alarm{gone("display", minutes(20))}, correlate.MissCaused, "display", "display"},
		{"another feed is live", []correlate.Edge{cable, fed("display", "strip", "1"), fed("display", "strip-b", "1")},
			[]correlate.Alarm{caused(gone("display", minutes(20)), "strip"), strip}, correlate.MissCaused, "display", "display"},
		{"too long before", []correlate.Edge{cable}, []correlate.Alarm{caused(gone("display", minutes(9)), "strip"), gone("strip", minutes(9))}, correlate.MissTime, "display", "display"},
		{"this port explains it", []correlate.Edge{cable}, []correlate.Alarm{caused(gone("display", minutes(20)), "switch:ge1")}, correlate.MissLoop, "display", "display"},
		{"it fits now", []correlate.Edge{cable, fed("display", "strip", "1")}, []correlate.Alarm{caused(gone("display", minutes(20)), "strip"), strip}, "", "display", "display"},
	} {
		for _, v := range correlate.Explain(port, correlate.Round{Rules: shipped, Edges: c.edges, Alarms: append(c.open, port)}) {
			if v.Rule == "r-connected-component-down" && (v.Miss != c.miss || v.Alarm != c.alarm || v.Via != c.via) {
				t.Errorf("%s: %+v, want %q by alarm %q via %q", c.name, v, c.miss, c.alarm, c.via)
			}
		}
	}
}

// tangle is a random fleet wired far more densely than a real one, each component
// joined to up to three before it, with its alarms: components that stopped
// answering, and dark ports.
func tangle(rng *rand.Rand) ([]correlate.Edge, []correlate.Alarm) {
	n := 4 + rng.Intn(4)
	name := func(i int) string { return fmt.Sprintf("c%d", i) }
	var edges []correlate.Edge
	var alarms []correlate.Alarm
	had, dark := map[string]bool{}, map[string]bool{}
	for i := 1; i < n; i++ {
		for range 1 + rng.Intn(3) {
			e := correlate.Edge{Dependent: name(i), Upstream: name(rng.Intn(i)), Protocol: []string{"network", "network", "ac_power"}[rng.Intn(3)], Port: []string{"p1", "p2"}[rng.Intn(2)]}
			if key := e.Dependent + e.Upstream + e.Protocol; !had[key] {
				had[key] = true
				edges = append(edges, e)
			}
		}
	}
	for i := range n {
		if rng.Intn(4) > 0 {
			alarms = append(alarms, gone(name(i), 0))
		}
	}
	for _, e := range edges {
		if a := linkDown(e.Upstream, e.Port, 0); e.Protocol == "network" && !dark[a.ID] && rng.Intn(4) > 0 {
			dark[a.ID] = true
			alarms = append(alarms, a)
		}
	}
	return edges, alarms
}

// Several dark ports and ways round between them: one answer whatever order the
// alarms open in, and the sweep's recheck, straight after each, moves nothing.
func TestATangleGivesOneAnswerInAnyOrder(t *testing.T) {
	t.Parallel()
	fleets := 4000
	if testing.Short() {
		fleets = 800
	}
	ports := 0
	for seed := range int64(fleets) {
		rng := rand.New(rand.NewSource(seed))
		edges, alarms := tangle(rng)
		var first map[string]string
		for range 4 {
			o := &opener{edges: edges}
			var ids []string
			for k, i := range rng.Perm(len(alarms)) {
				a := alarms[i]
				a.Since = at(k * 240 / len(alarms))
				o.open(a)
				ids = append(ids, a.ID)
				was := o.roots()
				for id, now := range correlate.Recheck(correlate.Round{Rules: shipped, Edges: edges, Alarms: o.alarms, Raised: ids}) {
					if was[id] != now.Root {
						t.Fatalf("seed %d, edges %v, opened %v: a recheck moves %s from %q to %q", seed, edges, ids, id, was[id], now.Root)
					}
				}
			}
			if first == nil {
				first = o.roots()
			}
			if got := o.roots(); !maps.Equal(got, first) {
				t.Fatalf("seed %d, edges %v, opened %v: roots %v, before %v", seed, edges, ids, got, first)
			}
		}
		for _, a := range alarms {
			if a.Key == correlate.LinkKey && first[a.ID] != "" {
				ports++
			}
		}
	}
	if ports < fleets/4 {
		t.Errorf("%d ports have a root: the fleets prove too little", ports)
	}
}

// The same with a connection back up, so the wiring loops: whatever is the root,
// no alarm is its own, at any depth.
func TestATangleWithALoopNeverRootsAnAlarmInItself(t *testing.T) {
	t.Parallel()
	for seed := range int64(1500) {
		rng := rand.New(rand.NewSource(seed))
		edges, alarms := tangle(rng)
		e := edges[rng.Intn(len(edges))]
		edges = append(edges, correlate.Edge{Dependent: e.Upstream, Upstream: e.Dependent, Protocol: []string{"network", "ac_power"}[rng.Intn(2)], Port: "p3"})
		o := &opener{edges: edges}
		var ids []string
		for k, i := range rng.Perm(len(alarms)) {
			a := alarms[i]
			a.Since = at(k * 240 / len(alarms))
			o.open(a)
			ids = append(ids, a.ID)
			got := o.roots()
			if id := loops(got); id != "" {
				t.Fatalf("seed %d, edges %v, opened %v: roots %v: %s's chain never ends", seed, edges, ids, got, id)
			}
			for id, now := range correlate.Recheck(correlate.Round{Rules: shipped, Edges: edges, Alarms: o.alarms, Raised: ids}) {
				got[id] = now.Root
			}
			if id := loops(got); id != "" {
				t.Fatalf("seed %d, edges %v, opened %v, after a recheck: roots %v: %s's chain never ends", seed, edges, ids, got, id)
			}
		}
	}
}

// Components wired so that each answer undoes the one before: the chooser still
// ends, and a port it cannot settle stands alone, so people are told.
func TestAnAnswerThatUndoesItselfEnds(t *testing.T) {
	t.Parallel()
	net := func(comp, sw, port string) correlate.Edge { return plugged(comp, sw, port) }
	edges := []correlate.Edge{net("c1", "c0", "2"), net("c2", "c0", "2"), fed("c3", "c0", "1"), net("c3", "c2", "2"), fed("c4", "c3", "2"),
		fed("c4", "c2", "2"), net("c4", "c0", "2"), fed("c5", "c1", "2"), net("c5", "c1", "1"), fed("c5", "c3", "1"), net("c6", "c4", "2"), fed("c6", "c4", "1"), net("c6", "c2", "1")}
	o := &opener{edges: edges}
	for k, a := range []correlate.Alarm{linkDown("c2", "1", 0), gone("c2", 0), gone("c1", 0), gone("c4", 0), linkDown("c4", "2", 0), linkDown("c2", "2", 0), linkDown("c0", "2", 0), gone("c6", 0)} {
		a.Since = at(k * 30)
		o.open(a)
	}
	if id := loops(o.roots()); id != "" {
		t.Fatalf("roots %v: %s's chain never ends", o.roots(), id)
	}
}
