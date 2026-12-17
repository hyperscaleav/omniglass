// Package correlate is the one root chooser (#2895, ADR-2895, #3632): given
// what explains an alarm, it names the root alarm the alarm is a consequence
// of. Pure: storage reads the inputs once a round and records the answer.
//
// The precedence, stated once (Choose): a relationship root first (today the
// dependency edges, walked up from the alarm's component), then rule-to-rule
// explains. Among the alarms a step offers, the earliest opened is the root
// (then the smaller id), and its own root is passed on, so a chain names one
// root. A component's alarm is rooted by its relationships only; a system's
// alarm by its failing members' roots, then explains (ChooseSystem, #3656).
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
// and that root is open, "" when it is a root. Named is the root it names
// as stored, open or not ("" for none; Root when unset), and NamedOn that
// root's component: adoption reads them. NamedOn is required whenever Named
// is set and that root is not among the round's alarms (storage reads it with
// the root it names), since a root a chain passes on keeps its component.
type Alarm struct {
	ID        string
	Component string
	Instance  string
	Since     time.Time
	Outage    bool
	Root      string
	Named     string
	NamedOn   string
}

// rootID is the root an explaining alarm passes on: its own root when it is
// consequential, else itself.
func (a Alarm) rootID() string {
	if a.Root != "" {
		return a.Root
	}
	return a.ID
}

// rootOn is the component of the root a passes on: its own root's, carried
// with it (a root on a component the round did not read), else its own.
func (a Alarm) rootOn() string {
	if a.Root != "" {
		return a.NamedOn
	}
	return a.Component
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
	a, ok := choose(relationship, explaining)
	return a.rootID(), ok
}

// choose is the alarm Choose takes its root from.
func choose(relationship, explaining []Alarm) (Alarm, bool) {
	for _, found := range [][]Alarm{relationship, explaining} {
		if len(found) > 0 {
			return earliest(found), true
		}
	}
	return Alarm{}, false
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
	id, _, ok := newGraph(edges, alarms).root(component)
	return id, ok
}

// graph indexes a round's edges and alarms once, so each component's root
// is a walk, not a rebuild. An alarm hidden is not open yet: a round's
// raises are judged in the order they were raised.
type graph struct {
	up, down map[string][]Edge
	alarms   []Alarm
	at       map[string]int   // index into alarms, by id
	byComp   map[string][]int // indexes into alarms
	hidden   map[string]bool
}

func newGraph(edges []Edge, alarms []Alarm) *graph {
	g := &graph{up: map[string][]Edge{}, down: map[string][]Edge{}, alarms: alarms, at: map[string]int{},
		byComp: map[string][]int{}, hidden: map[string]bool{}}
	for _, e := range edges {
		g.up[e.Dependent] = append(g.up[e.Dependent], e)
		g.down[e.Upstream] = append(g.down[e.Upstream], e)
	}
	for i, a := range alarms {
		g.at[a.ID] = i
		g.byComp[a.Component] = append(g.byComp[a.Component], i)
	}
	return g
}

// root is component's root and that root's component, carried from the
// alarm that offered it (never looked up: the root may be outside the round).
func (g *graph) root(component string) (id, on string, ok bool) {
	a, ok := choose(g.offered(component), nil)
	if !ok {
		return "", "", false
	}
	return a.rootID(), a.rootOn(), true
}

