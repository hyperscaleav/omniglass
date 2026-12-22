package sim

import (
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hyperscaleav/omniglass/sim/impair"
	"github.com/hyperscaleav/omniglass/sim/spec"
)

// One engine works out power and port state from what each product declares
// (#3831, spec.Ports): whether each component has power, whether it answers on
// the network, and what each of its ports says (link, power). It runs on every
// settle of the impairment arbiter, wanted under DeclaredSource, in place of a
// hand-written rule per fault: a fault or a scripted problem only sets an input,
// and everything that follows from it follows from the declarations.
//
// The inputs are:
//
//   - a component held off: another source of the arbiter holds it unplugged (an
//     operator, a scripted problem the executor holds, a fault that leaves it
//     dark), a scripted problem on the lab calendar has it offline now, or it
//     has locked up (Hung). A component held off has no power;
//   - a port's inputs, read from its component's state, a pin read before the
//     settle writes it (a fault's pin acts in the settle it lands in);
//   - the wiring: a port's far end is the component its Peer state path names,
//     and the outlets feeding a component are its power dependencies (Feed).
//
// The values are worked out in dependency order: a port's link after what is
// plugged into it, a component's power after the outlets and PoE ports that
// feed it. A declaration whose values need each other (a loop) cannot be worked
// out: Sync refuses it naming every component and port on it, and its values
// read healthy while the rest of the fleet settles.
//
// What the engine wants: every component that does not answer is unplugged (from
// the outlets' cut when the outlets darkened it), and every port value that is
// false holds its pins (a port with no link reads down).

// DeclaredSource is the arbiter source the worked-out darkness and port holds
// are wanted under.
const DeclaredSource = "declared"

// What a node of the model is: a component's power, whether it answers, or one
// value of one of its ports.
type nodeKind int

const (
	nodePowered nodeKind = iota
	nodeAnswers
	nodePort
)

// node is one value the engine works out.
type node struct {
	comp        string
	kind        nodeKind
	port, value int // the port's and the value's index in the declaration, for nodePort
}

// portRef is one port of one component.
type portRef struct {
	comp string
	port int
}

// model is the fleet's declarations as one settle works them out: each
// component's, how the ports connect, and the order to work the values out in.
type model struct {
	comps []*Component // by id
	byID  map[string]*Component
	// peer is each port's far end, a component this simulator serves.
	peer map[portRef]string
	// facing is the ports each component is plugged into, by its id; poe the
	// ones among them that power it.
	facing, poe map[string][]portRef
	// outlets is the outlets feeding each component: the source's port named
	// by the feed, which says power.
	outlets map[string][]portRef
	order   []node
	// loop is a loop the declarations run through, empty for none.
	loop []node
}

// reads memoizes what each expression reads of other values, by kind and
// source: the expressions are few and a settle asks again for every component.
var reads sync.Map

type readsKey struct {
	kind   nodeKind
	source string
}

func readsOf(kind nodeKind, source string) map[string]bool {
	k := readsKey{kind, source}
	if v, ok := reads.Load(k); ok {
		return v.(map[string]bool)
	}
	var names []string
	var err error
	switch kind {
	case nodePowered:
		names, err = spec.PoweredReads(source)
	case nodeAnswers:
		names, err = spec.AnswersReads(source)
	default:
		names, err = spec.PortReads(source)
	}
	out := map[string]bool{}
	if err != nil {
		// The catalog compiled it; a parse that fails here reads everything.
		for _, n := range []string{spec.ReadsPowered, spec.ReadsPeerPowered, spec.ReadsPeerAnswers, spec.ReadsFeeds} {
			out[n] = true
		}
	}
	for _, n := range names {
		out[n] = true
	}
	reads.Store(k, out)
	return out
}

// modelCache is the model last built and the fleet it was built for: the
// wiring only changes when the fleet or its power dependencies do (a port's
// far end is read from state its component starts with).
type modelCache struct {
	mu    sync.Mutex
	gen   int64
	model *model
}

// rewired marks the fleet or its wiring changed, so the next settle builds
// the model again.
func (e *Engine) rewired() { e.wiringGen.Add(1) }

// currentModel is the model of the fleet as it is wired now.
func (e *Engine) currentModel() *model {
	gen := e.wiringGen.Load()
	e.models.mu.Lock()
	defer e.models.mu.Unlock()
	if e.models.model == nil || e.models.gen != gen {
		e.models.model, e.models.gen = e.buildModel(), gen
	}
	return e.models.model
}

