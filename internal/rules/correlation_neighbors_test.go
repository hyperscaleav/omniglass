package rules_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/rules"
)

// What a when reads of the components around each event's (#4578): upstream and
// downstream, by what the relationship carries, two steps out.

// graph is components joined by one connection each, "up>protocol>down".
type graph struct {
	links []string
	down  map[string]bool
	has   map[string]map[string]bool
}

func (g graph) Next(component string, downstream bool, protocol string) []string {
	var out []string
	for _, l := range g.links {
		p := strings.Split(l, ">")
		from, to := p[0], p[2]
		if !downstream {
			from, to = to, from
		}
		if from == component && (p[1] == protocol || protocol == rules.StepPower && (p[1] == "ac_power" || p[1] == "poe")) {
			out = append(out, to)
		}
	}
	return out
}

func (g graph) State(c string, _ time.Time) (down, answers bool) { return g.down[c], !g.down[c] }
func (g graph) Reports(c string) map[string]bool                 { return g.has[c] }

func catalogOf(keys ...string) rules.CorrelationEnvSpec {
	return rules.CorrelationEnvSpec{Property: func(k string) (string, bool) { return "string", slices.Contains(keys, k) }}
}

// holds asks src with related_event about the component cause.
func holds(t *testing.T, g graph, src, cause string) bool {
	t.Helper()
	w, err := rules.CompileCorrelation(catalogOf("battery-charge", "firmware"), src)
	if err != nil {
		t.Fatalf("%s: %v", src, err)
	}
	cache := rules.NeighborCache{}
	got, err := w.Holds(rules.CorrelationPair{Around: [2]*rules.CorrelationAround{
		w.Around(0, g, "leaf", time.Time{}, cache), w.Around(1, g, cause, time.Time{}, cache)}})
	if err != nil {
		t.Fatalf("%s: %v", src, err)
	}
	return got
}

const fed = `let fed = filter(related_event.component.downstream.power, len(.upstream.power) == 1 && !.has["battery-charge"]); `

const powerLost = fed + `any(fed, .down) && all(fed, .down) && any(related_event.component.upstream.network, any(.downstream.network, .answers))`

func TestAWhenReadsTwoStepsAroundAnEvent(t *testing.T) {
	g := graph{links: []string{"core>network>sw", "sw>poe>cam", "sw>network>cam", "pdu>ac_power>sw"}, down: map[string]bool{"cam": true, "sw": true}}
	if !holds(t, g, `any(related_event.component.downstream.power, .down && any(.upstream.network, .down))`, "sw") {
		t.Error("the camera the switch powers, down and on the network of a switch that is down, was not found")
	}
	for i := range 48 {
		name := fmt.Sprint("port-", i)
		g.links = append(g.links, "sw>poe>"+name)
		g.down[name] = true
	}
	// A 48-port switch that powers what is on it, beside a peer that answers.
	g.links = append(g.links, "core>network>peer", "core>network>sw")
	if !holds(t, g, powerLost, "sw") {
		t.Error("a 48-port switch with all it powers down and a peer answering: want power lost")
	}
	delete(g.down, "port-7")
	if holds(t, g, powerLost, "sw") {
		t.Error("one port still answers: want no claim")
	}
}

func TestPowerIsMainsAndPoETogether(t *testing.T) {
	g := graph{links: []string{"pdu>ac_power>a", "pdu>poe>b"}, down: map[string]bool{"a": true, "b": true}}
	if !holds(t, g, `len(related_event.component.downstream.power) == 2 && len(related_event.component.downstream.ac_power) == 1 && len(related_event.component.downstream.poe) == 1`, "pdu") {
		t.Error("power is not ac_power and poe together")
	}
}