// offered is the alarms component's relationships offer as its root. The
// walk goes up the edges a level at a time from component, over every kind,
// each upstream visited once (a cycle terminates); the first level holding an
// explaining alarm is the one offered. Nothing on component itself ever roots
// it: an upstream reached back through a cycle is skipped, and so is an alarm
// whose chain of roots, followed to its end, passes an alarm of component's
// own (a cycle across kinds would otherwise root two alarms at each other).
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
					if a := g.alarms[i]; !g.hidden[a.ID] && explains(a, e) && !g.reachesOwn(a, own) {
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

// reachesOwn reports whether a, or any alarm its chain of roots passes, is
// one of own.
func (g *graph) reachesOwn(a Alarm, own map[string]bool) bool {
	seen := map[string]bool{}
	for cur := a.ID; cur != "" && !seen[cur]; {
		if own[cur] {
			return true
		}
		seen[cur] = true
		i, ok := g.at[cur]
		if !ok {
			return false
		}
		cur = g.alarms[i].Root
	}
	return false
}

// below is every component under comp, along the edges, at its least depth
// (comp itself at 0), to 64 levels: on port alone at the first level when
// port is named, as a port alarm explains only what hangs off its port.
func (g *graph) below(comp, port string) map[string]int {
	depth := map[string]int{comp: 0}
	level := []string{comp}
	for d := 1; len(level) > 0 && d <= 64; d++ {
		var next []string
		for _, c := range level {
			for _, e := range g.down[c] {
				if d == 1 && port != "" && e.Port != port {
					continue
				}
				if _, seen := depth[e.Dependent]; !seen {
					depth[e.Dependent] = d
					next = append(next, e.Dependent)
				}
			}
		}
		level = next
	}
	return depth
}

// Round is what one evaluation round reads to root its component alarms: the
// dependency edges above every component it judges (and so between each raise
// and what it may adopt), every open alarm on the components those edges
// name, the alarms the round raised in the order it raised them, and, when it
// is Adopting, the open alarms already standing it may adopt (below a raise
// that explains others, with no root or a root at or below that raise).
type Round struct {
	Edges    []Edge
	Alarms   []Alarm
	Raised   []string
	Adopt    []string
	Adopting bool
}

// Decision is a round's roots: each raised alarm's root (absent for none),
// and each adoptable alarm whose root moves, to its new root.
type Decision struct {
	Raised  map[string]string
	Adopted map[string]string
}

// Decide roots a round's alarms as if they opened one after another, in the
// order the round raised them: each raise is rooted from what is open before
// it, and then, when it explains others and the round is Adopting, the open
// alarms below it with no root or a root at or below it are judged again,
// nearest first (then by id), each component's root found once. A raise
// earlier in the round counts among them, so roots raised in the same round
// flatten nearest first: a display under a switch under a PDU, all three
// raised at once, names the PDU's alarm whatever the order. An alarm keeps
// its root unless the judging names another. Each raise is judged once, with
// its adoption, so the work is bounded by the round, with no repeated passes.
func Decide(r Round) Decision {
	alarms := slices.Clone(r.Alarms)
	g := newGraph(r.Edges, alarms)
	judged := make(map[string]bool, len(r.Raised))
	for _, id := range r.Raised {
		judged[id] = true
	}
	for i := range alarms {
		a := &alarms[i]
		if judged[a.ID] {
			// A raise is judged afresh: the root it names today is not kept.
			a.Named, a.NamedOn = "", ""
			continue
		}
		if a.Named == "" {
			a.Named = a.Root
		}
		if a.NamedOn == "" && a.Named != "" {
			if j, ok := g.at[a.Named]; ok {
				a.NamedOn = alarms[j].Component
			}
		}
	}
	initial := map[string]string{}
	for _, a := range alarms {
		initial[a.ID] = a.Named
	}
	var order []string
	raised := map[string]bool{}
	for _, id := range r.Raised {
		if _, ok := g.at[id]; ok && !raised[id] {
			raised[id] = true
			order = append(order, id)
			g.hidden[id] = true
		}
	}
	adoptable := map[string]bool{}
	for _, id := range r.Adopt {
		adoptable[id] = true
	}
	set := func(a *Alarm, root, on string) {
		a.Root, a.Named, a.NamedOn = root, root, on
	}
	for _, id := range order {
		delete(g.hidden, id)
		x := &alarms[g.at[id]]
		if root, on, ok := g.root(x.Component); ok && x.Named == "" {
			set(x, root, on)
		}
		if !r.Adopting || (!x.Outage && x.Instance == "") {
			continue
		}
		depth := g.below(x.Component, x.Instance)
		var cands []int
		for i, b := range alarms {
			d, under := depth[b.Component]
			_, rootUnder := depth[b.NamedOn]
			if !under || d == 0 || b.ID == id || g.hidden[b.ID] || !(raised[b.ID] || adoptable[b.ID]) ||
				(b.Named != "" && !rootUnder) {
				continue
			}
			cands = append(cands, i)
		}
		slices.SortFunc(cands, func(i, j int) int {
			if c := depth[alarms[i].Component] - depth[alarms[j].Component]; c != 0 {
				return c
			}
			return strings.Compare(alarms[i].ID, alarms[j].ID)
		})
		type found struct{ id, on string }
		roots := map[string]found{}
		for _, i := range cands {
			b := &alarms[i]
			r, ok := roots[b.Component]
			if !ok {
				r.id, r.on, _ = g.root(b.Component)
				roots[b.Component] = r
			}
			if r.id == "" || r.id == b.Named || r.id == b.ID {
				continue
			}
			set(b, r.id, r.on)
		}
	}
	d := Decision{Raised: map[string]string{}, Adopted: map[string]string{}}
	for _, a := range alarms {
		switch {
		case raised[a.ID] && a.Named != "":
			d.Raised[a.ID] = a.Named
		case !raised[a.ID] && a.Named != initial[a.ID]:
			d.Adopted[a.ID] = a.Named
		}
	}
	return d
}

// Recheck asks again what roots each of r's raised alarms that names an open
// root, after a relationship was removed or changed. Nothing is hidden: every
// alarm in the round is open and counts. It returns each alarm whose root
// moved, to its new root, "" for none. One alarm's move can change the answer
// for an alarm below it, so it goes over them until nothing moves, to 64
// times, the depth a walk goes to.
func Recheck(r Round) map[string]string {
	alarms := slices.Clone(r.Alarms)
	g := newGraph(r.Edges, alarms)
	moved := map[string]string{}
	for range 64 {
		changed := false
		for _, id := range r.Raised {
			i, ok := g.at[id]
			if !ok || alarms[i].Root == "" {
				continue
			}
			x := &alarms[i]
			root, on, _ := g.root(x.Component)
			if root == x.Root {
				continue
			}
			x.Root, x.Named, x.NamedOn = root, root, on
			moved[id] = root
			changed = true
		}
		if !changed {
			break
		}
	}
	return moved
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