// buildModel reads the fleet's declarations and wiring and orders its values.
func (e *Engine) buildModel() *model {
	comps := e.Components()
	sort.Slice(comps, func(i, j int) bool { return comps[i].ComponentID < comps[j].ComponentID })
	m := &model{comps: comps, byID: map[string]*Component{}, peer: map[portRef]string{},
		facing: map[string][]portRef{}, poe: map[string][]portRef{}, outlets: map[string][]portRef{}}
	byHost := make(map[string]string, len(comps))
	for _, d := range comps {
		m.byID[d.ComponentID] = d
		if d.Hostname != "" {
			byHost[d.Hostname] = d.ComponentID
		}
	}
	for _, d := range comps {
		for i, p := range d.ports.List {
			if p.Peer == "" {
				continue
			}
			host, _ := d.ReadPath(p.Peer).(string)
			id, ok := byHost[host]
			if !ok || id == d.ComponentID {
				continue
			}
			ref := portRef{d.ComponentID, i}
			m.peer[ref] = id
			m.facing[id] = append(m.facing[id], ref)
			if _, powers := p.Value("power"); powers {
				m.poe[id] = append(m.poe[id], ref)
			}
		}
	}
	for id, feeds := range e.wiring() {
		if m.byID[id] == nil {
			continue
		}
		for _, f := range feeds {
			src := m.byID[f.Source]
			if src == nil {
				continue
			}
			for i, p := range src.ports.List {
				if _, powers := p.Value("power"); powers && p.Name == f.Outlet {
					m.outlets[id] = append(m.outlets[id], portRef{f.Source, i})
					break
				}
			}
		}
	}
	m.order, m.loop = m.sort()
	return m
}

// powerNode is the node of a port's power value.
func (m *model) powerNode(r portRef) node {
	p := m.byID[r.comp].ports.List[r.port]
	for v := range p.Values {
		if p.Values[v].Name == "power" {
			return node{comp: r.comp, kind: nodePort, port: r.port, value: v}
		}
	}
	return node{}
}

// deps is what a node is worked out from.
func (m *model) deps(n node) []node {
	d := m.byID[n.comp]
	var out []node
	switch n.kind {
	case nodePowered:
		if readsOf(nodePowered, d.ports.PoweredExpr())[spec.ReadsFeeds] {
			for _, r := range m.outlets[n.comp] {
				out = append(out, m.powerNode(r))
			}
			for _, r := range m.poe[n.comp] {
				out = append(out, m.powerNode(r))
			}
		}
	case nodeAnswers:
		if readsOf(nodeAnswers, d.ports.AnswersExpr())[spec.ReadsPowered] {
			out = append(out, node{comp: n.comp, kind: nodePowered})
		}
	case nodePort:
		r := readsOf(nodePort, d.ports.List[n.port].Values[n.value].Expr)
		if r[spec.ReadsPowered] {
			out = append(out, node{comp: n.comp, kind: nodePowered})
		}
		if peer, ok := m.peer[portRef{n.comp, n.port}]; ok {
			if r[spec.ReadsPeerPowered] {
				out = append(out, node{comp: peer, kind: nodePowered})
			}
			if r[spec.ReadsPeerAnswers] {
				out = append(out, node{comp: peer, kind: nodeAnswers})
			}
		}
	}
	return out
}

// sort orders the nodes so each comes after what it is worked out from, ties
// in component and declaration order. What a loop holds back is left out of
// the order, and one loop it runs through is returned.
func (m *model) sort() (order, loop []node) {
	var all []node
	for _, d := range m.comps {
		all = append(all, node{comp: d.ComponentID, kind: nodePowered}, node{comp: d.ComponentID, kind: nodeAnswers})
		for i, p := range d.ports.List {
			for v := range p.Values {
				all = append(all, node{comp: d.ComponentID, kind: nodePort, port: i, value: v})
			}
		}
	}
	waiting := make(map[node]int, len(all))
	needed := map[node][]node{}
	deps := map[node][]node{}
	for _, n := range all {
		deps[n] = m.deps(n)
		waiting[n] = len(deps[n])
		for _, dep := range deps[n] {
			needed[dep] = append(needed[dep], n)
		}
	}
	var queue []node
	for _, n := range all {
		if waiting[n] == 0 {
			queue = append(queue, n)
		}
	}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		order = append(order, n)
		for _, next := range needed[n] {
			if waiting[next]--; waiting[next] == 0 {
				queue = append(queue, next)
			}
		}
	}
	if len(order) == len(all) {
		return order, nil
	}
	// Every node left waits on another left; following the first from the
	// first left comes back around.
	var start node
	for _, n := range all {
		if waiting[n] > 0 {
			start = n
			break
		}
	}
	at := map[node]int{}
	var path []node
	for n := start; ; {
		if i, seen := at[n]; seen {
			return order, append(path[i:], n)
		}
		at[n] = len(path)
		path = append(path, n)
		moved := false
		for _, dep := range deps[n] {
			if waiting[dep] > 0 {
				n, moved = dep, true
				break
			}
		}
		if !moved {
			return order, path
		}
	}
}

