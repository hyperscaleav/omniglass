package correlate

import (
	"cmp"
	"slices"
	"time"
)

// What other components show (#4578, ADR-4578). A component that stops
// answering says nothing of why: a PDU that lost its power and one that lost its
// network look the same. What it powers, and what is on its network, can tell.
// A when reads both as lists, made here from what was read of each component.

// Reading is what a component's endpoint-reachable values say now: Down that it
// does not answer, Up that it does, neither when nothing was read. Changed is
// when it came to say so, and Read when it was last checked.
type Reading struct {
	Down, Up      bool
	Changed, Read time.Time
}

// Member is one component of a list, as it stands against an outage that began
// at a given time. Down: its last reading, taken since, says it does not answer.
// Answers: it has answered all along and was checked since. Neither means nobody
// knows, and nothing is proven by it.
type Member struct{ Down, Answers bool }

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

// member reads r against an outage that began at since.
func member(r Reading, since time.Time) Member {
	checked := r.Read.After(since)
	return Member{
		Down: checked && r.Down,
		// One that stopped and came back since says nothing: power that returns
		// brings every component back.
		Answers: checked && r.Up && !r.Changed.After(since),
	}
}

// World is what the lists are made from: the connections around a component, the
// components that run on a battery, and what was read of each.
type World struct {
	Edges    []Edge
	Battery  map[string]bool
	Readings map[string]Reading
}

// NetworkProtocol is the connection protocol a network link carries.
const NetworkProtocol = "network"

// Lists is the two lists a when reads of a component: what it powers, and its
// peers on the network. powers holds each component that runs on its power
// alone, so not one with another feed, or a battery, which keeps running
// without it. peers holds the others that get their network from what this one
// gets its network from. Both are in the components' order and hold no names.
func (w World) Lists(component string, since time.Time) (powers, peers []Member) {
	feeds := map[string]map[string]bool{} // the feeds of each component
	var mine []string
	upstream := map[string]bool{}
	for _, e := range w.Edges {
		if IsPower(e.Protocol) {
			if feeds[e.Dependent] == nil {
				feeds[e.Dependent] = map[string]bool{}
			}
			feeds[e.Dependent][e.Upstream+"\x00"+e.Port] = true
			if e.Upstream == component {
				mine = append(mine, e.Dependent)
			}
		}
		if e.Protocol == NetworkProtocol && e.Dependent == component {
			upstream[e.Upstream] = true
		}
	}
	var others []string
	for _, e := range w.Edges {
		if e.Protocol == NetworkProtocol && upstream[e.Upstream] && e.Dependent != component {
			others = append(others, e.Dependent)
		}
	}
	read := func(names []string, keep func(string) bool) (out []Member) {
		slices.SortFunc(names, cmp.Compare)
		for _, c := range slices.Compact(names) {
			if c != component && keep(c) {
				out = append(out, member(w.Readings[c], since))
			}
		}
		return out
	}
	powers = read(mine, func(c string) bool { return len(feeds[c]) == 1 && !w.Battery[c] })
	return powers, read(others, func(string) bool { return true })
}

// Again asks r's raised alarms by what is known now: what a rule reads of other
// components is not read as an alarm opens, and changes as they are read. It
// returns each alarm that moves, to where it stands now. One with no root that a
// rule fits now goes under it. One with a root takes another rule only where that
// rule is the better of the two (sharper), so a reason only gets sharper. One
// with a root that no rule fits any more is left with none: what was shown since
// says its root is not why it failed.
func Again(r Round) map[string]Rooting {
	alarms := slices.Clone(r.Alarms)
	g := newGraph(r.Rules, r.Edges, alarms)
	g.settle(nil)
	worth := worthOf(g.rules)
	out := map[string]Rooting{}
	// One that takes a root may be the root another took before it: ask those
	// again until nothing moves, to as many times as a walk goes deep.
	for again, pass := true, 0; again && pass < 64; pass++ {
		again = false
		for _, id := range r.Raised {
			i, ok := g.at[id]
			if !ok {
				continue
			}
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
