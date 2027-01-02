package correlate_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/seed"
)

// The scenarios of #4578, run on the shipped rules as the seed declares them,
// their whens compiled and asked as storage asks them, with the alarms opened in
// every order and then checked again as the sweep does.

// failed is a component of a scenario that has an alarm: its value reads down.
// answers is one that kept answering all along. A component in neither list is
// not monitored.
type scene struct {
	edges   []correlate.Edge
	failed  []string // each with an alarm; all failed at about the same time
	ports   []correlate.Alarm
	answers []string
	battery []string
	// back is the failed components that answer again at the end, before their
	// alarms have cleared.
	back []string
	// want is each alarm's component as "root reason", "" for one that stands alone.
	want map[string]string
}

func net(dep, up string) correlate.Edge   { return edge(dep, up, "network") }
func power(dep, up string) correlate.Edge { return edge(dep, up, "ac_power") }

var scenes = map[string]scene{
	"power comes back and one thing is up before the rest": {
		edges:   []correlate.Edge{net("pdu", "switch"), net("peer", "switch"), power("display", "pdu"), power("camera", "pdu")},
		failed:  []string{"pdu", "display", "camera"},
		back:    []string{"camera"},
		answers: []string{"switch", "peer"},
		want:    map[string]string{"pdu": "", "display": "pdu upstream-power-lost", "camera": "pdu upstream-power-lost"},
	},
	"a PDU loses power and a peer still answers": {
		edges:   []correlate.Edge{net("pdu", "switch"), net("peer", "switch"), power("display", "pdu")},
		failed:  []string{"pdu", "display"},
		answers: []string{"switch", "peer"},
		want:    map[string]string{"pdu": "", "display": "pdu upstream-power-lost"},
	},
	"a PDU loses power and takes two things": {
		edges:   []correlate.Edge{net("pdu", "switch"), net("peer", "switch"), net("display", "switch"), power("display", "pdu"), power("camera", "pdu")},
		failed:  []string{"pdu", "display", "camera"},
		answers: []string{"switch", "peer"},
		want:    map[string]string{"pdu": "", "display": "pdu upstream-power-lost", "camera": "pdu upstream-power-lost"},
	},
	"a switch dies": {
		edges:  []correlate.Edge{net("pdu", "switch"), net("peer", "switch"), net("display", "switch"), power("display", "pdu")},
		failed: []string{"switch", "pdu", "display", "peer"},
		want: map[string]string{"switch": "", "pdu": "switch upstream-network-lost", "peer": "switch upstream-network-lost",
			"display": "switch upstream-network-lost"},
	},
	"a switch dies, the display on the PDU alone": {
		edges:  []correlate.Edge{net("pdu", "switch"), net("peer", "switch"), power("display", "pdu")},
		failed: []string{"switch", "pdu", "display", "peer"},
		want: map[string]string{"switch": "", "pdu": "switch upstream-network-lost", "peer": "switch upstream-network-lost",
			"display": "switch upstream-down"},
	},
	"the network drops and the switch is not monitored": {
		edges:  []correlate.Edge{net("pdu", "switch"), net("peer", "switch"), power("display", "pdu")},
		failed: []string{"pdu", "display", "peer"},
		want:   map[string]string{"pdu": "", "peer": "", "display": "pdu upstream-down"},
	},
	"the network drops and the PDU's connection is not declared": {
		edges:  []correlate.Edge{net("peer", "switch"), power("display", "pdu")},
		failed: []string{"pdu", "display", "peer"},
		want:   map[string]string{"pdu": "", "peer": "", "display": "pdu upstream-down"},
	},
	"only the PDU's port goes dark and the display fails by itself": {
		edges: []correlate.Edge{{Dependent: "pdu", Upstream: "switch", Protocol: "network", Port: "p1"}, net("peer", "switch"),
			power("display", "pdu"), power("camera", "pdu")},
		failed:  []string{"pdu", "display"},
		ports:   []correlate.Alarm{{ID: "switch.p1", Component: "switch", Key: correlate.LinkKey, Instance: "p1", Since: at(0)}},
		answers: []string{"switch", "peer", "camera"},
		want:    map[string]string{"pdu": "switch switch-port-down", "display": "", "switch": ""},
	},
	"the PDU powers the switch and loses power": {
		edges:  []correlate.Edge{power("switch", "pdu"), power("display", "pdu"), net("pdu", "switch"), net("display", "switch"), net("peer", "switch")},
		failed: []string{"pdu", "switch", "display", "peer"},
		want: map[string]string{"pdu": "", "switch": "pdu upstream-down", "display": "pdu upstream-down",
			"peer": "pdu upstream-network-lost"},
	},
	"a second live feed stays up": {
		edges:   []correlate.Edge{net("pdu", "switch"), net("peer", "switch"), power("display", "pdu"), power("server", "pdu"), power("server", "pdu-2")},
		failed:  []string{"pdu", "display"},
		answers: []string{"switch", "peer", "server", "pdu-2"},
		want:    map[string]string{"pdu": "", "display": "pdu upstream-power-lost"},
	},
	"one on battery stays up": {
		edges:   []correlate.Edge{net("pdu", "switch"), net("peer", "switch"), power("display", "pdu"), power("camera", "pdu")},
		failed:  []string{"pdu", "display"},
		answers: []string{"switch", "peer", "camera"},
		battery: []string{"camera"},
		want:    map[string]string{"pdu": "", "display": "pdu upstream-power-lost"},
	},
	"one dependent and no peers": {
		edges:  []correlate.Edge{power("display", "pdu")},
		failed: []string{"pdu", "display"},
		want:   map[string]string{"pdu": "", "display": "pdu upstream-down"},
	},
	"nothing on the network is monitored": {
		edges:  []correlate.Edge{net("pdu", "switch"), net("peer", "switch"), power("display", "pdu")},
		failed: []string{"pdu", "display"},
		want:   map[string]string{"pdu": "", "display": "pdu upstream-down"},
	},
	"another thing on the PDU is not monitored": {
		edges:   []correlate.Edge{net("pdu", "switch"), net("peer", "switch"), power("display", "pdu"), power("lamp", "pdu")},
		failed:  []string{"pdu", "display"},
		answers: []string{"switch", "peer"},
		want:    map[string]string{"pdu": "", "display": "pdu upstream-down"},
	},
}

