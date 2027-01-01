package correlate_test

import (
	"fmt"
	"math/rand"
	"slices"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/correlate"
)

// minutes is a moment m minutes after the tests' start, as at takes it.
func minutes(m int) int { return m * 60 }

// Every pair of values, along every kind: only the shipped rules name a
// root, and every other pair leaves the alarm alone.
func TestOnlyARuleNamesARoot(t *testing.T) {
	t.Parallel()
	const reach, link, signal, lamp, hand = correlate.ReachableKey, correlate.LinkKey, correlate.SignalKey, "lamp-state", ""
	causes := map[string]bool{}
	for _, c := range []string{"network", "ac_power", "host"} {
		causes[reach+" "+c+" "+reach] = true
	}
	causes[link+" network "+reach] = true
	// The control role explains nothing: only what carries a picture or a
	// sound can take a signal away (#3752).
	causes[reach+" video "+signal], causes[reach+" audio "+signal] = true, true
	keys := []string{reach, link, signal, lamp, hand}
	for _, up := range keys {
		for _, kind := range []string{"network", "ac_power", "host", "video", "audio", "rs232_control", "poe"} {
			for _, down := range keys {
				e := correlate.Edge{Dependent: "display", Upstream: "switch", Protocol: kind, Port: "ge2"}
				cause := correlate.Alarm{ID: "cause", Component: "switch", Key: up, Since: at(0), Effect: correlate.EffectOutage}
				if up == link {
					cause.Instance = "ge2"
				}
				child := correlate.Alarm{ID: "child", Component: "display", Key: down, Since: at(1), Effect: correlate.EffectOutage}
				want := ""
				if causes[up+" "+kind+" "+down] {
					want = "cause"
				}
				alarms := []correlate.Alarm{cause, child}
				if got, _ := rootFrom(child, []correlate.Edge{e}, alarms); got != want {
					t.Errorf("%q along %s to %q: root %q, want %q", up, kind, down, got, want)
				}
				// The same answer when the cause opens second and takes in
				// what is open below it.
				d := correlate.Decide(correlate.Round{Rules: shipped, Edges: []correlate.Edge{e}, Alarms: alarms, Raised: []string{"cause"}, Adopt: []string{"child"}, Adopting: true})
				if got := d.Adopted["child"].Root; got != want {
					t.Errorf("%q opening along %s above %q takes it in under %q, want %q", up, kind, down, got, want)
				}
			}
		}
	}
}

// An alarm that opened more than five minutes before the outage is not caused
// by it, nor is one that opened more than the time limit after it, whichever way it is asked: at its own raise, when the outage opens
// and looks below it, and on a recheck.
func TestAnAlarmThatOpenedFirstIsNotCaused(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{edge("display", "switch", "network")}
	for _, c := range []struct {
		before int // seconds the display opened before the switch
		want   string
	}{{3600, ""}, {301, ""}, {300, "s"}, {60, "s"}, {-600, "s"}, {-601, ""}} {
		display, sw := outage("d", "display", 3600-c.before), outage("s", "switch", 3600)
		alarms := []correlate.Alarm{display, sw}
		if got, _ := rootFrom(display, edges, alarms); got != c.want {
			t.Errorf("opened %d s before: root %q, want %q", c.before, got, c.want)
		}
		d := correlate.Decide(correlate.Round{Rules: shipped, Edges: edges, Alarms: alarms, Raised: []string{"s"}, Adopt: []string{"d"}, Adopting: true})
		if got := d.Adopted["d"].Root; got != c.want {
			t.Errorf("opened %d s before: the outage takes it in under %q, want %q", c.before, got, c.want)
		}
		grouped := display
		grouped.Root, grouped.Named = "s", "s"
		moved, ok := correlate.Recheck(correlate.Round{Rules: shipped, Edges: edges, Alarms: []correlate.Alarm{grouped, sw}, Raised: []string{"d"}})["d"]
		if ok && moved.Root != c.want || !ok && c.want == "" {
			t.Errorf("opened %d s before and grouped: the recheck moves it (%v) to %v, want it freed only when it opened first or too late", c.before, ok, moved)
		}
	}
}

