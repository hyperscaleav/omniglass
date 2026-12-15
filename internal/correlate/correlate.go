// Package correlate is the one root chooser (#2895, ADR-2895, #3632): given
// what explains an alarm, it names the root alarm the alarm is a consequence
// of. Pure: storage reads the inputs once a round and records the answer.
//
// The precedence, stated once (Choose): a relationship root first (today the
// dependency edges, walked up from the alarm's component), then rule-to-rule
// explains. Among the alarms a step offers, the earliest opened is the root
// (then the smaller id), and its own root is passed on, so a chain names one
// root. A component's alarm is rooted by its relationships only; a system's
// alarm by explains only.
package correlate

import (
	"slices"
	"strings"
	"time"
)

// Edge is one dependency edge: Dependent depends on Upstream, of any kind
// (power, host, path, signal). Port is a path edge's port on the upstream,
// "" for none.
type Edge struct {
	Dependent, Upstream, Kind, Port string
}

// Alarm is an open alarm that may explain others. Outage is whether its
// severity takes its component out (an outage explains everything downstream
// of the component); Instance is what it is about within its component, so an
// alarm on a switch's port explains the component plugged into that port.
// Root is the alarm's own root while it is consequential (and not promoted)
// and that root is open, "" when it is a root.
type Alarm struct {
	ID        string
	Component string
	Instance  string
	Since     time.Time
	Outage    bool
	Root      string
}

// rootID is the root an explaining alarm passes on: its own root when it is
// consequential, else itself.
func (a Alarm) rootID() string {
	if a.Root != "" {
		return a.Root
	}
	return a.ID
}

// explains reports whether a, open on e's upstream, explains e's dependent:
// an alarm about a port explains the edge on that port alone, whatever its
// level (a port alarm at an outage level says nothing of another port);
// any other alarm explains every edge when it takes the upstream out.
func explains(a Alarm, e Edge) bool {
	if a.Component != e.Upstream {
		return false
	}
	if a.Instance != "" {
		return e.Port != "" && a.Instance == e.Port
	}
	return a.Outage
}

// Choose is the root an alarm is a consequence of, and whether it has one,
// by the one precedence: the alarms its relationships offer (the nearest
// level of explaining alarms up its dependencies), then the open alarms of
// the rules that explain its rule. The first step offering any decides: its
// earliest alarm by Since (then the smaller id) wins, and that alarm's own
// root is passed on.
func Choose(relationship, explaining []Alarm) (string, bool) {
	for _, found := range [][]Alarm{relationship, explaining} {
		if len(found) > 0 {
			return earliest(found).rootID(), true
		}
	}
	return "", false
}