// label names a node for a person: the component by its name, and the port
// and the value.
func (m *model) label(n node) string {
	d := m.byID[n.comp]
	name := d.Hostname
	if name == "" {
		name = d.ComponentID
	}
	switch n.kind {
	case nodePowered:
		return name + " power"
	case nodeAnswers:
		return name + " answers"
	}
	p := d.ports.List[n.port]
	return fmt.Sprintf("%s port %s %s", name, p.Name, p.Values[n.value].Name)
}

// loopErr refuses the model's loop, naming every component and port on it.
func (m *model) loopErr() error {
	if len(m.loop) == 0 {
		return nil
	}
	names := make([]string, len(m.loop))
	for i, n := range m.loop {
		names[i] = m.label(n)
	}
	return fmt.Errorf("a declared loop is refused, and nothing on it is worked out: %s", strings.Join(names, " needs "))
}

// worked is one settle's values.
type worked struct {
	powered, answers map[string]bool
	values           map[node]bool
	since            map[string]time.Time // a component the outlets darkened, from the cut
}

// declaredWants is what the declarations want of the components now: each
// that does not answer unplugged, and each false port value's holds.
func (e *Engine) declaredWants(now time.Time) map[string]Want {
	m := e.currentModel()
	w := e.work(m, now)
	out := map[string]Want{}
	for _, d := range m.comps {
		id := d.ComponentID
		var want Want
		if !w.answers[id] {
			want.Impairment = impair.Impairment{Unplugged: true}
			want.Since = w.since[id]
		}
		for i, p := range d.ports.List {
			for v, val := range p.Values {
				if w.values[node{comp: id, kind: nodePort, port: i, value: v}] {
					continue
				}
				for _, h := range val.Holds {
					want.Pins = append(want.Pins, Pin{Path: h.Path, Value: h.Value})
				}
			}
		}
		if !want.empty() {
			out[id] = want
		}
	}
	return out
}

// work works the model's values out at now. A value a loop holds back reads
// healthy: power as nothing fed it, an answer as powered, a port value true.
func (e *Engine) work(m *model, now time.Time) worked {
	held := e.arb.ResolvedWithout(DeclaredSource)
	w := worked{powered: map[string]bool{}, answers: map[string]bool{}, values: map[node]bool{}, since: map[string]time.Time{}}
	off := make(map[string]bool, len(m.comps))
	pins := map[string]map[string]string{}
	heldPins := func(id string) map[string]string {
		if p, ok := pins[id]; ok {
			return p
		}
		p := e.arb.HeldPins(id)
		pins[id] = p
		return p
	}
	inputs := map[portRef]map[string]string{}
	portInputs := func(r portRef) map[string]string {
		if in, ok := inputs[r]; ok {
			return in
		}
		d := m.byID[r.comp]
		in := make(map[string]string, len(d.ports.List[r.port].Inputs))
		for name, path := range d.ports.List[r.port].Inputs {
			if v, held := heldPins(r.comp)[path]; held {
				in[name] = v
			} else {
				in[name] = fmt.Sprint(d.ReadPath(path))
			}
		}
		inputs[r] = in
		return in
	}
	for _, d := range m.comps {
		off[d.ComponentID] = isDark(held[d.ComponentID], e.scriptedDark(d, now)) || d.Hung()
		w.powered[d.ComponentID] = !off[d.ComponentID]
		w.answers[d.ComponentID] = !off[d.ComponentID]
	}
	cables := map[string]bool{}
	cable := func(id string) bool {
		in, ok := cables[id]
		if !ok {
			in = true
			for _, r := range m.facing[id] {
				if v, has := portInputs(r)["cable"]; has && v != "in" {
					in = false
				}
			}
			cables[id] = in
		}
		return in
	}
	sups := e.supplies(m, w.values, heldPins, now)
	defer sups.keep()
	for _, n := range m.order {
		d := m.byID[n.comp]
		var err error
		switch n.kind {
		case nodePowered:
			in := spec.PowerInput{Cable: cable(n.comp), Outlet: true, PoE: true}
			if sup, ok := sups.read(n.comp, d.bootDelay); ok {
				in.Fed, in.Outlet = true, !sup.dark
				if sup.dark {
					w.since[n.comp] = sup.since
				}
			}
			if off[n.comp] {
				continue
			}
			for _, r := range m.poe[n.comp] {
				in.Fed = true
				in.PoE = in.PoE && w.values[m.powerNode(r)]
			}
			w.powered[n.comp], err = spec.EvalPowered(d.ports.PoweredExpr(), in)
		case nodeAnswers:
			w.answers[n.comp], err = spec.EvalAnswers(d.ports.AnswersExpr(), spec.AnswerInput{Powered: w.powered[n.comp], Cable: cable(n.comp)})
		case nodePort:
			r := portRef{n.comp, n.port}
			in := spec.PortInput{Powered: w.powered[n.comp], Input: portInputs(r), Peer: spec.PeerInput{Powered: true, Answers: true}}
			if peer, ok := m.peer[r]; ok {
				in.Peer = spec.PeerInput{Powered: w.powered[peer], Answers: w.answers[peer]}
			}
			w.values[n], err = spec.EvalPort(d.ports.List[n.port].Values[n.value].Expr, in)
		}
		if err == nil {
			continue
		}
		slog.Warn("a declared value did not work out, so it reads healthy", "component", d.Hostname, "value", m.label(n), "error", err)
		switch n.kind {
		case nodePowered:
			w.powered[n.comp] = true
		case nodeAnswers:
			w.answers[n.comp] = w.powered[n.comp]
		case nodePort:
			w.values[n] = true
		}
	}
	for _, d := range m.comps {
		for i, p := range d.ports.List {
			for v := range p.Values {
				n := node{comp: d.ComponentID, kind: nodePort, port: i, value: v}
				if _, ok := w.values[n]; !ok {
					w.values[n] = true // held back by a loop
				}
			}
		}
	}
	return w
}

