// Package correlate is the one root chooser (#2895, ADR-2895, #3632): given
// what explains an alarm, it names the root alarm the alarm is caused
// by. Pure: storage reads the inputs once a round and records the answer.
//
// One component's alarm causes another's only where Causes (causes.go) says
// it can (ADR-3737). Being nearby, or open at the same time, is not enough.
//
// The precedence, stated once (Choose): a relationship root first (walked
// up from the alarm's component along the defined causes), then rule-to-rule explains. Among the alarms a step offers, the earliest opened is the root
// (then the smaller id), and its own root is passed on, so a chain names one
// root. A component's alarm is rooted by its relationships only; a system's
// alarm by its failing members' roots, then explains (ChooseSystem, #3656).
package correlate

import (
	"slices"
	"strings"
	"time"
)

// Edge is one live relationship as a walk takes it: Downstream relies on
// Upstream, of any type a cause travels along (power, connection, host,
// signal). UpstreamInstance is what on the upstream it is on (a connection's
// port, a power relationship's outlet), "" for nothing. An instance of one
// type is never another's: port 3 is not outlet 3.
type Edge struct {
	Downstream, Upstream, Type, UpstreamInstance string
}

// Alarm is an open alarm: one that may explain others, or one that looks for
// its root. Key is the value its rule reads, "" for an alarm raised by hand or
// by a rule on any value no cause names: such an alarm causes nothing and
// nothing causes it. Outage is whether its severity takes its component out;
// Instance is the port a switch port's alarm is about.
// Root is the alarm's own root while it is caused (and not promoted)
// and that root is open, "" when it is a root. Named is the root it names
// as stored, open or not ("" for none; Root when unset), NamedOn that root's
// component and NamedSince when it opened: adoption reads them. NamedOn and
// NamedSince are required whenever Named is set and that root is not among the
// round's alarms (storage reads them with the root it names), since a root a
// chain passes on keeps its component and its time.
type Alarm struct {
	ID         string
	Component  string
	Key        string
	Instance   string
	Since      time.Time
	Outage     bool
	Root       string
	Named      string
	NamedOn    string
	NamedSince time.Time
}

// rootID is the root an explaining alarm passes on: its own root when it is
// caused, else itself.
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

// rootSince is when the root a passes on opened.
func (a Alarm) rootSince() time.Time {
	if a.Root != "" {
		return a.NamedSince
	}
	return a.Since
}

// explains reports whether a, open on e's upstream, is cause c at work along
// e: its rule reads the value c names, and e is of a type c travels along. A
// cause about one port or outlet holds on the relationships on it alone,
// whatever the alarm's level (a port alarm at an outage level says nothing of
// another port); any other holds on every such edge, when the alarm takes the upstream out.
func explains(a Alarm, c Cause, e Edge) bool {
	if a.Component != e.Upstream || a.Key != c.Key || !slices.Contains(c.Along, e.Type) {
		return false
	}
	if c.OnInstance {
		return a.Instance != "" && a.Instance == e.UpstreamInstance
	}
	return a.Outage
}

// openedFirst reports whether x opened too long before since to be caused by
// what opened then: more than NoticeGap earlier. It is asked of the root x
// would name, not of the alarm that offers it, so one thing always holds: no
// alarm is shown under one that opened more than NoticeGap after it. In a
// chain where each step is noticed a few minutes before the one above it, the
// first can fall outside the gap. It then stands alone and people are told,
// which is the safe way to be wrong.
func openedFirst(x Alarm, since time.Time) bool {
	return x.Since.Add(NoticeGap).Before(since)
}

// Choose is the root an alarm is caused by, and whether it has one,
// by the one precedence: the alarms its relationships offer (the nearest
// level of explaining alarms up its relationships), then the open alarms of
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

// Root names the root alarm x is caused by, and whether there is one: Choose
// over the alarms its component's relationships offer.
func Root(x Alarm, edges []Edge, alarms []Alarm) (string, bool) {
	r, ok := newGraph(edges, alarms).root(x)
	return r.id, ok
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
		g.up[e.Downstream] = append(g.up[e.Downstream], e)
		g.down[e.Upstream] = append(g.down[e.Upstream], e)
	}
	for i, a := range alarms {
		g.at[a.ID] = i
		g.byComp[a.Component] = append(g.byComp[a.Component], i)
	}
	return g
}

// named is a root as an alarm names it: its id, its component and when it
// opened, the zero value for none.
type named struct {
	id, on string
	since  time.Time
}

// root is x's root, carried from the alarm that offered it (never looked up:
// the root may be outside the round).
func (g *graph) root(x Alarm) (named, bool) {
	a, ok := choose(g.offered(x), nil)
	if !ok {
		return named{}, false
	}
	return named{a.rootID(), a.rootOn(), a.rootSince()}, true
}

// state is a component as a walk along the causes passes it: what it would
// show there, as the value a rule reads. A display fed by a decoder behind a
// switch is walked as no signal on the display, not answering on the decoder,
// not answering on the switch.
type state struct{ component, key string }

