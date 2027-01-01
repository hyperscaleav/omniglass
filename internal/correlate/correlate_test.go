package correlate_test

import (
	"fmt"
	"math/rand"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/correlate"
)

var t0 = time.Date(2026, 12, 3, 14, 2, 0, 0, time.UTC)

func at(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }

func edge(dep, up, kind string) correlate.Edge {
	return correlate.Edge{Dependent: dep, Upstream: up, Protocol: kind}
}

// outage is a component that stopped answering: the alarm the defined causes
// start from.
func outage(id, comp string, since int) correlate.Alarm {
	return correlate.Alarm{ID: id, Component: comp, Key: correlate.ReachableKey, Since: at(since), Effect: correlate.EffectOutage}
}

// shipped is the platform's own rules, as the seed declares them (a test
// in internal/seed holds the two together).
var shipped = []correlate.Rule{
	{ID: "r-switch-port-down", Name: "switch-port-down", Shipped: true, Event: correlate.ReachableKey, Related: correlate.LinkKey,
		Protocols: []string{"network"}, SamePort: true, TimeLimit: 10 * time.Minute},
	// Of the two about power the one whose when reads more is named (their whens
	// are tried in evidence_test.go).
	checking("upstream-power-lost", 2, "ac_power"),
	checking("upstream-down", 1, "ac_power"),
	lost("upstream-network-lost", "network"),
	lost("host-down", "host"),
	{ID: "r-source-down", Name: "source-down", Shipped: true, Event: correlate.SignalKey, Related: correlate.ReachableKey,
		Effect: correlate.EffectOutage, Protocols: []string{"video", "audio"}, TimeLimit: 10 * time.Minute},
	{ID: "r-connected-component-down", Name: "connected-component-down", Shipped: true, Event: correlate.LinkKey, Related: correlate.ReachableKey,
		Effect: correlate.EffectOutage, Protocols: []string{"network"}, SamePort: true, Downstream: true, Caused: true, TimeLimit: 10 * time.Minute},
}

// lost is a shipped rule about a component that stopped answering since the one
// it depends on for protocols did.
func lost(name string, protocols ...string) correlate.Rule {
	return correlate.Rule{ID: "r-" + name, Name: name, Shipped: true, Event: correlate.ReachableKey, Related: correlate.ReachableKey,
		Effect: correlate.EffectOutage, Protocols: protocols, TimeLimit: 10 * time.Minute}
}

// checking is lost with a when that reads n things.
func checking(name string, n int, protocols ...string) correlate.Rule {
	r := lost(name, protocols...)
	r.Checks = n
	return r
}

// rootFrom is x's root by the shipped rules.
func rootFrom(x correlate.Alarm, edges []correlate.Edge, alarms []correlate.Alarm) (string, bool) {
	r, ok := correlate.Root(x, shipped, edges, alarms)
	return r.Root, ok
}

// rootOf is the root of a component that stopped answering at 60.
func rootOf(t *testing.T, comp string, edges []correlate.Edge, alarms []correlate.Alarm) string {
	t.Helper()
	r, _ := rootFrom(outage("x", comp, 60), edges, alarms)
	return r
}

// noSignalRoot is the root of a component with no signal since 60.
func noSignalRoot(t *testing.T, comp string, edges []correlate.Edge, alarms []correlate.Alarm) string {
	t.Helper()
	r, _ := rootFrom(correlate.Alarm{ID: "x", Component: comp, Key: correlate.SignalKey, Since: at(60)}, edges, alarms)
	return r
}

// A switch in outage roots every component reached through it, and the
// component itself is no root of its own alarm.
func TestRootIsTheUpstreamInOutage(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{edge("decoder", "switch", "network"), edge("speaker", "amp", "ac_power")}
	alarms := []correlate.Alarm{outage("sw-down", "switch", 0)}
	if got := rootOf(t, "decoder", edges, alarms); got != "sw-down" {
		t.Errorf("decoder root = %q, want sw-down", got)
	}
	if got := rootOf(t, "speaker", edges, alarms); got != "" {
		t.Errorf("speaker root = %q, want none: its amplifier is fine", got)
	}
	if got := rootOf(t, "switch", edges, alarms); got != "" {
		t.Errorf("switch root = %q, want none: its own alarm explains nothing of itself", got)
	}
}