// fedSupply is a component's supply from its outlets at a settle: dark (from
// since) while none feeding it delivers and for its boot after one returns.
type fedSupply struct {
	dark  bool
	since time.Time
}

// supplies reads each fed component's supply from the outlets feeding it, as
// each comes up in the order (their power values are worked out before it),
// and keeps what it read for the next settle (nextSupply).
type supplies struct {
	e        *Engine
	m        *model
	values   map[node]bool
	heldPins func(string) map[string]string
	now      time.Time
	prev     map[string]supply
	next     map[string]supply
	faces    map[string][]spec.Outlet
}

func (e *Engine) supplies(m *model, values map[node]bool, heldPins func(string) map[string]string, now time.Time) *supplies {
	e.supplyMu.Lock()
	prev := e.supply
	e.supplyMu.Unlock()
	return &supplies{e: e, m: m, values: values, heldPins: heldPins, now: now, prev: prev,
		next: make(map[string]supply, len(m.outlets)), faces: map[string][]spec.Outlet{}}
}

// face is a source's outlets as its switches stand, a pin read before state.
func (s *supplies) face(id string) []spec.Outlet {
	if o, ok := s.faces[id]; ok {
		return o
	}
	held := s.heldPins(id)
	o := heldOutlets(s.m.byID[id].Outlets(), func(path string) (string, bool) { v, ok := held[path]; return v, ok })
	s.faces[id] = o
	return o
}

// read is the component's supply now, false for a component no outlet this
// simulator serves feeds.
func (s *supplies) read(id string, boot time.Duration) (fedSupply, bool) {
	var found []spec.Outlet
	for _, r := range s.m.outlets[id] {
		name := s.m.byID[r.comp].ports.List[r.port].Name
		for _, o := range s.face(r.comp) {
			if o.ID == name {
				found = append(found, s.e.delivered(r.comp, o, s.values[s.m.powerNode(r)], s.now))
				break
			}
		}
	}
	if len(found) == 0 {
		return fedSupply{}, false
	}
	var before *supply
	if p, ok := s.prev[id]; ok {
		before = &p
	}
	sup := nextSupply(before, found, s.now)
	s.next[id] = sup
	since, dark := sup.dark(boot, s.now)
	return fedSupply{dark: dark, since: since}, true
}

// keep stores what this settle read, for the next.
func (s *supplies) keep() {
	s.e.supplyMu.Lock()
	s.e.supply = s.next
	s.e.supplyMu.Unlock()
}

// forcedSpell is a spell in which an outlet was switched on and delivered
// nothing (its source had no power): when the engine first saw it, and when
// it delivered again (zero while it still does not).
type forcedSpell struct{ off, on time.Time }

// delivered is an outlet as it feeds: on while its declared power says it
// delivers, its switch stamps moved to a spell its source's power cut it
// short, so what it feeds is dark from the cut and boots after the return as
// it does after a switch.
func (e *Engine) delivered(src string, o spec.Outlet, delivers bool, now time.Time) spec.Outlet {
	e.supplyMu.Lock()
	defer e.supplyMu.Unlock()
	if e.forced == nil {
		e.forced = map[string]forcedSpell{}
	}
	k := src + "\x00" + o.ID
	f := e.forced[k]
	switch {
	case !delivers && o.On && (f.off.IsZero() || !f.on.IsZero()):
		f = forcedSpell{off: now}
	case delivers && !f.off.IsZero() && f.on.IsZero():
		f.on = now
	}
	if f != (forcedSpell{}) {
		e.forced[k] = f
	}
	if f.off.After(o.OffAt) {
		o.OffAt = f.off
	}
	if f.on.After(o.OnAt) {
		o.OnAt = f.on
	}
	o.On = delivers
	return o
}
