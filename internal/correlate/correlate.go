// Package correlate is the one root chooser (#2895, ADR-2895, #3632): given
// what explains an alarm, it names the root alarm the alarm is caused
// by. Pure: storage reads the inputs once a round and records the answer.
//
// One component's alarm causes another's only where a correlation rule (Rule,
// ADR-4174) says it can. Being nearby, or open at the same time, is not enough.
// What the rules do not hold is here: walking from one component to the next,
// past one with no alarm of its own, never going in a loop, choosing between
// several causes, and naming one root for a chain.
//
// A component's alarm is rooted by its relationships only (graph.root): the
// nearest alarms the rules offer, and among them pick, whose answer does not
// hang on which was noticed first. A system's alarm is rooted by its failing
// members' roots, then by the rules that explain its rule (ChooseSystem,
// Choose, #3656), the earliest opened first.
package correlate

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

// Edge is one dependency edge: Dependent depends on Upstream for Protocol (a
// connection protocol: network, ac_power, video, host). Port is the port of the
// upstream it comes from, "" for none. Two components one cable joins have an
// edge for each protocol the cable carries. DependentPort is the port it goes
// into on the dependent, "" for none and wherever no rule's When is on to read it.
type Edge struct {
	Dependent, Upstream, Protocol, Port, DependentPort string
}

// Cause is how an alarm was linked to the one that caused it: Alarm is its
// direct cause, Rule the correlation rule (by id) that fits it, and Via,
// Protocol and Port the relationship its component is on: the component at the
// other end, what the relationship carries and the port there. Via is the
// cause's own component, or one with no alarm the walk passed on its way to it.
// Event and Related are the pair of values the rule linked by: the alarm's own,
// and the one the rule looked for at the other end of the first relationship.
// The zero value is an alarm that stands alone.
type Cause struct {
	Alarm, Rule, Via, Protocol, Port string
	Event, Related                   string
}

// Rooting is where an alarm stands: the root it names, "" for none, and its
// cause.
type Rooting struct {
	Root string
	Cause
}

// Alarm is an open alarm: one that may explain others, or one that looks for
// its root. Key is the value its rule reads, "" for an alarm raised by hand or
// by a rule on any value no correlation rule names: such an alarm causes
// nothing and nothing causes it. Since is when its event happened. Effect is
// what its severity does to its component (outage, degraded or none); Instance
// is the port it is about, "" for an alarm about no port, or about one that is
// not known. EventRule is the event rule it opened by, "" for one raised by
// hand: it only tells two alarms about one value apart.
// Root is the alarm's own root while it is caused (and not promoted)
// and that root is open, "" when it is a root. Named is the root it names
// as stored, open or not ("" for none; Root when unset), and NamedSince when
// that root's event happened: it is required whenever Named is set and that
// root is not among the round's alarms, since a root a chain passes on keeps
// its time. Cause is its cause as stored. Version is the version of the rules it
// opened under, which says the rules that apply to it (Rule.covers). Facts is
// what was saved about its component when it opened, for Rule.When to read: the
// chooser never looks inside.
type Alarm struct {
	ID         string
	Component  string
	Key        string
	Instance   string
	Since      time.Time
	Effect     string
	EventRule  string
	Root       string
	Named      string
	NamedSince time.Time
	Cause      Cause
	Version    int64
	Facts      any
}

// rootID is the root an explaining alarm passes on: its own root when it is
// caused, else itself.
func (a Alarm) rootID() string {
	if a.Root != "" {
		return a.Root
	}
	return a.ID
}

// rootSince is when the root a passes on opened.
func (a Alarm) rootSince() time.Time {
	if a.Root != "" {
		return a.NamedSince
	}
	return a.Since
}

// explains reports whether a, open on e's upstream, is the related event of
// rule r along e: its rule reads the value r names, at a level that does what
// r asks, r travels along e's protocol, and, where r says the same port, a is
// about the port e comes from.
func explains(a Alarm, r Rule, e Edge) bool {
	return a.Component == e.Upstream && r.along(e) && r.misses(a, e) == ""
}

