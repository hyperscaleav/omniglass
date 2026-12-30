package correlate

import "slices"

// What an operator's own rules add to the choosing (#4197): a When narrows what a
// rule's fields picked, and a limit holds how many alarms such rules may put under
// one root. The shipped rules use neither.

// maxWays is how many ways to one component a walk keeps apart when they came by
// different Whens, or by a rule of an operator's. Past it the walk leaves the rest: an alarm not found that way
// stands alone, and people are told.
const maxWays = 16

// ask is a step of a walk whose rule (by index) has a When, and the edge it went
// along.
type ask struct {
	rule int
	edge Edge
}

// within reports whether known finds all that v would: it allows as much time,
// asks nothing v does not, and is not held to the limit of an operator's rules
// where v is free of it.
func (v visit) within(known visit) bool {
	return known.limit >= v.limit && (!known.first.own || v.first.own) && !slices.ContainsFunc(known.asks, func(a ask) bool { return !slices.Contains(v.asks, a) })
}

// pair is what a When is asked about.
type pair struct {
	ask
	event, related string
}

// holds reports whether the When of every step holds for the event x and the
// related event a. Each is run once in a round for the same two alarms.
func (g *graph) holds(asks []ask, x, a Alarm) bool {
	for _, k := range asks {
		p := pair{k, x.ID, a.ID}
		fits, known := g.fits[p]
		if !known {
			fits = g.rules[k.rule].When(x, a, k.edge)
			if g.fits == nil {
				g.fits = map[pair]bool{}
			}
			g.fits[p] = fits
		}
		if !fits {
			return false
		}
	}
	return true
}

// groups is how many alarms an operator's rules hold under each root, against the
// most they may. An alarm that stood under a root when the round was read keeps
// its place, so asking a full group again takes nothing out of it.
type groups struct {
	most   int
	under  map[string]int
	stood  map[string]string // alarm to the root it stood under
	counts []string          // the root each alarm is counted under now
	full   map[string]bool   // the roots that turned an alarm away
}

// limitGroups starts the count from where r's alarms stand. With no limit, or no
// rule of an operator's, it costs nothing.
func (g *graph) limitGroups(r Round) {
	if r.MostGrouped <= 0 {
		return
	}
	if !slices.ContainsFunc(g.rules, func(x Rule) bool { return !x.Shipped }) {
		return
	}
	g.groups = groups{most: r.MostGrouped, under: map[string]int{}, stood: map[string]string{}, counts: make([]string, len(g.alarms)), full: map[string]bool{}}
	for root, n := range r.Grouped {
		g.groups.under[root] = n
	}
	for i, a := range g.alarms {
		g.count(i)
		if root := g.groups.counts[i]; root != "" {
			g.groups.stood[a.ID] = root
		}
	}
}

// count counts an alarm where it stands now, once its root is settled. One let go
// to be asked again is counted where it stood until it is.
func (g *graph) count(i int) {
	c := &g.groups
	if c.most == 0 {
		return
	}
	a, root := g.alarms[i], ""
	if a.Root != "" && a.Cause.Own {
		root = a.Root
	}
	if was := c.counts[i]; was != root {
		c.counts[i] = root
		if was != "" {
			c.under[was]--
		}
		if root != "" {
			c.under[root]++
		}
	}
}

// full reports whether x may not go under root by the way first begins: it needs a
// rule of an operator's, and the root has all that such rules may give it. x takes a place of its own when it
// has one there already.
func (g *graph) full(x Alarm, first hop, root string) bool {
	c := &g.groups
	if c.most == 0 || !first.own || c.under[root] < c.most || c.stood[x.ID] == root {
		return false
	}
	if i, in := g.at[x.ID]; in && c.counts[i] == root {
		return false
	}
	c.full[root] = true
	return true
}

// Change is what becomes of r's raised alarms when its rules change to next: each
// alarm the two sets of rules answer differently, whose new answer is not where it
// stands, to that answer. One both answer the same stays where it is, whatever put
// it there, unless leaving it would name a root that is no root. The preview of a
// change and the change itself are both this.
func Change(r Round, next []Rule) map[string]Rooting {
	was := Replay(r)
	r.Rules = next
	now := Replay(r)
	stands := make(map[string]Rooting, len(r.Alarms))
	for _, a := range r.Alarms {
		stands[a.ID] = Rooting{a.Root, a.Cause}
	}
	move := map[string]Rooting{}
	for id, to := range now {
		if to != was[id] && to != stands[id] {
			move[id] = to
		}
	}
	at := func(id string) Rooting {
		if to, ok := move[id]; ok {
			return to
		}
		return stands[id]
	}
	// An alarm must name a root that has none of its own. Where a move breaks that,
	// the alarm that stayed takes its new answer too.
	for again := true; again; {
		again = false
		for _, id := range r.Raised {
			root := at(id).Root
			if root == "" || at(root).Root == "" {
				continue
			}
			for _, x := range []string{id, root} {
				to, asked := now[x]
				if _, moves := move[x]; asked && !moves && to != stands[x] {
					move[x], again = to, true
				}
			}
		}
	}
	return move
}