// In a chain the time is compared with the root an alarm would name. The
// display opened 8 minutes before the PDU, with a switch noticed in between:
// it may not name the PDU, and once the switch does, it may not name the
// switch, which is no root. So it stands alone.
func TestAChainComparesTheTimeWithTheRootItWouldName(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{edge("display", "switch", "network"), edge("switch", "pdu", "ac_power")}
	display, sw, pdu := outage("d", "display", 0), outage("s", "switch", minutes(4)), outage("p", "pdu", minutes(8))
	display.Root = "s"
	d := correlate.Decide(correlate.Round{Rules: shipped, Edges: edges, Alarms: []correlate.Alarm{display, sw, pdu}, Raised: []string{"p"}, Adopt: []string{"d", "s"}, Adopting: true})
	if d.Adopted["s"].Root != "p" {
		t.Errorf("the switch is under %v, want the PDU", d.Adopted["s"])
	}
	if root, ok := d.Adopted["d"]; !ok || root.Root != "" {
		t.Errorf("the display moves (%v) to %v, want it left with no root", ok, root)
	}
	// Noticed two minutes apart, all three are one group.
	display, sw, pdu = outage("d", "display", 0), outage("s", "switch", minutes(2)), outage("p", "pdu", minutes(4))
	display.Root = "s"
	d = correlate.Decide(correlate.Round{Rules: shipped, Edges: edges, Alarms: []correlate.Alarm{display, sw, pdu}, Raised: []string{"p"}, Adopt: []string{"d", "s"}, Adopting: true})
	if d.Adopted["s"].Root != "p" || d.Adopted["d"].Root != "p" {
		t.Errorf("adopted %v, want the switch and the display under the PDU", d.Adopted)
	}
	// The switch noticed last, long after the display: the display is under
	// the older PDU outage, not left out because the switch opened late.
	display, sw, pdu = outage("d", "display", minutes(1)), outage("s", "switch", minutes(10)), outage("p", "pdu", 0)
	if got, _ := rootFrom(display, edges, []correlate.Alarm{display, sw, pdu}); got != "p" {
		t.Errorf("root %q, want the PDU, past the switch that opened late", got)
	}
}

// A root that cleared and opened again is a new outage. What has been open
// since the first one opened long before the second, so it is not under it.
func TestAnOldAlarmIsNotCausedByAnOutageThatOpensAgain(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{edge("display", "switch", "network")}
	old, again := outage("d", "display", 0), outage("s2", "switch", minutes(30))
	old.Named = "s1" // the first outage, cleared
	d := correlate.Decide(correlate.Round{Rules: shipped, Edges: edges, Alarms: []correlate.Alarm{old, again}, Raised: []string{"s2"}, Adopt: []string{"d"}, Adopting: true})
	if len(d.Adopted) != 0 {
		t.Errorf("adopted %v, want nothing: the cleared root's end decides what becomes of it", d.Adopted)
	}
}

// Over random fleets no alarm names a root that opened more than five minutes
// after it, or a root that names one itself.
func TestNoAlarmNamesARootThatOpenedLongAfterIt(t *testing.T) {
	t.Parallel()
	kinds := []string{"network", "ac_power", "host", "video"}
	keys := []string{correlate.ReachableKey, correlate.ReachableKey, correlate.SignalKey}
	grouped, alone := 0, 0
	for seed := range int64(4000) {
		rng := rand.New(rand.NewSource(seed))
		n := 3 + rng.Intn(4)
		o := &opener{}
		// A tree with a few extra links, no loops.
		for i := 1; i < n; i++ {
			for j := range i {
				if j == i-1 || rng.Intn(4) == 0 {
					o.edges = append(o.edges, edge(fmt.Sprintf("c%d", i), fmt.Sprintf("c%d", j), kinds[rng.Intn(len(kinds))]))
				}
			}
		}
		now := 0
		for k, i := range rng.Perm(n) {
			now += rng.Intn(minutes(4))
			a := outage(fmt.Sprintf("a%02d", k), fmt.Sprintf("c%d", i), now)
			a.Key = keys[rng.Intn(len(keys))]
			o.open(a)
		}
		byID := map[string]correlate.Alarm{}
		for _, a := range o.alarms {
			byID[a.ID] = a
		}
		for _, a := range o.alarms {
			if a.Root == "" {
				alone++
				continue
			}
			grouped++
			if r := byID[a.Root]; a.Since.Add(correlate.NoticeGap).Before(r.Since) {
				t.Fatalf("seed %d: %s opened at %v names %s, opened at %v", seed, a.ID, a.Since, r.ID, r.Since)
			} else if r.Root != "" {
				t.Fatalf("seed %d, edges %v: %s names %s, which names %s: not one root", seed, o.edges, a.ID, r.ID, r.Root)
			}
		}
	}
	if grouped < 1000 || alone < 1000 {
		t.Errorf("%d grouped and %d alone: the fleets prove too little", grouped, alone)
	}
}