func TestAWhenNamesEveryProtocolOfTheCatalog(t *testing.T) {
	for _, p := range connection.Protocols() {
		for _, src := range []string{"any(event.component.upstream." + p.Name + ", .down)", "any(related_event.component.downstream.power, any(.downstream." + p.Name + ", .answers))"} {
			if _, err := rules.CompileCorrelation(catalogOf(), src); err != nil {
				t.Errorf("%s: %v", src, err)
			}
		}
	}
}

func TestAWhenSaysWhetherAComponentReportsAKey(t *testing.T) {
	g := graph{links: []string{"pdu>ac_power>a"}, has: map[string]map[string]bool{"a": {"firmware": true}}}
	if !holds(t, g, `all(related_event.component.downstream.power, .has["firmware"] && !.has["battery-charge"])`, "pdu") {
		t.Error("has does not say what the component reports")
	}
}

// Two steps is the most, and a name that is not one is refused as the rule is
// saved: none of these compiles.
func TestAWhenWithAWrongNameOrAThirdStepIsRefused(t *testing.T) {
	for src, says := range map[string]string{
		`any(related_event.component.upstream.netwrok, .down)`:                                                     "netwrok",
		`any(related_event.upstrem.network, .down)`:                                                                "upstrem",
		`any(related_event.component.upstream.network, any(.downstream.netwrok, .down))`:                           "netwrok",
		`any(related_event.component.upstream.network, any(.downstream.network, .dwn))`:                            "dwn",
		`any(related_event.component.upstream.network, any(.downstream.network, any(.upstream.network, .down)))`:   "two steps",
		`let a = related_event.component.upstream.network; any(a, any(.upstream.power, len(.upstream.power) > 0))`: "two steps",
		`any(related_event.component.downstream.power, .has["no-such-key"])`:                                       "no-such-key",
		`any(related_event.component.downstream.power, "battery-charge" in .has)`:                                  "has",
		`any(related_event.downstream.power, .down)`:                                                               "an event has no downstream: it has type, product, value, has and component",
		`any(related_event.component.network, .down)`:                                                              "an event's component has no network: it has upstream and downstream",
		`related_event.component == event.component`:                                                               "name upstream or downstream after component",
		`any(related_event.component.upstream.network, any(.component.downstream.network, .down))`:                 "a connected component has no component",
		`none({"down": related_event.component.upstream.network}.down, any(.downstream.network, .answers))`:        "into a map",
		`none({"x": related_event.component.upstream.network}.x[0].downstream.network, .answers)`:                  "into a map",
		`any(related_event.network_peers, .answers)`:                                                               "an event has no network_peers",
		`any(related_event.component.upstream.network, .value["firmware"] == "1")`:                                 "a connected component has no value",
	} {
		_, err := rules.CompileCorrelation(catalogOf("battery-charge"), src)
		if err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: err = %v, want refused naming %q", src, err, says)
		}
	}
}

// What is read from the database is what the when names, and no more.
func TestAWhenSaysWhichStepsAndKeysItReads(t *testing.T) {
	w, err := rules.CompileCorrelation(catalogOf("battery-charge"), powerLost)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range w.Paths(1) {
		got = append(got, p.String())
	}
	want := []string{"downstream.power", "downstream.power.upstream.power", "upstream.network", "upstream.network.downstream.network"}
	if !slices.Equal(got, want) || len(w.Paths(0)) != 0 || !slices.Equal(w.Has(), []string{"battery-charge"}) || w.Checks() != 2 {
		t.Errorf("paths %v %v, has %v, checks %d; want %v on the related event, battery-charge, 2", w.Paths(0), got, w.Has(), w.Checks(), want)
	}
}

// all() over an empty list is true, as everywhere: a rule that must not claim
// on nothing says any() itself.
func TestAllOfAnEmptyListIsTrue(t *testing.T) {
	if !holds(t, graph{}, `all(related_event.component.downstream.power, .down)`, "pdu") {
		t.Error("all() of an empty list is false")
	}
	if holds(t, graph{}, powerLost, "pdu") {
		t.Error("the shipped rule claims lost power with nothing to compare")
	}
}