// openedFirst reports whether x happened too long before since to be caused by
// what happened then: more than NoticeGap earlier. It is asked of the root x
// would name as well as of the alarm that offers it, so one thing always holds:
// no alarm is shown under one that opened more than NoticeGap after it. In a
// chain where each step is noticed a few minutes before the one above it, the
// first can fall outside the gap. It then stands alone and people are told,
// which is the safe way to be wrong.
func openedFirst(x Alarm, since time.Time) bool {
	return x.Since.Add(NoticeGap).Before(since)
}

// Choose is the root an alarm is caused by, and whether it has one,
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

// Root names the root alarm x is caused by and its cause, and whether there is
// one: over the alarms its component's relationships offer.
func Root(x Alarm, rules []Rule, edges []Edge, alarms []Alarm) (Rooting, bool) {
	r, ok := newGraph(rules, edges, alarms).root(x)
	return Rooting{r.id, r.cause}, ok
}

// graph indexes a round's rules, edges and alarms once, so each component's
// root is a walk, not a rebuild. An alarm hidden is not open yet: a round's
// raises are evaluated in the order they were raised. The rules and the edges are
// put in one order, so a walk gives one answer however they were read.
type graph struct {
	rules    []Rule
	byEvent  map[string][]int // indexes into rules, by the event's value
	up, down map[string][]Edge
	alarms   []Alarm
	at       map[string]int   // index into alarms, by id
	byComp   map[string][]int // indexes into alarms
	hidden   map[string]bool
	// What the Downstream rules read (indexPorts): the rules, the edges that
	// leave each port, and the alarms about it.
	downstream []int
	onPort     map[portID][]Edge
	portAlarms map[portID][]int
	loops      map[string]string // wiringLoops, once asked
	fits       map[pair]bool     // what each When said, so none runs twice
}

func newGraph(rules []Rule, edges []Edge, alarms []Alarm) *graph {
	g := &graph{rules: slices.Clone(rules), byEvent: map[string][]int{}, up: map[string][]Edge{}, down: map[string][]Edge{},
		alarms: alarms, at: map[string]int{}, byComp: map[string][]int{}, hidden: map[string]bool{}}
	// The order pick breaks its last tie by, so that of two ways through a
	// component with no alarm the walk keeps the one pick would: the rule whose
	// when reads more, then a person's own, then by name.
	slices.SortFunc(g.rules, func(a, b Rule) int {
		return cmp.Or(cmp.Compare(b.Checks, a.Checks), compareOwnFirst(a.Shipped, b.Shipped), cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID), cmp.Compare(a.Since, b.Since),
			cmp.Compare(a.Event, b.Event), cmp.Compare(a.Related, b.Related))
	})
	for i, r := range g.rules {
		g.byEvent[r.Event] = append(g.byEvent[r.Event], i)
	}
	for _, e := range edges {
		g.up[e.Dependent] = append(g.up[e.Dependent], e)
		g.down[e.Upstream] = append(g.down[e.Upstream], e)
	}
	for _, es := range g.up {
		slices.SortFunc(es, func(a, b Edge) int {
			return cmp.Or(cmp.Compare(a.Upstream, b.Upstream), cmp.Compare(a.Protocol, b.Protocol), cmp.Compare(a.Port, b.Port), cmp.Compare(a.DependentPort, b.DependentPort))
		})
	}
	for i, a := range alarms {
		g.at[a.ID] = i
		g.byComp[a.Component] = append(g.byComp[a.Component], i)
	}
	g.indexPorts(edges)
	return g
}

// named is a root as an alarm names it: its id, when its event happened, and
// the cause the alarm names it by. The zero value is none.
type named struct {
	id    string
	since time.Time
	cause Cause
}

// root is x's root, carried from the alarm that offered it (never looked up:
// the root may be outside the round).
func (g *graph) root(x Alarm) (named, bool) {
	found := g.offered(x, "", nil)
	if len(found) == 0 {
		return named{}, false
	}
	o := pick(found)
	return named{o.alarm.rootID(), o.alarm.rootSince(), Cause{o.alarm.ID, o.first.rule, o.first.via, o.first.edge.Protocol, o.first.edge.Port, x.Key, o.first.related}}, true
}