// shippedWhens is the shipped rules, the whens the seed gives them compiled.
func shippedWhens(t *testing.T) ([]correlate.Rule, map[string]*rules.CorrelationWhen) {
	t.Helper()
	specs, err := seed.CorrelationRules()
	if err != nil {
		t.Fatal(err)
	}
	var out []correlate.Rule
	whens := map[string]*rules.CorrelationWhen{}
	none := rules.CorrelationEnvSpec{Property: func(string) (string, bool) { return "", false }, Metric: func(k string) bool { return k == "battery-charge" }}
	for _, s := range specs {
		var when *rules.CorrelationWhen
		if s.When != "" {
			when, err = rules.CompileCorrelation(none, s.When)
			if err != nil {
				t.Fatalf("%s: %v", s.Name, err)
			}
			whens["r-"+s.Name] = when
		}
		for _, e := range s.Event {
			for _, rel := range s.Related {
				r := correlate.Rule{ID: "r-" + s.Name, Name: s.Name, Shipped: true, Event: e.SampleKey, Related: rel.SampleKey,
					Effect: rel.AlarmEffect, Protocols: s.Relationship.Protocols, SamePort: e.SamePort || rel.SamePort,
					Downstream: s.Relationship.Side == "downstream", Caused: rel.Caused != nil && *rel.Caused, TimeLimit: s.TimeLimit}
				if when != nil {
					r.Checks = when.Checks()
				}
				out = append(out, r)
			}
		}
	}
	return out, whens
}

// world is a scene part way through: the components noticed as failed so far,
// and, once over, those that answer again.
func (s scene) world(noticed map[string]bool, fresh, over bool) *correlate.World {
	w := &correlate.World{Edges: s.edges, Has: map[string]map[string]bool{}, Readings: map[string]correlate.Reading{}}
	for _, c := range s.battery {
		w.Has[c] = map[string]bool{"battery-charge": true}
	}
	for _, c := range s.failed {
		// One not yet noticed still shows the reading from before the outage.
		r := correlate.Reading{Up: true, Changed: at(-3600), Read: at(-10)}
		if noticed[c] {
			r = correlate.Reading{Down: true, Changed: at(0), Read: at(5)}
		}
		if over && slices.Contains(s.back, c) {
			r = correlate.Reading{Up: true, Changed: at(40), Read: at(45)}
		}
		w.Readings[c] = r
	}
	for _, c := range s.answers {
		r := correlate.Reading{Up: true, Changed: at(-3600), Read: at(-10)}
		if fresh {
			r.Read = at(30)
		}
		w.Readings[c] = r
	}
	return w
}

func (s scene) alarms() []correlate.Alarm {
	var out []correlate.Alarm
	for _, c := range s.failed {
		out = append(out, outage(c, c, 0))
	}
	return append(out, s.ports...)
}

func bound(all []correlate.Rule, whens map[string]*rules.CorrelationWhen, w *correlate.World) []correlate.Rule {
	out := slices.Clone(all)
	for i, r := range out {
		when := whens[r.ID]
		if when == nil {
			continue
		}
		out[i].When = func(_, related correlate.Alarm, e correlate.Edge) bool {
			cache := rules.NeighborCache{}
			holds, err := when.Holds(rules.CorrelationPair{Protocol: e.Protocol, Around: [2]*rules.CorrelationAround{
				when.Around(0, w, e.Dependent, related.Since, cache), when.Around(1, w, e.Upstream, related.Since, cache)}})
			return err == nil && holds
		}
	}
	return out
}

