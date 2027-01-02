package correlate

import (
	"cmp"
	"slices"
	"time"
)

// What other components show (#4578, ADR-4578). A component that stops
// answering says nothing of why: a PDU that lost its power and one that lost its
// network look the same. What is connected to it can tell. A when reads those
// components as lists, made from a World: how they are connected and what was
// read of each.

// Reading is what a component's endpoint-reachable values say now: Down that it
// does not answer, Up that it does, neither when nothing was read. Changed is
// when it came to say so, and Read when it was last checked.
type Reading struct {
	Down, Up      bool
	Changed, Read time.Time
}

// FoldReadings is a component's reading from those of its instances: it answers
// while any does, and does not when none does.
func FoldReadings(in []Reading) Reading {
	var up, down Reading
	for _, r := range in {
		switch {
		case r.Up:
			if !up.Up || r.Changed.Before(up.Changed) {
				up.Up, up.Changed = true, r.Changed
			}
			up.Read = later(up.Read, r.Read)
		case r.Down:
			down.Down, down.Read, down.Changed = true, later(down.Read, r.Read), later(down.Changed, r.Changed)
		default:
			return Reading{}
		}
	}
	if up.Up {
		return up
	}
	return down
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// World is what the lists are made from: the connections around the components a
// round asks about, what was read of each at the other end, and the keys each of
// those reports. Edges holds one row for each connection and protocol.
type World struct {
	Edges    []Edge
	Has      map[string]map[string]bool
	Readings map[string]Reading

	next map[nextKey][]string
}

type nextKey struct {
	component  string
	downstream bool
	protocol   string
}

// NetworkProtocol is the connection protocol a network link carries.
const NetworkProtocol = "network"

// PowerStep names the protocols that carry power together, as a when does.
const PowerStep = "power"

// Next is the component at the other end of each connection of component that
// carries protocol: those that depend on it when downstream, those it depends on
// when not. A component on two connections is there twice.
func (w *World) Next(component string, downstream bool, protocol string) []string {
	if w.next == nil {
		w.next = map[nextKey][]string{}
		add := func(e Edge, protocol string) {
			down := nextKey{e.Upstream, true, protocol}
			up := nextKey{e.Dependent, false, protocol}
			w.next[down] = append(w.next[down], e.Dependent)
			w.next[up] = append(w.next[up], e.Upstream)
		}
		for _, e := range w.Edges {
			add(e, e.Protocol)
			if IsPower(e.Protocol) {
				add(e, PowerStep)
			}
		}
		for _, names := range w.next {
			slices.Sort(names)
		}
	}
	return w.next[nextKey{component, downstream, protocol}]
}

// State is what component shows of an outage that began at since. Down: its last
// reading, taken since, says it does not answer. Answers: it has answered all
// along and was checked since. Neither means nobody knows, and nothing is proven
// by it. One that stopped and came back since says nothing: power that returns
// brings every component back.
func (w *World) State(component string, since time.Time) (down, answers bool) {
	r := w.Readings[component]
	checked := r.Read.After(since)
	return checked && r.Down, checked && r.Up && !r.Changed.After(since)
}

// Reports is the keys component reports a value of, of those that were asked.
func (w *World) Reports(component string) map[string]bool { return w.Has[component] }

// Again asks r's raised alarms by what is known now: what a rule reads of other
// components is not read as an alarm opens, and changes as they are read. It
// returns each alarm that moves, to where it stands now. One with no root that a
// rule fits now goes under it. One with a root takes another rule only where that
// rule is the better of the two (sharper), so a reason only gets sharper. One
// with a root that no rule fits any more is left with none: what was shown since
// says its root is not why it failed.
//
// Alarms are decided in the order they opened, as Decide does: on the first
// pass a later one with no root, and none under it, is not open yet, so in a
// loop the older outage stays the root.
func Again(r Round) map[string]Rooting {
	alarms := slices.Clone(r.Alarms)
	g := newGraph(r.Rules, r.Edges, alarms)
	g.settle(nil)
	worth := worthOf(g.rules)
	out := map[string]Rooting{}
	var order []int
	for _, id := range r.Raised {
		if i, ok := g.at[id]; ok {
			order = append(order, i)
		}
	}
	slices.SortFunc(order, func(i, j int) int {
		return cmp.Or(alarms[i].Since.Compare(alarms[j].Since), cmp.Compare(alarms[i].ID, alarms[j].ID))
	})
	rootOf := map[string]bool{}
	for _, a := range alarms {
		rootOf[a.Root] = true
	}
	for _, i := range order {
		if a := alarms[i]; a.Root == "" && !rootOf[a.ID] {
			g.hidden[a.ID] = true
		}
	}
	hid := len(g.hidden) > 0
	// One that takes a root may be the root another took before it: ask those
	// again until nothing moves, to as many times as a walk goes deep. Where
	// any was hidden there is a second pass with all of them open.
	for again, pass := true, 0; again && pass < 64; pass++ {
		again = pass == 0 && hid
		for _, i := range order {
			id := alarms[i].ID
			delete(g.hidden, id)
			x := alarms[i]
			to, found := g.root(x)
			var next Rooting
			switch {
			case !found && x.Root == "":
				continue
			case !found && r.Unasked != nil && r.Unasked(id):
				continue
			case !found:
			case to.id == x.Root && !worth.sharper(to.cause.Rule, x.Cause.Rule):
				continue
			default:
				next = Rooting{to.id, to.cause}
			}
			alarms[i].Root, alarms[i].Named, alarms[i].NamedSince, alarms[i].Cause = next.Root, next.Root, to.since, next.Cause
			out[id], again = next, true
		}
	}
	return out
}

// ruleWorth is what decides which of two rules' reasons says more: how much its
// when reads, and then whether a person wrote it.
type ruleWorth map[string]struct {
	checks int
	own    bool
}

func worthOf(rules []Rule) ruleWorth {
	out := ruleWorth{}
	for _, r := range rules {
		w := out[r.ID]
		w.checks, w.own = max(w.checks, r.Checks), !r.Shipped
		out[r.ID] = w
	}
	return out
}

// sharper reports whether the reason rule a gives says more than rule b's.
func (w ruleWorth) sharper(a, b string) bool {
	x, y := w[a], w[b]
	return x.checks > y.checks || x.checks == y.checks && x.own && !y.own
}