// Every kind correlates, transitively: a speaker with no signal, fed by an
// amplifier powered from a PDU whose feed is down, and a panel on a codec. A
// chain is causes one after another, so the speaker itself still answering is
// no part of it: a signal does not carry a component that stops answering.
func TestRootFollowsEveryKindTransitively(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{edge("speaker", "amp", "video"), edge("amp", "pdu", "ac_power"), edge("panel", "codec", "host")}
	alarms := []correlate.Alarm{outage("pdu-down", "pdu", 0), outage("codec-down", "codec", 5)}
	if got := noSignalRoot(t, "speaker", edges, alarms); got != "pdu-down" {
		t.Errorf("speaker root = %q, want pdu-down two hops up", got)
	}
	if got := rootOf(t, "speaker", edges, alarms); got != "" {
		t.Errorf("a speaker that stopped answering has root %q, want none: what feeds it does not carry its network", got)
	}
	if got := rootOf(t, "panel", edges, alarms); got != "codec-down" {
		t.Errorf("panel root = %q, want codec-down by host", got)
	}
}

// The nearest upstream in outage roots it; at one distance the one that began
// well before the others, then the first component by id.
func TestRootIsTheNearestThenTheOneWellBefore(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{
		edge("decoder", "edge-sw", "network"), edge("edge-sw", "core-sw", "network"),
		edge("decoder", "server", "host"),
	}
	alarms := []correlate.Alarm{outage("core", "core-sw", 0), outage("server", "server", 30)}
	if got := rootOf(t, "decoder", edges, alarms); got != "server" {
		t.Errorf("root = %q, want server: one hop beats two", got)
	}
	// Five minutes and more before the other, an outage came first.
	alarms = []correlate.Alarm{outage("server", "server", 0), outage("edge", "edge-sw", -301)}
	if got := rootOf(t, "decoder", edges, alarms); got != "edge" {
		t.Errorf("root = %q, want edge: at one hop the outage that began well before", got)
	}
	alarms = []correlate.Alarm{outage("server", "server", -301), outage("edge", "edge-sw", 0)}
	if got := rootOf(t, "decoder", edges, alarms); got != "server" {
		t.Errorf("root = %q, want server: at one hop the outage that began well before", got)
	}
	// Closer than that nobody can say which came first, so the time each was
	// noticed does not decide.
	for _, gap := range []int{-300, -10, 0, 10, 300} {
		alarms = []correlate.Alarm{outage("a", "server", gap), outage("b", "edge-sw", 0)}
		if got := rootOf(t, "decoder", edges, alarms); got != "b" {
			t.Errorf("the server noticed %d s after the switch: root = %q, want b, the first component by id", gap, got)
		}
	}
}

// A caused upstream passes its own root on, so a chain names one root
// (ADR-1652 point 5's rule for the hold); a promoted alarm is a root.
func TestRootOfACausedUpstreamIsItsRoot(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{edge("decoder", "edge-sw", "network"), edge("edge-sw", "core-sw", "network")}
	edgeAlarm := outage("edge", "edge-sw", 5)
	edgeAlarm.Root = "core"
	alarms := []correlate.Alarm{edgeAlarm}
	if got := rootOf(t, "decoder", edges, alarms); got != "core" {
		t.Errorf("root = %q, want core, the edge switch's own root", got)
	}
}

// Only an outage explains: a degraded upstream roots nothing, though its rule
// reads the right value. A port alarm
// (an alarm on the upstream whose instance is the edge's port) roots the
// component plugged into that port, and no other.
func TestOnlyAnOutageOrTheEdgesPortExplains(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{
		{Dependent: "cam-1", Upstream: "switch", Protocol: "network", Port: "ge2"},
		{Dependent: "cam-2", Upstream: "switch", Protocol: "network", Port: "ge3"},
	}
	alarms := []correlate.Alarm{
		{ID: "slow", Component: "switch", Key: correlate.ReachableKey, Since: at(0)},
		{ID: "ge2-down", Component: "switch", Key: correlate.LinkKey, Instance: "ge2", Since: at(1)},
	}
	if got := rootOf(t, "cam-1", edges, alarms); got != "ge2-down" {
		t.Errorf("cam-1 root = %q, want ge2-down, its own port", got)
	}
	if got := rootOf(t, "cam-2", edges, alarms); got != "" {
		t.Errorf("cam-2 root = %q, want none: neither its port nor its switch is down", got)
	}
	// A port alarm at a level that takes its component out (an operator's
	// own port rule raised at High) still explains its port alone.
	loud := []correlate.Alarm{{ID: "ge2-loud", Component: "switch", Key: correlate.LinkKey, Instance: "ge2", Since: at(1), Effect: correlate.EffectOutage}}
	if got := rootOf(t, "cam-1", edges, loud); got != "ge2-loud" {
		t.Errorf("cam-1 root = %q, want ge2-loud", got)
	}
	if got := rootOf(t, "cam-2", edges, loud); got != "" {
		t.Errorf("cam-2 root = %q, want none: an outage-level alarm about ge2 says nothing of ge3", got)
	}
}

