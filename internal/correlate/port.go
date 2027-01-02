package correlate

import (
	"cmp"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/hyperscaleav/omniglass/internal/connection"
)

// An alarm about a port and what is plugged into the port (#4166, ADR-4166). A
// dark port explains the component on it, and the component's own outage
// explains the dark port, so each could be the cause of the other. A Downstream
// rule settles it one way: the component explains its port only when something
// else explains the component. Three things keep one answer whichever of the two
// opens first:
//
//   - a component takes the port as its cause only when nothing else is one
//     (offered, portsOf);
//   - an alarm about a port reads the very port it is about, and never a
//     component that has no alarm of its own (plugged);
//   - a round asks the components first, with the ports let go, and the ports
//     after them (afresh).

// portID is a port of a component, for one value when key is set.
type portID struct{ component, key, port string }

// indexPorts indexes what the Downstream rules read. Without one it costs
// nothing.
func (g *graph) indexPorts(edges []Edge) {
	for i, r := range g.rules {
		if r.Downstream {
			g.downstream = append(g.downstream, i)
		}
	}
	if len(g.downstream) == 0 {
		return
	}
	g.onPort, g.portAlarms = map[portID][]Edge{}, map[portID][]int{}
	for _, e := range edges {
		if e.Port != "" {
			id := portID{component: e.Upstream, port: e.Port}
			g.onPort[id] = append(g.onPort[id], e)
		}
	}
	for i, a := range g.alarms {
		if g.aboutPort(a) {
			id := portID{a.Component, a.Key, a.Instance}
			g.portAlarms[id] = append(g.portAlarms[id], i)
		}
	}
}

// aboutPort reports whether a Downstream rule can explain a.
func (g *graph) aboutPort(a Alarm) bool {
	return a.Instance != "" && slices.ContainsFunc(g.downstream, func(i int) bool { return g.rules[i].Event == a.Key && g.rules[i].covers(a) })
}

// plugged is the alarms r offers as the cause of x, an alarm about a port: those
// of the components plugged into that very port, each only when it has a cause
// that is not x. It goes no further than those components, so one that is up
// explains nothing.
func (g *graph) plugged(x Alarm, ri int, tell seen) []offer {
	if x.Instance == "" {
		return nil
	}
	r := g.rules[ri]
	var found []offer
	self := map[string]bool{x.ID: true}
	for _, e := range g.onPort[portID{component: x.Component, port: x.Instance}] {
		if e.Dependent == x.Component || !r.along(e) {
			continue
		}
		if tell != nil {
			tell(MissRelated, "", e.Dependent, e, r.Related)
		}
		first := hop{rule: r.ID, via: e.Dependent, edge: e, related: r.Related, checks: r.Checks, shipped: r.Shipped}
		for _, i := range g.byComp[e.Dependent] {
			a := g.alarms[i]
			if g.hidden[a.ID] {
				continue
			}
			miss := r.misses(a, e)
			if miss == "" {
				switch {
				case a.Root == "" || g.fedOtherwise(a, r):
					miss = MissCaused
				case a.Since.Add(r.TimeLimit).Before(x.Since),
					x.Since.Add(min(NoticeGap, r.TimeLimit)).Before(a.Since), openedFirst(x, a.rootSince()):
					miss = MissTime
				case g.leads(a, self):
					miss = MissLoop
				case r.When != nil && !g.holds([]ask{{ri, e}}, x, a):
					miss = MissWhen
				default:
					found = append(found, offer{alarm: a, first: first})
				}
			}
			if tell != nil {
				tell(miss, a.ID, e.Dependent, e, r.Related)
			}
		}
	}
	return found
}

// powers is the protocols that feed a component, as the connection catalog has
// them: each whose port says whether power flows.
var powers = sync.OnceValue(func() map[string]bool {
	out := map[string]bool{}
	for _, p := range connection.Protocols() {
		out[p.Name] = p.Fact == connection.FactPower
	}
	return out
})