// state is a component as a walk along the rules passes it: what it would
// show there, as the value a rule reads. A display fed by a decoder behind a
// switch is walked as no signal on the display, not answering on the decoder,
// not answering on the switch. port is the one it would show it about, "" when
// the walk came by no port.
type state struct{ component, key, port string }

// hop is one step of a walk: the rule (by id), the component it reached, the
// edge it went along and the value it looked for there.
type hop struct {
	rule, via string
	edge      Edge
	related   string
	// What the rule says of itself, for choosing between two that fit.
	checks  int
	shipped bool
}

// offer is an alarm that may be x's cause: the first hop from x on the way to
// it, and whether it is about a port alone.
type offer struct {
	alarm  Alarm
	first  hop
	onPort bool
}

// visit is a state a walk stands on: how it left x, the shortest time limit of
// the rules it came by, which is the one the way to it allows, and the steps on
// the way whose rule has a When. Each of those must hold for whatever alarm the
// walk then finds.
type visit struct {
	state
	first hop
	limit time.Duration
	asks  []ask
}

// seen tells a caller asking why what a walk met on its way: at each edge a
// rule travels, how far the alarms on the other end (via) came, and the value
// the first step looked for. Nil asks nothing.
type seen func(miss Miss, alarm, via string, e Edge, related string)

// offered is the alarms x's component's relationships offer as its cause. The
// walk goes up a level at a time from x, each step a rule: along a protocol the
// rule travels, from its event to its related event, each state stood on once
// (a cycle terminates), or again by a way that allows more time or asks less. The first level
// holding an explaining alarm is the one offered. A component in between needs no alarm of its own: its
// upstream's outage explains what is below both.
//
// An alarm is offered only in time. One that happened longer before x than the
// limit allows is not x's cause, and the walk stops there: what it is about was
// already down, so nothing above it reached x this way. One that opened
// too long after x (openedFirst), or whose root did, is passed over, and the
// walk goes on past it. A step on a port ends there too: a port with no alarm
// says nothing about what is above its component.
//
// Nothing on x's own component ever roots it: an upstream reached back through
// a cycle is skipped, and so is an alarm whose chain of roots, followed to its
// end, passes an alarm of the component's own (a cycle across protocols would
// otherwise root two alarms at each other). An alarm about a port is held to
// itself alone, since each of a switch's ports has something else plugged in.
//
// A cause x could itself cause is the last one taken: an alarm about the port x
// is plugged into, or one such an alarm explains, is offered only when the walk
// finds nothing else, however much nearer it is.
//
// Only the rules that apply to x are walked (Rule.covers), however new or old the
// alarms it meets. An alarm a rule's When turns down is passed over like any other
// that does not fit.
//
// only, when set, is the one rule (by id) the first step may take, for asking
// why, and tell what it met.
func (g *graph) offered(x Alarm, only string, tell seen) []offer {
	if x.Key == "" || len(g.byEvent[x.Key]) == 0 {
		return nil
	}
	own := map[string]bool{}
	for _, i := range g.byComp[x.Component] {
		own[g.alarms[i].ID] = true
	}
	ports := g.portsOf(x)
	var last []offer
	allowed := map[state]time.Duration{{component: x.Component, key: x.Key}: -1}
	var asking map[state][]visit // the visits that came by a When
	level := []visit{{state: state{component: x.Component, key: x.Key}}}
	for depth := 0; len(level) > 0; depth++ {
		var found, backs []offer
		var next []visit
		for _, v := range level {
			var up []int // the rules that look the way the connections go
			for _, ri := range g.byEvent[v.key] {
				r := g.rules[ri]
				if !r.covers(x) || depth == 0 && only != "" && r.ID != only {
					continue
				}
				if r.Downstream {
					if depth == 0 {
						found = append(found, g.plugged(x, ri, tell)...)
					}
					continue
				}
				up = append(up, ri)
			}
			// A connection at a time, not a rule at a time: which one a cause is named
			// by must not hang on whether one rule travels two protocols or two rules do.
			for _, e := range g.up[v.component] {
				if e.Upstream == x.Component {
					continue
				}
				for _, ri := range up {
					r := g.rules[ri]
					if !r.along(e) {
						continue
					}
					limit := r.TimeLimit
					if depth > 0 {
						limit = min(limit, v.limit)
					}
					first := v.first
					if depth == 0 {
						first = hop{rule: r.ID, via: e.Upstream, edge: e, related: r.Related, checks: r.Checks, shipped: r.Shipped}
					}
					asks := v.asks
					if r.When != nil {
						asks = append(slices.Clip(asks), ask{ri, e})
					}
					over := r.SamePort
					if tell != nil {
						tell(MissRelated, "", e.Upstream, e, first.related)
					}
					for _, i := range g.byComp[e.Upstream] {
						a := g.alarms[i]
						if g.hidden[a.ID] {
							continue
						}
						miss := r.misses(a, e)
						if miss == "" {
							switch gap := min(NoticeGap, limit); {
							case a.Since.Add(limit).Before(x.Since):
								miss, over = MissTime, true
							case x.Since.Add(gap).Before(a.Since) || openedFirst(x, a.rootSince()):
								miss = MissTime
							case g.reachesOwn(a, own), depth == 0 && g.feeds(x, a, e):
								miss = MissLoop
							case !g.holds(asks, x, a):
								miss = MissWhen
							case len(ports) > 0 && g.leads(a, ports):
								backs = append(backs, offer{a, first, r.SamePort})
							default:
								found = append(found, offer{a, first, r.SamePort})
							}
						}
						if tell != nil {
							tell(miss, a.ID, e.Upstream, e, first.related)
						}
					}
					at := state{component: e.Upstream, key: r.Related}
					had, stood := allowed[at]
					if over || stood && (had < 0 || had >= limit) {
						continue
					}
					to := visit{at, first, limit, asks}
					if len(asks) == 0 {
						allowed[at] = limit
					} else if known := asking[at]; slices.ContainsFunc(known, to.within) || len(known) >= maxWays {
						continue
					} else {
						if asking == nil {
							asking = map[state][]visit{}
						}
						asking[at] = append(known, to)
					}
					next = append(next, to)
				}
			}
		}
		if len(found) > 0 {
			return found
		}
		if len(last) == 0 {
			last = backs
		}
		level = next
	}
	return last
}