// A display with two supplies: the first power strip died long ago and the
// display went on. When it fails, that strip is not why, so it stands alone.
// With the second strip dead too, that one is why.
func TestAnOldOutageIsNotACause(t *testing.T) {
	t.Parallel()
	const day = 24 * 60 * 60
	edges := []correlate.Edge{edge("display", "strip-a", "ac_power"), edge("display", "strip-b", "ac_power")}
	display := outage("d", "display", 30*day)
	alarms := []correlate.Alarm{outage("a", "strip-a", 0), display}
	if got, _ := rootFrom(display, edges, alarms); got != "" {
		t.Errorf("root %q, want none: the strip died 30 days before", got)
	}
	alarms = append(alarms, outage("b", "strip-b", 30*day-minutes(1)))
	if got, _ := rootFrom(display, edges, alarms); got != "b" {
		t.Errorf("root %q, want the strip that died a minute before", got)
	}
}

// What is above an old outage did not reach the display through it either: the
// strip was already down when the PDU above it failed.
func TestTheWalkStopsAtAnOldOutage(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{edge("display", "strip", "ac_power"), edge("strip", "pdu", "ac_power")}
	display := outage("d", "display", minutes(60))
	alarms := []correlate.Alarm{outage("s", "strip", 0), outage("p", "pdu", minutes(59)), display}
	if got, _ := rootFrom(display, edges, alarms); got != "" {
		t.Errorf("root %q, want none: the strip between them was already down", got)
	}
}

// A cause reaches past a component with no alarm of its own, and the alarm
// names the relationship it is on: the strip between, not the PDU.
func TestACausePassesThroughASilentComponent(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{{Dependent: "display", Upstream: "strip", Protocol: "ac_power", Port: "3"}, {Dependent: "strip", Upstream: "pdu", Protocol: "ac_power", Port: "7"}}
	display := outage("d", "display", 60)
	got, _ := correlate.Root(display, shipped, edges, []correlate.Alarm{outage("p", "pdu", 0), display})
	want := correlate.Rooting{Root: "p", Cause: correlate.Cause{Alarm: "p", Rule: "r-upstream-power-lost", Via: "strip", Protocol: "ac_power", Port: "3", Event: correlate.ReachableKey, Related: correlate.ReachableKey}}
	if got != want {
		t.Errorf("rooted %+v, want %+v", got, want)
	}
}

// The way to a cause allows no more time than the strictest rule on it, and an
// event is noticed before its cause by no more than the rule's own limit.
func TestTheStrictestLimitOnTheWayHolds(t *testing.T) {
	t.Parallel()
	rules := []correlate.Rule{
		{ID: "1", Name: "no-signal", Event: correlate.SignalKey, Related: correlate.ReachableKey, Protocols: []string{"video"}, TimeLimit: 2 * time.Minute},
		{ID: "2", Name: "down", Event: correlate.ReachableKey, Related: correlate.ReachableKey, Protocols: []string{"network"}, TimeLimit: time.Hour},
	}
	edges := []correlate.Edge{edge("display", "decoder", "video"), edge("decoder", "switch", "network")}
	for _, c := range []struct {
		after int
		want  string
	}{{121, ""}, {120, "s"}, {-120, "s"}, {-121, ""}} {
		x := correlate.Alarm{ID: "d", Component: "display", Key: correlate.SignalKey, Since: at(c.after)}
		if got, _ := correlate.Root(x, rules, edges, []correlate.Alarm{x, outage("s", "switch", 0)}); got.Root != c.want {
			t.Errorf("%d s after: root %q, want %q", c.after, got.Root, c.want)
		}
	}
}

// A port that is not known, on the alarm or on the relationship, is never the
// same port, not even when neither is known.
func TestAnUnknownPortIsNeverTheSamePort(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ alarm, edge, want string }{{"ge1", "ge1", "l"}, {"ge1", "ge2", ""}, {"ge1", "", ""}, {"", "ge1", ""}, {"", "", ""}} {
		x := outage("d", "display", 1)
		l := correlate.Alarm{ID: "l", Component: "switch", Key: correlate.LinkKey, Instance: c.alarm, Since: at(0)}
		e := correlate.Edge{Dependent: "display", Upstream: "switch", Protocol: "network", Port: c.edge}
		if got, _ := rootFrom(x, []correlate.Edge{e}, []correlate.Alarm{x, l}); got != c.want {
			t.Errorf("alarm on port %q, plugged into %q: root %q, want %q", c.alarm, c.edge, got, c.want)
		}
	}
}