// A cycle terminates, and never roots a component in its own outage.
func TestRootIsCycleSafe(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{edge("a", "b", "host"), edge("b", "c", "network"), edge("c", "a", "ac_power")}
	alarms := []correlate.Alarm{outage("a-down", "a", 0)}
	if got := rootOf(t, "a", edges, alarms); got != "" {
		t.Errorf("a root = %q, want none: the cycle leads back to itself", got)
	}
	if got := rootOf(t, "b", edges, alarms); got != "a-down" {
		t.Errorf("b root = %q, want a-down through the cycle", got)
	}
	// A caused alarm whose root is on the component being judged
	// passes nothing back to it.
	loop := outage("c-down", "c", 1)
	loop.Root = "b-own"
	if got := rootOf(t, "b", edges, []correlate.Alarm{loop, outage("b-own", "b", 0)}); got != "" {
		t.Errorf("b root = %q, want none: c's root is b's own alarm", got)
	}
}

// The one precedence (#3632): a relationship root comes before rule-to-rule
// explains, whichever opened first; with no relationship root, explains
// decides; with neither, there is no root.
func TestChooseTakesARelationshipRootBeforeExplains(t *testing.T) {
	t.Parallel()
	rel := []correlate.Alarm{outage("pdu", "pdu", 30)}
	exp := []correlate.Alarm{{ID: "routing", Since: at(0)}}
	if got, ok := correlate.Choose(rel, exp); !ok || got != "pdu" {
		t.Errorf("root = %q (%v), want pdu: a relationship root comes first though explains opened earlier", got, ok)
	}
	if got, ok := correlate.Choose(nil, exp); !ok || got != "routing" {
		t.Errorf("root = %q (%v), want routing: explains when no relationship offers one", got, ok)
	}
	if got, ok := correlate.Choose(nil, nil); ok || got != "" {
		t.Errorf("root = %q (%v), want none", got, ok)
	}
}

// Among the alarms a step offers, the earliest opened is the root, then the
// smaller id, and a caused alarm passes its own root on.
func TestChooseNamesTheEarliestOpened(t *testing.T) {
	t.Parallel()
	exp := []correlate.Alarm{{ID: "late", Since: at(20)}, {ID: "b", Since: at(10)}, {ID: "a", Since: at(10)}}
	if got, _ := correlate.Choose(nil, exp); got != "a" {
		t.Errorf("root = %q, want a: the earliest, then the smaller id", got)
	}
	exp[2].Root = "chain-top"
	if got, _ := correlate.Choose(nil, exp); got != "chain-top" {
		t.Errorf("root = %q, want chain-top: the earliest's own root", got)
	}
}

// A round's raised alarms are rooted together, nearest first: a display under
// a switch under a PDU, all raised in one round, all name the PDU's alarm, in
// whatever order the round lists them; a component with nothing above it
// down is a root.
func TestDecideFlattensARoundNearestFirst(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{edge("display", "switch", "network"), edge("switch", "pdu", "ac_power"), edge("speaker", "amp", "host")}
	alarms := []correlate.Alarm{outage("d", "display", 0), outage("s", "switch", 0), outage("p", "pdu", 0), outage("k", "speaker", 0)}
	for _, raised := range [][]string{{"d", "s", "p", "k"}, {"p", "s", "d", "k"}, {"s", "k", "d", "p"}} {
		got := correlate.Decide(correlate.Round{Rules: shipped, Edges: edges, Alarms: alarms, Raised: raised, Adopting: true})
		want := map[string]string{"d": "p", "s": "p"}
		if len(got.Raised) != len(want) || got.Raised["d"].Root != "p" || got.Raised["s"].Root != "p" || len(got.Adopted) != 0 {
			t.Errorf("raised %v: roots %v, adopted %v; want %v and none adopted", raised, got.Raised, got.Adopted, want)
		}
	}
}