func earliest(found []Alarm) Alarm {
	return slices.MinFunc(found, func(a, b Alarm) int {
		if c := a.Since.Compare(b.Since); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
}

// Root names the root alarm a component's alarms are consequences of, and
// whether there is one: Choose over the alarms its relationships offer.
func Root(component string, edges []Edge, alarms []Alarm) (string, bool) {
	return newGraph(edges, alarms).root(component)
}

// graph indexes a round's edges and alarms once, so each component's root
// is a walk, not a rebuild.
type graph struct {
	up     map[string][]Edge
	alarms []Alarm
	byComp map[string][]int // indexes into alarms
}

func newGraph(edges []Edge, alarms []Alarm) *graph {
	g := &graph{up: map[string][]Edge{}, alarms: alarms, byComp: map[string][]int{}}
	for _, e := range edges {
		g.up[e.Dependent] = append(g.up[e.Dependent], e)
	}
	for i, a := range alarms {
		g.byComp[a.Component] = append(g.byComp[a.Component], i)
	}
	return g
}

func (g *graph) root(component string) (string, bool) {
	return Choose(g.offered(component), nil)
}

// offered is the alarms component's relationships offer as its root. The
// walk goes up the edges a level at a time from component, over every kind,
// each upstream visited once (a cycle terminates); the first level holding an
// explaining alarm is the one offered. Nothing on component itself ever roots
// it: an upstream reached back through a cycle is skipped, and so is an alarm
// whose root is an alarm of component's own.
func (g *graph) offered(component string) []Alarm {
	own := map[string]bool{}
	for _, i := range g.byComp[component] {
		own[g.alarms[i].ID] = true
	}
	visited := map[string]bool{component: true}
	level := []string{component}
	for len(level) > 0 {
		var found []Alarm
		var next []string
		for _, c := range level {
			for _, e := range g.up[c] {
				if e.Upstream == component {
					continue
				}
				for _, i := range g.byComp[e.Upstream] {
					if a := g.alarms[i]; explains(a, e) && !own[a.rootID()] {
						found = append(found, a)
					}
				}
				if !visited[e.Upstream] {
					visited[e.Upstream] = true
					next = append(next, e.Upstream)
				}
			}
		}
		if len(found) > 0 {
			return found
		}
		level = next
	}
	return nil
}

// Round is what one evaluation round reads to root its component alarms: the
// dependency edges above every component it judges, every open alarm on the
// components those edges name, the alarms the round raised, and the open
// alarms it may adopt (below an alarm it raised that explains others, with no
// root or a root below that alarm).
type Round struct {
	Edges  []Edge
	Alarms []Alarm
	Raised []string
	Adopt  []string
}

// Decision is a round's roots: each raised alarm's root (absent for none),
// and each adoptable alarm whose root moves, to its new root.
type Decision struct {
	Raised  map[string]string
	Adopted map[string]string
}

// Decide roots a round's alarms together. Every alarm the round judges (its
// raised alarms and the ones it may adopt) reads the others as they now
// stand, so roots raised in the same round flatten nearest first: a display
// under a switch under a PDU, all three raised at once, names the PDU's
// alarm, as it would had they opened one after another. The judging repeats
// until no root moves, at most once more than there are alarms judged, so a
// cycle terminates. An adoptable alarm nothing now roots keeps the root it
// had.
func Decide(r Round) Decision {
	alarms := slices.Clone(r.Alarms)
	at := make(map[string]int, len(alarms))
	for i, a := range alarms {
		at[a.ID] = i
	}
	raised := map[string]bool{}
	var judged []string
	for _, id := range r.Raised {
		if _, ok := at[id]; ok && !raised[id] {
			raised[id] = true
			judged = append(judged, id)
		}
	}
	kept := map[string]string{}
	for _, id := range r.Adopt {
		if _, seen := kept[id]; seen || raised[id] {
			continue
		}
		if i, ok := at[id]; ok {
			kept[id] = alarms[i].Root
			judged = append(judged, id)
		}
	}
	slices.Sort(judged)
	g := newGraph(r.Edges, alarms)
	for range len(judged) + 1 {
		moved := false
		roots := map[string]string{}
		for _, id := range judged {
			a := &alarms[at[id]]
			root, ok := roots[a.Component]
			if !ok {
				root, _ = g.root(a.Component)
				roots[a.Component] = root
			}
			if root == "" || root == id {
				root = kept[id] // "" for a raised alarm
			}
			if a.Root != root {
				a.Root, moved = root, true
			}
		}
		if !moved {
			break
		}
	}
	d := Decision{Raised: map[string]string{}, Adopted: map[string]string{}}
	for _, id := range judged {
		root := alarms[at[id]].Root
		switch {
		case raised[id] && root != "":
			d.Raised[id] = root
		case !raised[id] && root != kept[id]:
			d.Adopted[id] = root
		}
	}
	return d
}

// Link is one alarm's place in a chain of roots: the root it names ("" for
// none), whether it is promoted (a root of its own again), and whether it has
// cleared.
type Link struct {
	Root              string
	Promoted, Cleared bool
}

// Lift flattens chains of roots: an open, unpromoted alarm whose root is
// itself an unpromoted consequence of an open root moves up to that root, and
// on until the chain ends, so every consequence names one root (a mid rule
// rooted after its own consequences were rooted under it leaves them two
// levels deep). It returns each alarm of from whose root moves, to its new
// root. A chain never lifts an alarm onto itself, and a cycle terminates.
func Lift(from []string, links map[string]Link) map[string]string {
	out := map[string]string{}
	for _, id := range from {
		l, ok := links[id]
		if !ok || l.Cleared || l.Promoted || l.Root == "" {
			continue
		}
		cur := l.Root
		seen := map[string]bool{id: true, cur: true}
		for {
			r, ok := links[cur]
			if !ok || r.Promoted || r.Root == "" || seen[r.Root] {
				break
			}
			if next, ok := links[r.Root]; !ok || next.Cleared {
				break
			}
			seen[r.Root] = true
			cur = r.Root
		}
		if cur != l.Root {
			out[id] = cur
		}
	}
	return out
}