// The video bar on a PDU and a switch port (#3752): the PDU loses its mains, so
// the bar stops answering and its switch port goes dark. Whichever of the three
// is noticed first, the bar is under the PDU, and so is its port (#4166).
func TestAPortThatWentDarkWithItsDeviceIsNotTheCause(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{edge("bar", "pdu", "ac_power"), {Dependent: "bar", Upstream: "a-switch", Protocol: "network", Port: "ge4"}}
	for _, order := range permutations(3) {
		o := &opener{edges: edges}
		for k, i := range order {
			o.open([]correlate.Alarm{
				outage("bar", "bar", 20*k), outage("pdu", "pdu", 20*k),
				{ID: "port", Component: "a-switch", Key: correlate.LinkKey, Instance: "ge4", Since: at(20 * k)},
			}[i])
		}
		if got := o.roots(); got["bar"] != "pdu" || got["pdu"] != "" || got["port"] != "pdu" {
			t.Errorf("opened in order %v: roots %v, want the bar and its port under the PDU", order, got)
		}
	}
}

func permutations(n int) [][]int {
	if n == 0 {
		return [][]int{nil}
	}
	var out [][]int
	for _, p := range permutations(n - 1) {
		for i := range n {
			q := append(append(append([]int{}, p[:i]...), n-1), p[i:]...)
			out = append(out, q)
		}
	}
	return out
}

var (
	someKeys      = []string{correlate.ReachableKey, correlate.LinkKey, correlate.SignalKey, "lamp-state"}
	someProtocols = []string{"network", "ac_power", "video", "host"}
	somePorts     = []string{"", "p1", "p2"}
	someEffects   = []string{"", correlate.EffectOutage, correlate.EffectDegraded}
)

// someRules is a random set of rules: any values, protocols, effects and
// ports, with time limits of at least least.
func someRules(rng *rand.Rand, least time.Duration) []correlate.Rule {
	var out []correlate.Rule
	for i := range 1 + rng.Intn(5) {
		r := correlate.Rule{ID: fmt.Sprintf("r%d", i), Name: fmt.Sprintf("rule-%d", i), Event: someKeys[rng.Intn(4)], Related: someKeys[rng.Intn(4)],
			SamePort: rng.Intn(4) == 0, TimeLimit: least + time.Duration(rng.Intn(600))*time.Second}
		if rng.Intn(2) == 0 {
			r.Effect = someEffects[rng.Intn(3)]
		}
		// The value a port reports about itself is the event of a rule that
		// looks at what is plugged into it (#4166).
		if rng.Intn(3) == 0 {
			r.Event, r.SamePort, r.Downstream, r.Caused = correlate.LinkKey, true, true, true
		}
		for _, p := range someProtocols {
			if rng.Intn(2) == 0 {
				r.Protocols = append(r.Protocols, p)
			}
		}
		out = append(out, r)
	}
	return out
}

// someAlarms is up to n alarms over n components, no two about one thing.
func someAlarms(rng *rand.Rand, n int) []correlate.Alarm {
	had := map[string]bool{}
	var out []correlate.Alarm
	for range n + rng.Intn(3) {
		a := correlate.Alarm{Component: fmt.Sprintf("c%d", rng.Intn(n)), Key: someKeys[rng.Intn(4)],
			Instance: somePorts[rng.Intn(3)], Effect: someEffects[rng.Intn(3)]}
		if rng.Intn(2) == 0 {
			a.Key, a.Effect = correlate.ReachableKey, correlate.EffectOutage
		}
		if name := a.Component + "/" + a.Key + "/" + a.Instance; !had[name] {
			had[name] = true
			a.EventRule = name
			out = append(out, a)
		}
	}
	return out
}

func someEdge(rng *rand.Rand, dep, up int) correlate.Edge {
	return correlate.Edge{Dependent: fmt.Sprintf("c%d", dep), Upstream: fmt.Sprintf("c%d", up),
		Protocol: someProtocols[rng.Intn(4)], Port: somePorts[rng.Intn(3)]}
}