// unread is the rules as an alarm opens: the lists are not read then, so each is
// empty (the sweep reads them for a whole round at once).
func unread(all []correlate.Rule, whens map[string]*rules.CorrelationWhen) []correlate.Rule {
	out := slices.Clone(all)
	for i, r := range out {
		when := whens[r.ID]
		if when == nil {
			continue
		}
		out[i].When = func(_, _ correlate.Alarm, e correlate.Edge) bool {
			empty := &rules.CorrelationAround{}
			holds, err := when.Holds(rules.CorrelationPair{Protocol: e.Protocol, Around: [2]*rules.CorrelationAround{empty, empty}})
			return err == nil && holds
		}
	}
	return out
}

// play opens the scene's alarms in the order given, one round each, checking
// again after each as the sweep does, with the readings of what still answers
// either fresh from the start or only at the end.
func (s scene) play(all []correlate.Rule, whens map[string]*rules.CorrelationWhen, order []correlate.Alarm, early bool) map[string]string {
	o := &opener{edges: s.edges}
	noticed := map[string]bool{}
	released := map[string]bool{}
	sweep := func(fresh, over bool) {
		var caused []string
		for _, a := range o.alarms {
			if !released[a.ID] {
				caused = append(caused, a.ID)
			}
		}
		again := correlate.Again(correlate.Round{Rules: bound(all, whens, s.world(noticed, fresh, over)), Edges: s.edges, Alarms: o.alarms, Raised: caused})
		for i := range o.alarms {
			if to, ok := again[o.alarms[i].ID]; ok {
				o.alarms[i].Root, o.alarms[i].Cause = to.Root, to.Cause
				released[o.alarms[i].ID] = to.Root == ""
			}
		}
	}
	for _, a := range order {
		if a.Key == correlate.ReachableKey {
			noticed[a.Component] = true
		}
		o.rules = unread(all, whens)
		// One released stands alone for good.
		kept := map[int]correlate.Alarm{}
		for i, b := range o.alarms {
			if released[b.ID] {
				kept[i] = b
			}
		}
		o.open(a)
		for i, b := range kept {
			o.alarms[i] = b
		}
		sweep(early, false)
	}
	sweep(true, false)
	sweep(true, true)
	got := map[string]string{}
	for _, a := range o.alarms {
		got[a.Component] = ""
		if a.Root != "" {
			by := slices.IndexFunc(o.alarms, func(b correlate.Alarm) bool { return b.ID == a.Root })
			got[a.Component] = o.alarms[by].Component + " " + strings.TrimPrefix(a.Cause.Rule, "r-")
		}
	}
	return got
}

func orders(in []correlate.Alarm) [][]correlate.Alarm {
	if len(in) <= 1 {
		return [][]correlate.Alarm{in}
	}
	var out [][]correlate.Alarm
	for i, a := range in {
		rest := append(slices.Clone(in[:i]), in[i+1:]...)
		for _, tail := range orders(rest) {
			out = append(out, append([]correlate.Alarm{a}, tail...))
		}
	}
	return out
}

// renamed is the scene with every component's name turned round, so that what is
// sorted by name comes the other way.
func (s scene) renamed() (scene, func(string) string) {
	flip := func(n string) string {
		b := []byte(n)
		for i := range b {
			if b[i] >= 'a' && b[i] <= 'z' {
				b[i] = 'a' + 'z' - b[i]
			}
		}
		return string(b)
	}
	out := scene{want: map[string]string{}}
	for _, e := range s.edges {
		e.Dependent, e.Upstream = flip(e.Dependent), flip(e.Upstream)
		out.edges = append(out.edges, e)
	}
	list := func(in []string) (names []string) {
		for _, n := range in {
			names = append(names, flip(n))
		}
		return names
	}
	out.failed, out.answers, out.battery, out.back = list(s.failed), list(s.answers), list(s.battery), list(s.back)
	for _, a := range s.ports {
		a.Component = flip(a.Component)
		out.ports = append(out.ports, a)
	}
	for c, w := range s.want {
		if root, rule, ok := strings.Cut(w, " "); ok {
			w = flip(root) + " " + rule
		}
		out.want[flip(c)] = w
	}
	return out, flip
}

func TestTheReasonSaysOnlyWhatOtherComponentsShow(t *testing.T) {
	t.Parallel()
	all, whens := shippedWhens(t)
	for name, s := range scenes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			other, _ := s.renamed()
			for _, s := range []scene{s, other} {
				for _, order := range orders(s.alarms()) {
					for _, early := range []bool{false, true} {
						got := s.play(all, whens, order, early)
						if fmt.Sprint(got) != fmt.Sprint(s.want) {
							var ids []string
							for _, a := range order {
								ids = append(ids, a.ID)
							}
							t.Fatalf("opened %v, fresh readings early %t:\n got %v\nwant %v", ids, early, got, s.want)
						}
					}
				}
			}
		})
	}
}

// A component on two connections to the same place is there twice, so two cords
// from one PDU count as two feeds.
func TestAComponentOnTwoCordsIsListedTwice(t *testing.T) {
	a, b := power("display", "pdu"), power("display", "pdu")
	a.Port, b.Port = "1", "2"
	w := &correlate.World{Edges: []correlate.Edge{a, b}}
	if got := w.Next("display", false, correlate.PowerStep); len(got) != 2 {
		t.Errorf("feeds = %v, want the PDU twice", got)
	}
}