// pick is the one of several alarms at one distance that x is put under. An
// outage that began more than NoticeGap before the others is the one. Among
// those that began together nobody can say which came first, since each is
// noticed when it is next asked, so the time does not decide: a component that
// is out comes before a port, which goes dark whenever what is plugged into it
// does, then the component's own id. So one outage gives one answer whichever of
// its alarms opens first.
func pick(found []offer) offer {
	first := found[0].alarm.Since
	for _, o := range found {
		if o.alarm.Since.Before(first) {
			first = o.alarm.Since
		}
	}
	late := func(o offer) int {
		if first.Add(NoticeGap).Before(o.alarm.Since) {
			return 1
		}
		return 0
	}
	// One under another that is offered too says less of x than that one does.
	under := func(o offer) int {
		if o.alarm.Root != "" && slices.ContainsFunc(found, func(b offer) bool { return b.alarm.ID == o.alarm.Root }) {
			return 1
		}
		return 0
	}
	port := func(o offer) int {
		if o.onPort {
			return 1
		}
		return 0
	}
	return slices.MinFunc(found, func(a, b offer) int {
		return cmp.Or(cmp.Compare(late(a), late(b)), cmp.Compare(port(a), port(b)), cmp.Compare(under(a), under(b)),
			cmp.Compare(a.alarm.Component, b.alarm.Component), cmp.Compare(a.alarm.Key, b.alarm.Key),
			cmp.Compare(a.alarm.Instance, b.alarm.Instance), cmp.Compare(a.alarm.EventRule, b.alarm.EventRule), cmp.Compare(a.alarm.ID, b.alarm.ID),
			cmp.Compare(a.first.edge.Upstream, b.first.edge.Upstream), cmp.Compare(a.first.edge.Protocol, b.first.edge.Protocol),
			cmp.Compare(a.first.edge.Port, b.first.edge.Port), cmp.Compare(a.first.edge.DependentPort, b.first.edge.DependentPort),
			cmp.Compare(b.first.checks, a.first.checks), compareOwnFirst(a.first.shipped, b.first.shipped), cmp.Compare(a.first.rule, b.first.rule), cmp.Compare(a.first.related, b.first.related))
	})
}