// A round's outage adopts the open alarms below it: one with no root, and one
// whose root is below the outage (flattened onto it). An adoptable alarm the
// outage does not reach keeps its root.
func TestDecideAdoptsBelowAnOutage(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{edge("display", "switch", "network"), edge("switch", "pdu", "ac_power"), edge("panel", "other", "network")}
	switchAlarm := outage("s", "switch", 0)
	display := outage("d", "display", 5)
	display.Root = "s"
	alarms := []correlate.Alarm{switchAlarm, display, outage("p", "pdu", 10), outage("n", "panel", 3)}
	got := correlate.Decide(correlate.Round{Rules: shipped, Edges: edges, Alarms: alarms, Raised: []string{"p"}, Adopt: []string{"s", "d", "n"}, Adopting: true})
	if len(got.Raised) != 0 {
		t.Errorf("the PDU's alarm is rooted under %v, want a root", got.Raised)
	}
	if len(got.Adopted) != 2 || got.Adopted["s"].Root != "p" || got.Adopted["d"].Root != "p" {
		t.Errorf("adopted %v, want the switch's and the display's alarms under p", got.Adopted)
	}
}

// A dependency cycle, every component in it raising at once, terminates, and
// no alarm is rooted in its own component.
func TestDecideTerminatesOnACycle(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{edge("a", "b", "host"), edge("b", "c", "network"), edge("c", "a", "ac_power")}
	alarms := []correlate.Alarm{outage("a1", "a", 0), outage("b1", "b", 0), outage("c1", "c", 0)}
	got := correlate.Decide(correlate.Round{Rules: shipped, Edges: edges, Alarms: alarms, Raised: []string{"a1", "b1", "c1"}, Adopting: true})
	comp := map[string]string{"a1": "a", "b1": "b", "c1": "c"}
	if len(got.Raised) == 0 || len(got.Raised) == 3 {
		t.Errorf("roots %v: want at least one root and at least one caused alarm", got.Raised)
	}
	for id, r := range got.Raised {
		root := r.Root
		if comp[root] == comp[id] {
			t.Errorf("%s is rooted in its own component's alarm %s", id, root)
		}
		if _, rooted := got.Raised[root]; rooted {
			t.Errorf("%s names %s, which is itself rooted: a chain is not flattened", id, root)
		}
	}
}

// Lift flattens a chain of roots onto its top, stops below a promoted or
// cleared link, and terminates on a cycle.
func TestLiftFlattensAChain(t *testing.T) {
	t.Parallel()
	links := map[string]correlate.Link{
		"leaf": {Root: "mid"}, "mid": {Root: "top"}, "top": {},
		"under-promoted": {Root: "promoted"}, "promoted": {Root: "top", Promoted: true},
		"under-cleared": {Root: "mid2"}, "mid2": {Root: "gone"}, "gone": {Cleared: true},
		"x": {Root: "y"}, "y": {Root: "z"}, "z": {Root: "y"},
	}
	got := correlate.Lift([]string{"leaf", "mid", "under-promoted", "under-cleared", "x"}, links)
	if len(got) != 2 || got["leaf"] != "top" || got["x"] != "z" {
		t.Errorf("lifted %v, want leaf onto top and x onto z, nothing else", got)
	}
}

// opener is a fleet as storage keeps it: each alarm opened is a round of its
// own, every alarm already open is one it may adopt (Decide keeps to those
// below a raise), and the round's decision written back. Its rules are the
// shipped ones when it names none.
type opener struct {
	rules  []correlate.Rule
	edges  []correlate.Edge
	alarms []correlate.Alarm
}

func (o *opener) open(raised ...correlate.Alarm) correlate.Decision {
	var round, adopt []string
	for _, a := range o.alarms {
		adopt = append(adopt, a.ID)
	}
	for _, a := range raised {
		round = append(round, a.ID)
	}
	o.alarms = append(o.alarms, raised...)
	rules := o.rules
	if rules == nil {
		rules = shipped
	}
	d := correlate.Decide(correlate.Round{Rules: rules, Edges: o.edges, Alarms: o.alarms, Raised: round, Adopt: adopt, Adopting: true})
	for i := range o.alarms {
		if r, ok := d.Raised[o.alarms[i].ID]; ok {
			o.alarms[i].Root, o.alarms[i].Cause = r.Root, r.Cause
		}
		if r, ok := d.Adopted[o.alarms[i].ID]; ok {
			o.alarms[i].Root, o.alarms[i].Cause = r.Root, r.Cause
		}
	}
	return d
}