// One outage, all of it noticed within five minutes, gives one answer whichever
// of its alarms opens first and however they fall into rounds: the same roots,
// the same direct causes and the same relationships. Over random fleets with no
// dependency loop and random sets of rules.
func TestOneOutageGivesOneAnswerInAnyOrder(t *testing.T) {
	t.Parallel()
	fleets := 6000
	if testing.Short() {
		fleets = 600
	}
	grouped := 0
	for seed := range int64(fleets) {
		rng := rand.New(rand.NewSource(seed))
		n := 3 + rng.Intn(4)
		var edges []correlate.Edge
		for i := 1; i < n; i++ {
			for j := range i {
				for range rng.Intn(3) {
					edges = append(edges, someEdge(rng, i, j))
				}
			}
		}
		rules, alarms := shipped, someAlarms(rng, n)
		if seed%3 != 0 {
			rules = someRules(rng, correlate.NoticeGap)
		}
		var first map[string]string
		for try := range 12 {
			o := &opener{rules: rules, edges: append([]correlate.Edge(nil), edges...)}
			rng.Shuffle(len(o.edges), func(i, j int) { o.edges[i], o.edges[j] = o.edges[j], o.edges[i] })
			order := rng.Perm(len(alarms))
			name := map[string]string{"": ""}
			for k := 0; k < len(order); {
				size := 1 + rng.Intn(min(3, len(order)-k))
				var round []correlate.Alarm
				for _, i := range order[k : k+size] {
					a := alarms[i]
					a.ID, a.Since = fmt.Sprintf("a%02d", k), at(k*300/len(order))
					name[a.ID] = a.EventRule
					round = append(round, a)
					k++
				}
				o.open(round...)
			}
			got := map[string]string{}
			for _, a := range o.alarms {
				got[a.EventRule] = fmt.Sprintf("root %q cause %q by %s via %s %s %s", name[a.Root], name[a.Cause.Alarm], a.Cause.Rule, a.Cause.Via, a.Cause.Protocol, a.Cause.Port)
				if a.Root != "" {
					grouped++
				}
			}
			if first == nil {
				first = got
			}
			for id, want := range first {
				if got[id] != want {
					t.Fatalf("seed %d, order %d (%v), edges %v, rules %+v:\n%s: %s\nfirst: %s", seed, try, order, edges, rules, id, got[id], want)
				}
			}
		}
	}
	if grouped < 1000 {
		t.Errorf("%d grouped: the fleets prove too little", grouped)
	}
}

// No set of rules makes an alarm its own root, or roots it on its own
// component but for one about a port, whatever loops the relationships make, whenever the alarms open,
// and whatever is rechecked after.
func TestNoRulesMakeAnAlarmItsOwnRoot(t *testing.T) {
	t.Parallel()
	fleets := 30000
	if testing.Short() {
		fleets = 6000
	}
	grouped := 0
	for seed := range int64(fleets) {
		rng := rand.New(rand.NewSource(seed))
		n := 2 + rng.Intn(4)
		o := &opener{rules: someRules(rng, time.Minute)}
		for i := range n {
			for j := range n {
				if rng.Intn(2) == 0 { // a component can be joined to itself
					o.edges = append(o.edges, someEdge(rng, i, j))
				}
			}
		}
		alarms := someAlarms(rng, n)
		now := 0
		var ids []string
		for k := 0; k < len(alarms); {
			var round []correlate.Alarm
			for range 1 + rng.Intn(min(3, len(alarms)-k)) {
				now += rng.Intn(200)
				a := alarms[k]
				a.ID, a.Since = fmt.Sprintf("a%02d", k), at(now)
				round, ids = append(round, a), append(ids, a.ID)
				k++
			}
			o.open(round...)
		}
		check := func(when string) {
			roots, comp := o.roots(), map[string]string{}
			for _, a := range o.alarms {
				comp[a.ID] = a.Component
			}
			if id := loops(roots); id != "" {
				t.Fatalf("seed %d, %s, rules %+v, edges %v: roots %v, %s's chain never ends", seed, when, o.rules, o.edges, roots, id)
			}
			for _, a := range o.alarms {
				if (a.Root == "") != (a.Cause == correlate.Cause{}) {
					t.Fatalf("seed %d, %s: %s has root %q and cause %+v", seed, when, a.ID, a.Root, a.Cause)
				}
				if a.Root == "" {
					continue
				}
				grouped++
				// Only an alarm about a port may be under another of its own
				// component, by what is plugged into the port, and never under
				// itself.
				byPort := a.Instance != "" && slices.ContainsFunc(o.rules, func(r correlate.Rule) bool { return r.ID == a.Cause.Rule && r.Downstream })
				if a.Root == a.ID || comp[a.Cause.Alarm] == a.Component || comp[a.Root] == a.Component && !byPort {
					t.Fatalf("seed %d, %s, rules %+v, edges %v: %s names %s by %s, on its own component", seed, when, o.rules, o.edges, a.ID, a.Root, a.Cause.Alarm)
				}
			}
		}
		check("opened")
		o.edges = o.edges[:len(o.edges)*2/3]
		moved := correlate.Recheck(correlate.Round{Rules: o.rules, Edges: o.edges, Alarms: o.alarms, Raised: ids})
		for i := range o.alarms {
			if m, ok := moved[o.alarms[i].ID]; ok {
				o.alarms[i].Root, o.alarms[i].Cause = m.Root, m.Cause
			}
		}
		check("rechecked")
	}
	if grouped < 1000 {
		t.Errorf("%d grouped: the fleets prove too little", grouped)
	}
}