// compareOwnFirst orders a person's own rule before a shipped one.
func compareOwnFirst(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

// feeds reports whether x's component is a power feed of a's, by a rule that
// fits that way round, while e would have x lose its network to a. A switch can't
// be why the PDU that powers it went out, unless the PDU is shown not to be why
// the switch did.
func (g *graph) feeds(x, a Alarm, e Edge) bool {
	if IsPower(e.Protocol) {
		return false
	}
	return slices.ContainsFunc(g.up[a.Component], func(back Edge) bool {
		if back.Upstream != x.Component || !IsPower(back.Protocol) {
			return false
		}
		return slices.ContainsFunc(g.byEvent[a.Key], func(ri int) bool {
			r := g.rules[ri]
			return !r.Downstream && r.covers(a) && r.along(back) && r.misses(x, back) == "" && (r.When == nil || g.holds([]ask{{ri, back}}, a, x))
		})
	})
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
// levels: along the rules, its first step a rule x is the related event of, and
// none at all when there is no such rule. A later step on a port needs an alarm
// about that port: it passes x on as its own root. A step to the port a
// component is plugged into needs an alarm on each of the two.
func (g *graph) below(x Alarm) map[state]int {
	start := state{component: x.Component, key: x.Key}
	depth := map[state]int{start: 0}
	level := []state{start}
	for d := 1; len(level) > 0 && d <= 64; d++ {
		var next []state
		reach := func(to state) {
			if _, had := depth[to]; !had {
				depth[to] = d
				next = append(next, to)
			}
		}
		for _, s := range level {
			for _, r := range g.rules {
				if r.Related != s.key {
					continue
				}
				if r.Downstream {
					if d == 1 && r.misses(x, Edge{}) != "" || d > 1 && !g.shows(s.component, r) {
						continue
					}
					for _, e := range g.up[s.component] {
						if e.Port != "" && r.along(e) && len(g.portAlarms[portID{e.Upstream, r.Event, e.Port}]) > 0 {
							reach(state{e.Upstream, r.Event, e.Port})
						}
					}
					continue
				}
				down := g.down[s.component]
				if s.port != "" && r.SamePort {
					down = g.onPort[portID{component: s.component, port: s.port}]
				}
				for _, e := range down {
					if d == 1 && !explains(x, r, e) || !r.along(e) || d > 1 && r.SamePort && !g.explained(r, e) {
						continue
					}
					reach(state{component: e.Dependent, key: r.Event})
				}
			}
		}
		level = next
	}
	return depth
}

// shows reports whether an open alarm on a component is the related event of r.
func (g *graph) shows(component string, r Rule) bool {
	return slices.ContainsFunc(g.byComp[component], func(i int) bool {
		return !g.hidden[g.alarms[i].ID] && r.misses(g.alarms[i], Edge{}) == ""
	})
}

// explained reports whether an open alarm is the related event of r along e.
func (g *graph) explained(r Rule, e Edge) bool {
	return slices.ContainsFunc(g.byComp[e.Upstream], func(i int) bool {
		return !g.hidden[g.alarms[i].ID] && explains(g.alarms[i], r, e)
	})
}

// under is b's depth among the states x can cause, and whether it is one. An
// alarm on x's own component is one only by the port it is about.
func under(depth map[state]int, x, b Alarm) (int, bool) {
	if b.Instance != "" {
		if d, ok := depth[state{b.Component, b.Key, b.Instance}]; ok {
			return d, b.ID != x.ID
		}
	}
	if b.Component == x.Component {
		return 0, false
	}
	d, ok := depth[state{component: b.Component, key: b.Key}]
	return d, ok
}

// Round is what one evaluation round reads to root its component alarms: the
// correlation rules that are on, the dependency edges above every component it
// evaluates (and so between each raise and what it may adopt), every open alarm on
// the components those edges name that a rule can read, the alarms the round
// raised in the order it raised them, and, when it is Adopting, the open alarms
// already standing it may adopt (below a raise along the rules).
type Round struct {
	Rules    []Rule
	Edges    []Edge
	Alarms   []Alarm
	Raised   []string
	Adopt    []string
	Adopting bool
	// Unasked reports, once the rules have been asked, an alarm one could not be
	// checked for. Again leaves such an alarm the root it has: not checked is not
	// the same as no rule fits. Nil when every rule can be checked.
	Unasked func(alarmID string) bool
}

// Decision is a round's roots: each raised alarm that has one (absent for
// none), and each adoptable alarm whose root or cause moves, to where it stands
// now.
type Decision struct {
	Raised  map[string]Rooting
	Adopted map[string]Rooting
}

// name points a at its root, the zero value for none.
func (a *Alarm) name(r named) {
	a.Root, a.Named, a.NamedSince, a.Cause = r.id, r.id, r.since, r.cause
}

// stale reports whether the root a names has a root of its own by now, or a's
// direct cause names another: a names what it was given before that moved.
func (g *graph) stale(a Alarm) bool {
	if i, ok := g.at[a.Root]; ok && g.alarms[i].Root != "" {
		return true
	}
	i, ok := g.at[a.Cause.Alarm]
	return ok && a.Root != "" && g.alarms[i].rootID() != a.Root
}

// moved reports whether the root an alarm names has itself moved under another,
// so the alarm cannot keep it.
func (g *graph) moved(root string) bool {
	i, ok := g.at[root]
	return ok && g.alarms[i].Root != ""
}

// Decide roots a round's alarms as if they opened one after another, in the
// order the round raised them: each raise is rooted from what is open before
// it, and then, when it explains others and the round is Adopting, the open
// alarms it can cause are evaluated again, nearest first (then by id). A raise
// earlier in the round counts among them, so roots raised in the same round
// flatten nearest first: a display under a switch under a PDU, all three raised
// at once, names the PDU's alarm whatever the order. One already under another
// root is evaluated again too: had this outage opened first, it might stand here.
// An alarm keeps its root unless the evaluation names another, or its root has
// itself moved under one that opened too long after the alarm: it can name
// neither, so it is left with no root ("" in Adopted) and stands alone.
// Where an alarm about a port is among them, they are all asked afresh.
// Each raise is judged once, with its adoption.
func Decide(r Round) Decision {
	alarms := slices.Clone(r.Alarms)
	g := newGraph(r.Rules, r.Edges, alarms)
	judged := make(map[string]bool, len(r.Raised))
	for _, id := range r.Raised {
		judged[id] = true
	}
	g.settle(judged)
	initial := make(map[string]Rooting, len(alarms))
	for _, a := range alarms {
		initial[a.ID] = Rooting{a.Named, a.Cause}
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
		depth := g.below(*x)
		if len(depth) == 1 {
			continue
		}
		at := map[int]int{}
		var cands, ports []int
		for i, b := range alarms {
			d, ok := under(depth, *x, b)
			if !ok || g.hidden[b.ID] || !(raised[b.ID] || adoptable[b.ID]) {
				continue
			}
			at[i] = d
			if g.aboutPort(b) {
				ports = append(ports, i)
			} else {
				cands = append(cands, i)
			}
		}
		nearest := func(i, j int) int {
			return cmp.Or(cmp.Compare(at[i], at[j]), cmp.Compare(alarms[i].ID, alarms[j].ID))
		}
		slices.SortFunc(cands, nearest)
		if g.aboutPort(*x) {
			ports = append(ports, g.at[id])
		}
		if len(ports) > 0 {
			// x's component's other alarms are not below it, but a port one of
			// them is under may move.
			for _, i := range g.byComp[x.Component] {
				if b := alarms[i]; !g.aboutPort(b) && !g.hidden[b.ID] && (raised[b.ID] || adoptable[b.ID]) && !slices.Contains(cands, i) {
					cands = append(cands, i)
				}
			}
			g.afresh(cands, ports, true)
			continue
		}
		// Once over them all, then again over those whose root or cause has
		// itself moved since (a component with two ways up can be nearer than
		// the one that roots it), until none has.
		for pass, again := 0, true; again && pass < 64; pass++ {
			again = false
			for _, i := range cands {
				b := &alarms[i]
				if pass > 0 && !g.stale(*b) {
					continue
				}
				root, ok := g.root(*b)
				switch {
				case root.id == b.ID, !ok && !g.moved(b.Root):
					continue
				case ok && root.id == b.Named:
					b.name(root) // the same root, by a nearer cause
					continue
				}
				b.name(root)
				again = true
			}
		}
	}
	d := Decision{Raised: map[string]Rooting{}, Adopted: map[string]Rooting{}}
	worth := worthOf(g.rules)
	for _, a := range alarms {
		now := Rooting{a.Named, a.Cause}
		// A reason read off other components stays when the alarm is only given
		// the same cause again by a rule that says less: the lists are not read
		// as an alarm opens.
		if was := initial[a.ID].Cause; !raised[a.ID] && now.Alarm != "" && now.Alarm == was.Alarm && now.Via == was.Via && worth.sharper(was.Rule, now.Rule) {
			now.Cause = was
		}
		switch {
		case raised[a.ID] && a.Named != "":
			d.Raised[a.ID] = now
		case !raised[a.ID] && now != initial[a.ID]:
			d.Adopted[a.ID] = now
		}
	}
	return d
}

// settle fills in what a round's alarms leave out: the root each names as
// stored and when that root's event happened. An alarm in afresh is asked anew,
// so what it names today is not kept.
func (g *graph) settle(afresh map[string]bool) {
	for i := range g.alarms {
		a := &g.alarms[i]
		if afresh[a.ID] {
			a.Named, a.NamedSince, a.Cause = "", time.Time{}, Cause{}
			continue
		}
		if a.Named == "" {
			a.Named = a.Root
		}
		if j, ok := g.at[a.Named]; ok && a.Named != "" {
			a.NamedSince = g.alarms[j].Since
		}
	}
}

// Recheck asks again what roots each of r's raised alarms that names an open
// root, after a relationship was removed or changed, and each one about a port,
// root or not: what is plugged in may have a cause by now. Nothing is hidden:
// every alarm in the round is open and counts. It returns each alarm whose root
// or cause moved, to where it stands now, a Root of "" for none. One alarm's
// move can change the answer for an alarm below it, so it goes over them until
// nothing moves, to 64 times, the depth a walk goes to. The ports are let go
// first and asked last, as Decide does.
func Recheck(r Round) map[string]Rooting {
	alarms := slices.Clone(r.Alarms)
	g := newGraph(r.Rules, r.Edges, alarms)
	g.settle(nil)
	var asked, ports []int
	was := map[int]Alarm{}
	for _, id := range r.Raised {
		i, ok := g.at[id]
		if !ok {
			continue
		}
		was[i] = alarms[i]
		if g.aboutPort(alarms[i]) {
			ports = append(ports, i)
		} else if alarms[i].Root != "" {
			asked = append(asked, i)
		}
	}
	if len(ports) > 0 {
		g.afresh(asked, ports, false)
		asked = nil
	}
	for range 64 {
		changed := false
		for _, i := range asked {
			x := &alarms[i]
			if x.Root == "" {
				continue
			}
			root, _ := g.root(*x)
			changed = changed || root.id != x.Root
			x.name(root)
		}
		if !changed {
			break
		}
	}
	moved := map[string]Rooting{}
	for i, a := range was {
		if now := (Rooting{alarms[i].Root, alarms[i].Cause}); now != (Rooting{a.Root, a.Cause}) {
			moved[a.ID] = now
		}
	}
	return moved
}

// Replay asks each of r's raised alarms for its root from nothing, as if every
// alarm of the round had just opened: what a preview shows, and what is then
// written. It returns where each one stands, whether or not that moved.
func Replay(r Round) map[string]Rooting {
	alarms := slices.Clone(r.Alarms)
	g := newGraph(r.Rules, r.Edges, alarms)
	g.settle(nil)
	var components, ports []int
	for _, id := range r.Raised {
		if i, ok := g.at[id]; !ok {
			continue
		} else if g.aboutPort(alarms[i]) {
			ports = append(ports, i)
		} else {
			components = append(components, i)
		}
	}
	g.afresh(components, ports, false)
	out := make(map[string]Rooting, len(r.Raised))
	for _, list := range [][]int{components, ports} {
		for _, i := range list {
			out[alarms[i].ID] = Rooting{alarms[i].Root, alarms[i].Cause}
		}
	}
	return out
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