func (o *opener) roots() map[string]string {
	out := map[string]string{}
	for _, a := range o.alarms {
		out[a.ID] = a.Root
	}
	return out
}

// loops reports the first alarm whose chain of roots never ends at an alarm
// with no root, "" when every chain ends.
func loops(roots map[string]string) string {
	for id := range roots {
		seen := map[string]bool{}
		for cur := id; cur != ""; cur = roots[cur] {
			if seen[cur] {
				return id
			}
			seen[cur] = true
		}
	}
	return ""
}

// A switch powered from a PDU whose management port is on that switch: a
// cycle across kinds, which the dependency writes allow. The PDU's outage,
// open first, stays the root; the switch's outage, opened after, is its
// caused alarm, never the other way round.
func TestDecideKeepsTheOlderOutageTheRootAcrossAKindCycle(t *testing.T) {
	t.Parallel()
	o := &opener{edges: []correlate.Edge{
		{Dependent: "switch", Upstream: "pdu", Protocol: "ac_power", Port: "1"},
		{Dependent: "pdu", Upstream: "switch", Protocol: "network"},
	}}
	// Ids sort by age, as the alarms' time-ordered uuids do.
	o.open(outage("a1-pdu", "pdu", 0))
	o.open(outage("a2-switch", "switch", 60))
	if got := o.roots(); got["a2-switch"] != "a1-pdu" || got["a1-pdu"] != "" {
		t.Errorf("roots %v, want the switch's alarm under the PDU's, and the PDU's a root", got)
	}
}

// A ring of four, its alarms opened one at a time out of ring order: every
// chain of roots ends at a root, and none is rooted at another that is
// rooted at it.
func TestDecideLeavesNoRootLoopInARing(t *testing.T) {
	t.Parallel()
	o := &opener{edges: []correlate.Edge{
		edge("c0", "c3", "network"), edge("c1", "c0", "network"), edge("c2", "c1", "network"),
		{Dependent: "c3", Upstream: "c2", Protocol: "ac_power", Port: "1"},
	}}
	for k, c := range []string{"c3", "c1", "c0", "c2"} {
		o.open(outage(fmt.Sprintf("a%d", k), c, k))
	}
	got := o.roots()
	if id := loops(got); id != "" {
		t.Fatalf("roots %v: %s's chain of roots never ends", got, id)
	}
	tops := 0
	for _, r := range got {
		if r == "" {
			tops++
		}
	}
	if tops == 0 {
		t.Errorf("roots %v: no alarm is a root", got)
	}
}

// Over random graphs, cycles across kinds included, and alarms opened one
// round at a time (one alarm or several together), no chain of roots loops:
// every chain ends at an alarm with no root, and no alarm names an alarm on
// its own component.
func TestDecideNeverLoopsOverRandomGraphs(t *testing.T) {
	t.Parallel()
	rounds := 20000
	if testing.Short() {
		rounds = 2000
	}
	for seed := range int64(rounds) {
		rng := rand.New(rand.NewSource(seed))
		n := 2 + rng.Intn(5)
		o := &opener{}
		for i := range n {
			for j := range n {
				if i != j && rng.Intn(3) == 0 {
					o.edges = append(o.edges, edge(fmt.Sprintf("c%d", i), fmt.Sprintf("c%d", j), "network"))
				}
			}
		}
		k := 0
		perm := rng.Perm(n)
		for len(perm) > 0 {
			size := 1 + rng.Intn(len(perm))
			var round []correlate.Alarm
			for _, i := range perm[:size] {
				round = append(round, outage(fmt.Sprintf("a%02d", k), fmt.Sprintf("c%d", i), k/2))
				k++
			}
			perm = perm[size:]
			o.open(round...)
		}
		got := o.roots()
		if id := loops(got); id != "" {
			t.Fatalf("seed %d, edges %v: roots %v, %s's chain never ends", seed, o.edges, got, id)
		}
		comp := map[string]string{}
		for _, a := range o.alarms {
			comp[a.ID] = a.Component
		}
		for id, r := range got {
			if r != "" && comp[r] == comp[id] {
				t.Fatalf("seed %d: %s is rooted at %s on its own component", seed, id, r)
			}
		}
	}
}