// offered is the alarms x's component's relationships offer as its root. The
// walk goes up a level at a time from x, each step a defined cause (Causes):
// along a type the cause travels, from what it causes to what it reads, each
// state visited once (a cycle terminates). The first level holding an
// explaining alarm is the one offered. A component in between needs no alarm
// of its own: its upstream's outage explains what is below both. An alarm
// whose root opened too long after x is not offered (openedFirst), and the
// walk goes on past it. Nothing on x's own component ever roots it: an
// upstream reached back through a cycle is skipped, and so is an alarm
// whose chain of roots, followed to its end, passes an alarm of the
// component's own (a cycle across types would otherwise root two alarms at
// each other).
func (g *graph) offered(x Alarm) []Alarm {
	own := map[string]bool{}
	for _, i := range g.byComp[x.Component] {
		own[g.alarms[i].ID] = true
	}
	start := state{x.Component, x.Key}
	visited := map[state]bool{start: true}
	level := []state{start}
	for len(level) > 0 {
		var found []Alarm
		var next []state
		for _, s := range level {
			for _, c := range Causes {
				if c.Causes != s.key {
					continue
				}
				for _, e := range g.up[s.component] {
					if e.Upstream == x.Component || !slices.Contains(c.Along, e.Type) {
						continue
					}
					for _, i := range g.byComp[e.Upstream] {
						if a := g.alarms[i]; !g.hidden[a.ID] && explains(a, c, e) && !openedFirst(x, a.rootSince()) && !g.reachesOwn(a, own) {
							found = append(found, a)
						}
					}
					if up := (state{e.Upstream, c.Key}); !visited[up] {
						visited[up] = true
						next = append(next, up)
					}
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

// below is every state x can cause, at its least depth (x's own at 0), to 64
// levels, and the components it passes: along the defined causes, its first
// step along x's port or outlet alone when x is about one, and no step at all when x
// causes nothing (its level does not take its component out).
func (g *graph) below(x Alarm) (map[state]int, map[string]bool) {
	start := state{x.Component, x.Key}
	depth := map[state]int{start: 0}
	passed := map[string]bool{x.Component: true}
	level := []state{start}
	for d := 1; len(level) > 0 && d <= 64; d++ {
		var next []state
		for _, s := range level {
			for _, c := range Causes {
				if c.Key != s.key {
					continue
				}
				for _, e := range g.down[s.component] {
					if d == 1 && !explains(x, c, e) || !slices.Contains(c.Along, e.Type) {
						continue
					}
					if to := (state{e.Downstream, c.Causes}); !visitedAt(depth, to) {
						depth[to] = d
						passed[e.Downstream] = true
						next = append(next, to)
					}
				}
			}
		}
		level = next
	}
	return depth, passed
}

func visitedAt(depth map[state]int, s state) bool {
	_, seen := depth[s]
	return seen
}

// Round is what one evaluation round reads to root its component alarms: the
// relationships above every component it judges (and so between each raise
// and what it may adopt), every open alarm on the components those edges
// name that a defined cause can read or be read by, the alarms the round raised
// in the order it raised them, and, when it is Adopting, the open alarms
// already standing it may adopt (below a raise along the defined causes, with
// no root or a root at or below that raise).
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

// at is the state a shows.
func (a Alarm) at() state { return state{a.Component, a.Key} }

// name points a at its root, the zero value for none.
func (a *Alarm) name(r named) {
	a.Root, a.Named, a.NamedOn, a.NamedSince = r.id, r.id, r.on, r.since
}

// caused reports whether the alarm with this id is in the round and names an
// open root of its own.
func (g *graph) caused(id string) bool {
	i, ok := g.at[id]
	return ok && g.alarms[i].Root != ""
}

// Decide roots a round's alarms as if they opened one after another, in the
// order the round raised them: each raise is rooted from what is open before
// it, and then, when it explains others and the round is Adopting, the open
// alarms it can cause with no root or a root at or below it are judged again,
// nearest first (then by id). A raise earlier in the round counts among them,
// so roots raised in the same round flatten nearest first: a display under a
// switch under a PDU, all three raised at once, names the PDU's alarm whatever
// the order. An alarm keeps its root unless the judging names another, or its
// root has itself moved under one that opened too long after the alarm: it can
// name neither, so it is left with no root ("" in Adopted) and stands alone.
// Each raise is judged once, with its adoption.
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
			a.Named, a.NamedOn, a.NamedSince = "", "", time.Time{}
			continue
		}
		if a.Named == "" {
			a.Named = a.Root
		}
		if a.NamedOn == "" && a.Named != "" {
			if j, ok := g.at[a.Named]; ok {
				a.NamedOn, a.NamedSince = alarms[j].Component, alarms[j].Since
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
	for _, id := range order {
		delete(g.hidden, id)
		x := &alarms[g.at[id]]
		if root, ok := g.root(*x); ok && x.Named == "" {
			x.name(root)
		}
		if !r.Adopting {
			continue
		}
		depth, passed := g.below(*x)
		var cands []int
		for i, b := range alarms {
			if !visitedAt(depth, b.at()) || b.Component == x.Component || g.hidden[b.ID] ||
				!(raised[b.ID] || adoptable[b.ID]) || (b.Named != "" && !passed[b.NamedOn]) {
				continue
			}
			cands = append(cands, i)
		}
		slices.SortFunc(cands, func(i, j int) int {
			if c := depth[alarms[i].at()] - depth[alarms[j].at()]; c != 0 {
				return c
			}
			return strings.Compare(alarms[i].ID, alarms[j].ID)
		})
		// Once over them all, then again over those whose root has itself
		// moved since (a component with two ways up can be nearer than the
		// one that roots it), until none has.
		for pass, again := 0, true; again && pass < 64; pass++ {
			again = false
			for _, i := range cands {
				b := &alarms[i]
				if pass > 0 && !g.caused(b.Root) {
					continue
				}
				root, ok := g.root(*b)
				if !ok && !g.caused(b.Root) || ok && (root.id == b.Named || root.id == b.ID) {
					continue
				}
				b.name(root)
				again = true
			}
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
			root, _ := g.root(*x)
			if root.id == x.Root {
				continue
			}
			x.name(root)
			moved[id] = root.id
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
// itself an unpromoted alarm caused by an open root moves up to that root, and
// on until the chain ends, so every caused alarm names one root (a mid rule
// rooted after its own caused alarms were rooted under it leaves them two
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