// IsPower reports whether a connection protocol feeds a component.
func IsPower(protocol string) bool { return powers()[protocol] }

// PowerProtocols is powers as a list, for the read that gathers a round: the
// chooser asks whether anything on the way up a component's feeds is out.
func PowerProtocols() []string {
	var out []string
	for name, is := range powers() {
		if is {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// fedOtherwise reports whether a names a feed of its component as its cause
// while another of the component's feeds shows no outage. A dead strip then says
// nothing about why the component is down: the other one still fed it (#4166).
// The outage of the other feed must not have come long after a, when it says
// nothing of it either.
func (g *graph) fedOtherwise(a Alarm, r Rule) bool {
	if !powers()[a.Cause.Protocol] {
		return false
	}
	return slices.ContainsFunc(g.up[a.Component], func(e Edge) bool {
		cause := e.Upstream == a.Cause.Via && e.Protocol == a.Cause.Protocol && e.Port == a.Cause.Port
		return powers()[e.Protocol] && !cause && !g.unpowered(e.Upstream, r, a.Since.Add(NoticeGap))
	})
}

// unpowered reports whether a feed is out by then: it shows an outage, as r's
// related event says one, or it has feeds of its own and every one is out. A
// feed that has lost one of two still gives power. Feeds that lead only to each
// other are not out.
func (g *graph) unpowered(feed string, r Rule, by time.Time) bool {
	feeds := map[string][]string{}
	order := []string{feed}
	for i := 0; i < len(order); i++ {
		c := order[i]
		if _, had := feeds[c]; had {
			continue
		}
		feeds[c] = nil
		for _, e := range g.up[c] {
			if powers()[e.Protocol] {
				feeds[c] = append(feeds[c], e.Upstream)
				order = append(order, e.Upstream)
			}
		}
	}
	out := map[string]bool{}
	for again := true; again; {
		again = false
		// The furthest first: what is out up there settles what is below it.
		for i := len(order) - 1; i >= 0; i-- {
			c := order[i]
			if out[c] {
				continue
			}
			shows := slices.ContainsFunc(g.byComp[c], func(i int) bool {
				a := g.alarms[i]
				return !g.hidden[a.ID] && r.misses(a, Edge{}) == "" && !by.Before(a.Since)
			})
			if shows || len(feeds[c]) > 0 && !slices.ContainsFunc(feeds[c], func(f string) bool { return !out[f] }) {
				out[c], again = true, true
			}
		}
	}
	return out[feed]
}

// portsOf is the open alarms x could itself cause by a Downstream rule: those
// about the ports x's component is plugged into. Nil for none.
func (g *graph) portsOf(x Alarm) map[string]bool {
	var out map[string]bool
	for _, ri := range g.downstream {
		r := g.rules[ri]
		if r.misses(x, Edge{}) != "" {
			continue
		}
		for _, e := range g.up[x.Component] {
			if e.Port == "" || !r.along(e) {
				continue
			}
			for _, i := range g.portAlarms[portID{e.Upstream, r.Event, e.Port}] {
				at := g.alarms[i]
				if id := at.ID; !g.hidden[id] && r.covers(at) && (r.When == nil || g.holds([]ask{{ri, e}}, at, x)) {
					if out == nil {
						out = map[string]bool{}
					}
					out[id] = true
				}
			}
		}
	}
	return out
}

// leads reports whether a, or any alarm on the way up from it, is one of to. It
// follows each alarm's cause as well as its root: a root is the end of a chain,
// and says nothing of what the chain passed.
func (g *graph) leads(a Alarm, to map[string]bool) bool {
	if a.Root == "" {
		return to[a.ID]
	}
	seen := map[string]bool{"": true}
	for todo := []string{a.ID}; len(todo) > 0; todo = todo[1:] {
		id := todo[0]
		if seen[id] {
			continue
		}
		seen[id] = true
		if to[id] {
			return true
		}
		if i, ok := g.at[id]; ok && g.alarms[i].Root != "" {
			todo = append(todo, g.alarms[i].Root, g.alarms[i].Cause.Alarm)
		}
	}
	return false
}

// wiringLoops names the loop each component wired in one is in, by the first of
// its components by name: those each above the other. A component in none is left
// out. The connections do not change in a round, so it is worked out once.
func (g *graph) wiringLoops() map[string]string {
	if g.loops != nil {
		return g.loops
	}
	g.loops = map[string]string{}
	// Tarjan's algorithm: low is the earliest component met that one leads back to.
	met, low, on := map[string]int{}, map[string]int{}, map[string]bool{}
	var path []string
	var visit func(c string)
	visit = func(c string) {
		met[c] = len(met) + 1
		low[c] = met[c]
		path, on[c] = append(path, c), true
		for _, e := range g.up[c] {
			if met[e.Upstream] == 0 {
				visit(e.Upstream)
				low[c] = min(low[c], low[e.Upstream])
			} else if on[e.Upstream] {
				low[c] = min(low[c], met[e.Upstream])
			}
		}
		if low[c] != met[c] {
			return
		}
		at := slices.Index(path, c)
		loop := path[at:]
		path = path[:at]
		first := slices.Min(loop)
		for _, m := range loop {
			on[m] = false
			if len(loop) > 1 {
				g.loops[m] = first
			}
		}
	}
	for _, c := range slices.Sorted(maps.Keys(g.up)) {
		if met[c] == 0 {
			visit(c)
		}
	}
	return g.loops
}

// afresh asks alarms, and the ports among them, for their roots from nothing:
// each is let go first, so what it was given before says nothing and the answer
// is the one the wiring gives, in whatever order the alarms opened. The components
// are asked until none moves, then the ports, until neither does. Where two could
// each explain the other, the first asked goes under the second. The order is by
// what each alarm is about, which says nothing of when it opened. Only components
// wired in a loop, each above the other, are asked newest first: the outage that
// came first stays the root.
//
// With keep, an alarm nothing explains now whose cause has closed keeps the root
// it was under while that is open: its end decides what becomes of it.
func (g *graph) afresh(components, ports []int, keep bool) {
	was := map[int]Alarm{}
	loop := g.wiringLoops()
	for _, list := range [][]int{components, ports} {
		slices.SortFunc(list, func(i, j int) int {
			a, b := g.alarms[i], g.alarms[j]
			la, lb := cmp.Or(loop[a.Component], a.Component), cmp.Or(loop[b.Component], b.Component)
			newest := 0
			if la == lb && loop[a.Component] != "" && !g.aboutPort(a) {
				newest = b.Since.Compare(a.Since)
			}
			return cmp.Or(cmp.Compare(la, lb), newest, cmp.Compare(a.Component, b.Component), cmp.Compare(a.Key, b.Key), cmp.Compare(a.Instance, b.Instance),
				cmp.Compare(a.EventRule, b.EventRule), cmp.Compare(a.ID, b.ID))
		})
		for _, i := range list {
			was[i] = g.alarms[i]
			g.alarms[i].name(named{})
		}
	}
	// Components wired in a ring can make each answer undo the one before. A
	// port that keeps moving stands alone, and people are told.
	const enough = 8
	moves := map[int]int{}
	ask := func(list []int) bool {
		moved := false
		for _, i := range list {
			b := &g.alarms[i]
			if moves[i] > enough {
				continue
			}
			root, ok := g.root(*b)
			if old := was[i]; !ok && keep && old.Root != "" && !g.moved(old.Root) {
				if _, open := g.at[old.Cause.Alarm]; !open {
					root = named{old.Root, old.NamedSince, old.Cause}
				}
			}
			if root.id == b.Named && root.cause == b.Cause {
				continue
			}
			moved = true
			b.name(root)
			if g.aboutPort(*b) {
				if moves[i]++; moves[i] > enough {
					b.name(named{})
				}
			}
		}
		return moved
	}
	for again := true; again; again = ask(ports) {
		for range 64 {
			if !ask(components) {
				break
			}
		}
	}
}