// A root the round did not read is passed on all the same. F on U still names
// its open root R on V, though the edge from U to V was deleted since, so R
// is not among the round's alarms. One round raises X1 on W (under T, and
// under U through Y), then X2, an outage on T. X1 is rooted at R through F,
// then X2 takes it in: T is nearer to W than U is. The answer does not depend
// on which alarm the round lists or raises first. With no X2, X1 is under R.
func TestDecideReadsARootOutsideTheRound(t *testing.T) {
	t.Parallel()
	edges := []correlate.Edge{edge("W", "T", "network"), edge("W", "Y", "network"), edge("Y", "U", "network")}
	f := outage("F", "U", 0)
	f.Root, f.Named, f.NamedSince = "R", "R", at(0)
	x1, x2 := outage("X1", "W", 9), outage("X2", "T", 9)
	d := correlate.Decide(correlate.Round{Rules: shipped, Edges: edges, Alarms: []correlate.Alarm{x1, f}, Raised: []string{"X1"}, Adopting: true})
	if d.Raised["X1"].Root != "R" || d.Raised["X1"].Alarm != "F" || len(d.Adopted) != 0 {
		t.Errorf("raised %v adopted %v, want X1 under R by F", d.Raised, d.Adopted)
	}
	for _, raised := range [][]string{{"X1", "X2"}, {"X2", "X1"}} {
		for _, alarms := range [][]correlate.Alarm{{x1, f, x2}, {f, x1, x2}} {
			d := correlate.Decide(correlate.Round{Rules: shipped, Edges: edges, Alarms: alarms, Raised: raised, Adopting: true})
			if d.Raised["X1"].Root != "X2" || d.Raised["X2"].Root != "" || len(d.Adopted) != 0 {
				t.Errorf("listed first %s, raised %v: raised %v adopted %v, want X1 under X2, nothing adopted", alarms[0].ID, raised, d.Raised, d.Adopted)
			}
		}
	}
}

// Rechecking many alarms together gives what asking about them one at a time
// gives, each asked with the answers before it written, until nothing moves:
// over random graphs, cycles included, after relationships are removed.
func TestRecheckTogetherIsOneAtATime(t *testing.T) {
	t.Parallel()
	rounds := 20000
	if testing.Short() {
		rounds = 2000
	}
	drops, moves := 0, 0
	for seed := range int64(rounds) {
		rng := rand.New(rand.NewSource(seed))
		n := 3 + rng.Intn(5)
		o := &opener{}
		for i := range n {
			for j := range n {
				if i != j && rng.Intn(3) == 0 {
					o.edges = append(o.edges, edge(fmt.Sprintf("c%d", i), fmt.Sprintf("c%d", j), "network"))
				}
			}
		}
		for k, i := range rng.Perm(n) {
			o.open(outage(fmt.Sprintf("a%02d", k), fmt.Sprintf("c%d", i), k/2))
		}
		var left []correlate.Edge
		for _, e := range o.edges {
			if rng.Intn(3) > 0 {
				left = append(left, e)
			}
		}
		var ids []string
		before := map[string]string{}
		one := append([]correlate.Alarm(nil), o.alarms...)
		for _, a := range one {
			ids = append(ids, a.ID)
			before[a.ID] = a.Root
		}
		for changed, pass := true, 0; changed && pass < 64; pass++ {
			changed = false
			for i := range one {
				if one[i].Root == "" {
					continue
				}
				now := correlate.Decide(correlate.Round{Rules: shipped, Edges: left, Alarms: one, Raised: []string{one[i].ID}}).Raised[one[i].ID].Root
				if now != one[i].Root {
					one[i].Root, one[i].Named = now, now // its time read again from the round
					changed = true
				}
			}
		}
		moved := correlate.Recheck(correlate.Round{Rules: shipped, Edges: left, Alarms: o.alarms, Raised: ids})
		for _, a := range one {
			got := before[a.ID]
			if m, ok := moved[a.ID]; ok {
				got = m.Root
			}
			if got != a.Root {
				t.Fatalf("seed %d, edges %v: %s = %q together, %q one at a time", seed, left, a.ID, got, a.Root)
			}
			switch {
			case got == before[a.ID]:
			case got == "":
				drops++
			default:
				moves++
			}
		}
	}
	if drops == 0 || moves == 0 {
		t.Errorf("%d roots dropped and %d moved: the graphs prove too little", drops, moves)
	}
}