// Why is this not grouped: each rule names the first thing that failed, on the
// try that came closest.
func TestExplainNamesTheFirstThingThatFailed(t *testing.T) {
	t.Parallel()
	display := outage("d", "display", minutes(20))
	toSwitch := correlate.Edge{Dependent: "display", Upstream: "switch", Protocol: "network", Port: "ge2"}
	degraded := outage("s", "switch", minutes(20))
	degraded.Effect = correlate.EffectDegraded
	port := func(p string) correlate.Alarm {
		return correlate.Alarm{ID: "l", Component: "switch", Key: correlate.LinkKey, Instance: p, Since: at(minutes(19))}
	}
	looped := outage("s", "switch", minutes(20))
	looped.Root = "d"
	for _, c := range []struct {
		name  string
		rule  string
		edges []correlate.Edge
		open  []correlate.Alarm
		miss  correlate.Miss
		alarm string
		via   string
	}{
		{"another value", "r-source-down", []correlate.Edge{toSwitch}, nil, correlate.MissEvent, "", ""},
		{"no relationship", "r-upstream-network-lost", nil, nil, correlate.MissRelationship, "", ""},
		{"a relationship of another kind", "r-upstream-network-lost", []correlate.Edge{edge("display", "decoder", "video")}, []correlate.Alarm{outage("x", "decoder", 0)}, correlate.MissRelationship, "", ""},
		{"nothing wrong above", "r-upstream-network-lost", []correlate.Edge{toSwitch}, nil, correlate.MissRelated, "", "switch"},
		{"not an outage", "r-upstream-network-lost", []correlate.Edge{toSwitch}, []correlate.Alarm{degraded}, correlate.MissEffect, "s", "switch"},
		{"another port", "r-switch-port-down", []correlate.Edge{toSwitch}, []correlate.Alarm{port("ge3")}, correlate.MissPort, "l", "switch"},
		{"too long before", "r-upstream-network-lost", []correlate.Edge{toSwitch}, []correlate.Alarm{outage("s", "switch", minutes(9))}, correlate.MissTime, "s", "switch"},
		{"too long after", "r-upstream-network-lost", []correlate.Edge{toSwitch}, []correlate.Alarm{outage("s", "switch", minutes(26))}, correlate.MissTime, "s", "switch"},
		{"caused by this alarm", "r-upstream-network-lost", []correlate.Edge{toSwitch}, []correlate.Alarm{looped}, correlate.MissLoop, "s", "switch"},
		{"it fits now", "r-switch-port-down", []correlate.Edge{toSwitch}, []correlate.Alarm{port("ge2")}, "", "l", "switch"},
		{"the closest of two", "r-upstream-network-lost", []correlate.Edge{edge("display", "core", "network"), toSwitch}, []correlate.Alarm{outage("s", "switch", 0)}, correlate.MissTime, "s", "switch"},
		{"past a silent component", "r-upstream-network-lost", []correlate.Edge{toSwitch, edge("switch", "pdu", "ac_power")}, []correlate.Alarm{outage("p", "pdu", 0)}, correlate.MissTime, "p", "pdu"},
	} {
		got := correlate.Explain(display, correlate.Round{Rules: shipped, Edges: c.edges, Alarms: append(c.open, display)})
		if len(got) != len(shipped) {
			t.Fatalf("%s: %d verdicts, want one a rule", c.name, len(got))
		}
		for _, v := range got {
			if v.Rule == c.rule && (v.Miss != c.miss || v.Alarm != c.alarm || v.Edge.Upstream != c.via) {
				t.Errorf("%s: %+v, want %q by alarm %q via %q", c.name, v, c.miss, c.alarm, c.via)
			}
		}
	}
}
