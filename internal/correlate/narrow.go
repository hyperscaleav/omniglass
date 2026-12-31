package correlate

import "slices"

// What an operator's own rules add to the choosing (#4197): a When narrows what a
// rule's fields picked. No shipped rule has one.

// maxWays is how many ways to one component a walk keeps apart when they came by
// different Whens. Past it the walk leaves the rest: an alarm not found that way
// stands alone, and people are told.
const maxWays = 16

// ask is a step of a walk whose rule (by index) has a When, and the edge it went
// along.
type ask struct {
	rule int
	edge Edge
}

// within reports whether known finds all that v would: it allows as much time and
// asks nothing v does not.
func (v visit) within(known visit) bool {
	return known.limit >= v.limit && !slices.ContainsFunc(known.asks, func(a ask) bool { return !slices.Contains(v.asks, a) })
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
