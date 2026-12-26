package sim

import (
	"fmt"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hyperscaleav/omniglass/sim/impair"
	"github.com/hyperscaleav/omniglass/sim/world"
)

// The impairment arbiter (#2799) decides what a simulated component suffers when
// several sources want something of it at once: the operator's impairment route,
// the scripted problems of the lab calendar (#2769), the outlets that power
// what they feed (#2915, derived on every settle) and, next, scenes (#2314).
// Each source registers its wants under its own name and releases only its own;
// the arbiter resolves them the same way every time and is the only writer to
// the two seams that make a component suffer: the behavior-override set
// (SetBehaviorOverrides, WritePath) and the network impairer.
//
// The resolution rules:
//
//   - unplugged if any source wants it;
//   - for loss, latency and jitter the highest wanted, for a rate limit the
//     lowest (the tightest);
//   - for one state path the newest pin wins. A pin is as new as the moment its
//     source first held that path on that component. The losers are kept, and as a
//     winner releases the next newest takes the path; when the last releases the
//     path goes back to what it read before any pin held it.

// Pin holds a state path at the value an expression renders.
type Pin struct {
	Path, Value string
}

// Want is what one source asks of one component.
type Want struct {
	// Impairment is the network's: unplugged, delay, jitter, loss, a rate limit.
	// Its component faults are not the arbiter's: a source turns them into Pins
	// (sim.(*Component).FaultPins) before it registers, and the arbiter reads
	// only the link.
	Impairment impair.Impairment
	// Since is when the source began wanting the component unplugged; zero is the
	// moment the arbiter first saw it.
	Since time.Time
	// Pins hold state paths. A path held twice by one source is held by the last.
	Pins []Pin
}

func (w Want) empty() bool { return w.Impairment.Link() == (impair.Link{}) && len(w.Pins) == 0 }

// NetSink is what applies the network's resolved wants: the simulator's
// impairer. It is called with the served components (component id to address) and
// the resolved impairment of each component that has one.
type NetSink interface {
	Reconcile(served map[string]netip.Addr, wants map[string]impair.Impairment)
}

// pinHeld is one source's pin on one path of one component.
type pinHeld struct {
	source, value string
	seq           uint64
}

// applied is what the arbiter last wrote for one path of one component.
type applied struct{ source, value string }

type pathKey struct{ component, path string }

type devState struct {
	prev    map[string]any     // path -> what it read before any pin held it
	applied map[string]applied // path -> the winner written now
}

// Arbiter is one per simulator engine. Safe for concurrent use.
type Arbiter struct {
	clock func() time.Time

	// settleMu serializes Settle and Shutdown, which call into components and the
	// sink; mu guards the wants and is never held across such a call, since a
	// component that reads the arbiter (Offline) holds its own lock when it does.
	settleMu sync.Mutex
	mu       sync.Mutex
	wants    map[string]map[string]Want // source -> component id -> want
	since    map[string]map[string]time.Time
	pinSeq   map[string]map[pathKey]uint64 // source -> (component, path) -> seq
	next     uint64
	devs     map[string]*devState
	hostID   map[string]string // hostname -> component id, as of the last settle
	derived  []derivation
	wanted   []wantDerivation
	sink     NetSink
}

type derivation struct {
	name string
	fn   func(world.Listing, time.Time) (int64, bool)
}

// wantDerivation is a source whose wants are derived afresh on every settle.
type wantDerivation struct {
	name string
	fn   func(now time.Time) map[string]Want
}

// NewArbiter is an arbiter that stamps unplugged-since with the clock; nil is
// time.Now.
func NewArbiter(clock func() time.Time) *Arbiter {
	if clock == nil {
		clock = time.Now
	}
	return &Arbiter{
		clock:  clock,
		wants:  map[string]map[string]Want{},
		since:  map[string]map[string]time.Time{},
		pinSeq: map[string]map[pathKey]uint64{},
		devs:   map[string]*devState{},
		hostID: map[string]string{},
	}
}

// SetNet gives the arbiter the sink that applies the network; nil applies none.
func (a *Arbiter) SetNet(s NetSink) {
	a.mu.Lock()
	a.sink = s
	a.mu.Unlock()
}

// Derive registers a reader-side derivation: a source whose unplugged-ness the
// world can compute for any listed component, served by this simulator or not (the
// scripted problems on the calendar are derived this way, central by
// derivation). Registering a name again replaces it.
func (a *Arbiter) Derive(name string, fn func(l world.Listing, now time.Time) (since int64, unplugged bool)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := range a.derived {
		if a.derived[i].name == name {
			a.derived[i].fn = fn
			return
		}
	}
	a.derived = append(a.derived, derivation{name, fn})
}

// DeriveWants registers a source whose wants are derived rather than held: on
// every Settle, fn is asked what it wants now (by component id) and the
// answer replaces the source's wants, as Set would, before the arbiter
// resolves. The outlets powering what they feed are derived this way (#2915).
// fn reads the engine, so it is asked outside the arbiter's lock. Registering
// a name again replaces it.
func (a *Arbiter) DeriveWants(name string, fn func(now time.Time) map[string]Want) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := range a.wanted {
		if a.wanted[i].name == name {
			a.wanted[i].fn = fn
			return
		}
	}
	a.wanted = append(a.wanted, wantDerivation{name, fn})
}

// Set replaces everything source wants, by component id: components left out, and a
// component given an empty want, are released. Other sources are untouched.
// Nothing is applied until Settle.
func (a *Arbiter) Set(source string, wants map[string]Want) {
	a.mu.Lock()
	defer a.mu.Unlock()
	kept := map[string]Want{}
	ids := make([]string, 0, len(wants))
	for id, w := range wants {
		if !w.empty() {
			kept[id] = w
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)

	seqs := a.pinSeq[source]
	nextSeqs := map[pathKey]uint64{}
	for _, id := range ids {
		pins := lastPerPath(kept[id].Pins)
		w := kept[id]
		w.Pins = pins
		kept[id] = w
		for _, p := range pins {
			k := pathKey{id, p.Path}
			if s, ok := seqs[k]; ok {
				nextSeqs[k] = s
				continue
			}
			a.next++
			nextSeqs[k] = a.next
		}
	}
	sinces := map[string]time.Time{}
	for _, id := range ids {
		w := kept[id]
		if !w.Impairment.Unplugged {
			continue
		}
		switch {
		case !w.Since.IsZero():
			sinces[id] = w.Since
		case !a.since[source][id].IsZero():
			sinces[id] = a.since[source][id]
		default:
			sinces[id] = a.clock()
		}
	}
	if len(kept) == 0 {
		delete(a.wants, source)
		delete(a.since, source)
		delete(a.pinSeq, source)
		return
	}
	a.wants[source] = kept
	a.since[source] = sinces
	a.pinSeq[source] = nextSeqs
}

func lastPerPath(pins []Pin) []Pin {
	idx := map[string]int{}
	var out []Pin
	for _, p := range pins {
		if i, ok := idx[p.Path]; ok {
			out[i] = p
			continue
		}
		idx[p.Path] = len(out)
		out = append(out, p)
	}
	return out
}

// Release drops everything source wants. Other sources are untouched.
func (a *Arbiter) Release(source string) { a.Set(source, nil) }

// Sources is the names of the sources holding something now, sorted.
func (a *Arbiter) Sources() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]string, 0, len(a.wants))
	for s := range a.wants {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// resolveNet folds every source's network wants for one component.
func resolveNet(ws []impair.Impairment) impair.Impairment {
	var out impair.Impairment
	for _, w := range ws {
		out.Unplugged = out.Unplugged || w.Unplugged
		out.LatencyMs = max(out.LatencyMs, w.LatencyMs)
		out.JitterMs = max(out.JitterMs, w.JitterMs)
		out.LossPct = max(out.LossPct, w.LossPct)
		if w.RateKbit > 0 && (out.RateKbit == 0 || w.RateKbit < out.RateKbit) {
			out.RateKbit = w.RateKbit
		}
	}
	return out
}

// Resolved is the network each component with a want suffers now, by component id.
func (a *Arbiter) Resolved() map[string]impair.Impairment {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.resolvedLocked()
}

func (a *Arbiter) resolvedLocked() map[string]impair.Impairment { return a.resolvedWithoutLocked("") }

// resolvedWithoutLocked folds every source's network wants but one ("" for
// none left out).
func (a *Arbiter) resolvedWithoutLocked(left string) map[string]impair.Impairment {
	per := map[string][]impair.Impairment{}
	for source, byDev := range a.wants {
		if source == left && left != "" {
			continue
		}
		for id, w := range byDev {
			if w.Impairment.Link() != (impair.Link{}) {
				per[id] = append(per[id], w.Impairment)
			}
		}
	}
	out := make(map[string]impair.Impairment, len(per))
	for id, ws := range per {
		out[id] = resolveNet(ws)
	}
	return out
}

// HeldPin is the value the winning pin holds path at on component id now,
// written yet or not. A derivation reads it when it must follow a pin in the
// settle the pin lands in: a derivation runs before the settle writes the
// pins, so the state it reads would lag one settle behind.
func (a *Arbiter) HeldPin(id, path string) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	h, ok := a.winnersLocked(id)[path]
	return h.value, ok
}

// HeldPins is every path the pins hold on component id as the settle under way
// leaves it, written yet or not: the winning pin's value, and for a path whose
// last pin has let go since the settle before, the value it is put back to. A
// derivation reads it to follow a pin, or its release, in the settle it lands
// in. Call it from a derivation, which runs under the settle.
func (a *Arbiter) HeldPins(id string) map[string]string {
	a.mu.Lock()
	best := a.winnersLocked(id)
	a.mu.Unlock()
	out := make(map[string]string, len(best))
	for path, h := range best {
		out[path] = h.value
	}
	if st := a.devs[id]; st != nil {
		for path := range st.applied {
			if _, held := best[path]; held {
				continue
			}
			if prev := st.prev[path]; prev != nil && !strings.Contains(fmt.Sprint(prev), "{{") {
				out[path] = fmt.Sprint(prev)
			}
		}
	}
	return out
}

// ResolvedWithout is Resolved over every source but one: what the others hold
// of each component. A derivation that works out darkness reads it, so what it
// wanted at the settle before is not read back as an input.
func (a *Arbiter) ResolvedWithout(source string) map[string]impair.Impairment {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.resolvedWithoutLocked(source)
}

// winnersLocked is the pins held on one component, the newest winning within a path.
func (a *Arbiter) winnersLocked(id string) map[string]pinHeld {
	best := map[string]pinHeld{}
	for source, byDev := range a.wants {
		w, ok := byDev[id]
		if !ok {
			continue
		}
		for _, p := range w.Pins {
			h := pinHeld{source: source, value: p.Value, seq: a.pinSeq[source][pathKey{id, p.Path}]}
			if cur, ok := best[p.Path]; !ok || h.seq > cur.seq {
				best[p.Path] = h
			}
		}
	}
	return best
}

// Settle writes what the wants resolve to: each component's pins through the
// override seam, each path put back when its last pin releases, and the network
// to the sink. It returns the resolved network by component id. Components not
// listed are forgotten.
func (a *Arbiter) Settle(components []*Component) (map[string]impair.Impairment, []error) {
	a.settleMu.Lock()
	defer a.settleMu.Unlock()
	a.mu.Lock()
	wanted, now := append([]wantDerivation(nil), a.wanted...), a.clock()
	a.mu.Unlock()
	for _, w := range wanted {
		a.Set(w.name, w.fn(now))
	}
	errs := a.settlePins(components)
	a.mu.Lock()
	net, sink := a.resolvedLocked(), a.sink
	a.mu.Unlock()
	if sink != nil {
		served := map[string]netip.Addr{}
		for _, d := range components {
			if ip, ok := netip.AddrFromSlice(d.LoopbackIP.To4()); ok {
				served[d.ComponentID] = ip
			}
		}
		sink.Reconcile(served, net)
	}
	return net, errs
}

// Admit puts the network the wants resolve to in place over the addresses of the
// fleet about to be served (the snapshots Engine.Sync will make true), before any
// component binds a listener: one that arrives under a standing impairment is
// never reachable unimpaired in between (#2469). Pins settle later, on the live
// components.
func (a *Arbiter) Admit(fleet []ComponentSnapshot) {
	a.settleMu.Lock()
	defer a.settleMu.Unlock()
	a.mu.Lock()
	net, sink := a.resolvedLocked(), a.sink
	a.mu.Unlock()
	if sink == nil {
		return
	}
	served := map[string]netip.Addr{}
	for _, s := range fleet {
		if ip, err := netip.ParseAddr(s.LoopbackIP); err == nil {
			served[s.ComponentID] = ip
		}
	}
	sink.Reconcile(served, net)
}

// Shutdown releases every source and puts every pinned path back, for a
// simulator that stops. The network is the sink's to clear.
func (a *Arbiter) Shutdown(components []*Component) []error {
	a.settleMu.Lock()
	defer a.settleMu.Unlock()
	a.mu.Lock()
	a.wants = map[string]map[string]Want{}
	a.since = map[string]map[string]time.Time{}
	a.pinSeq = map[string]map[pathKey]uint64{}
	a.mu.Unlock()
	return a.settlePins(components)
}

func (a *Arbiter) settlePins(components []*Component) []error {
	var errs []error
	live := map[string]bool{}
	hosts := make(map[string]string, len(components))
	for _, d := range components {
		live[d.ComponentID] = true
		hosts[d.Hostname] = d.ComponentID
	}
	a.mu.Lock()
	a.hostID = hosts
	a.mu.Unlock()
	for _, d := range components {
		a.mu.Lock()
		want := a.winnersLocked(d.ComponentID)
		a.mu.Unlock()
		errs = append(errs, a.settleComponent(d, want)...)
	}
	for id := range a.devs { // only Settle and Shutdown touch devs, under settleMu
		if !live[id] {
			delete(a.devs, id)
		}
	}
	return errs
}

func (a *Arbiter) settleComponent(d *Component, want map[string]pinHeld) []error {
	st := a.devs[d.ComponentID]
	if st == nil {
		if len(want) == 0 {
			return nil
		}
		st = &devState{prev: map[string]any{}, applied: map[string]applied{}}
		a.devs[d.ComponentID] = st
	}
	same := len(want) == len(st.applied)
	for path, h := range want {
		if cur, ok := st.applied[path]; !ok || cur.source != h.source || cur.value != h.value {
			same = false
		}
	}
	if same {
		if len(want) == 0 {
			delete(a.devs, d.ComponentID)
		}
		return nil
	}
	paths := make([]string, 0, len(want))
	for p := range want {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var errs []error
	specs := make([]BehaviorOverrideSpec, 0, len(paths))
	for _, p := range paths {
		if _, held := st.prev[p]; !held {
			st.prev[p] = d.ReadPath(p)
		}
		h := want[p]
		specs = append(specs, BehaviorOverrideSpec{OverrideID: h.source, Path: p, Expression: h.value, IntervalMs: int32(pinInterval / time.Millisecond)})
	}
	if err := d.SetBehaviorOverrides(specs); err != nil {
		return []error{fmt.Errorf("a pin did not apply on %s: %w", d.Hostname, err)}
	}
	next := map[string]applied{}
	for _, p := range paths {
		h := want[p]
		next[p] = applied{h.source, h.value}
		if cur, ok := st.applied[p]; ok && cur == next[p] {
			continue
		}
		if err := d.WritePath(h.source, p, h.value); err != nil {
			errs = append(errs, fmt.Errorf("a pin did not apply on %s: %w", d.Hostname, err))
		}
	}
	for p, was := range st.applied {
		if _, still := next[p]; still {
			continue
		}
		prev := st.prev[p]
		delete(st.prev, p)
		if prev == nil || strings.Contains(fmt.Sprint(prev), "{{") {
			continue
		}
		if err := d.WritePath(was.source, p, fmt.Sprint(prev)); err != nil {
			errs = append(errs, fmt.Errorf("a pin did not release on %s: %w", d.Hostname, err))
		}
	}
	st.applied = next
	if len(next) == 0 {
		delete(a.devs, d.ComponentID)
	}
	return errs
}

// pinInterval is how often a held pin rewrites its path, so a write by
// anything else is undone within it.
const pinInterval = 10 * time.Second

// Offline says whether the listed component is unplugged now, and since when
// (unix seconds, the earliest of the sources that have it so): any source
// registered with the arbiter, or any derivation. It is what the meeting
// platform's listing reads, so an operator's unplug reads the same as a
// scripted one.
func (a *Arbiter) Offline(l world.Listing, now time.Time) (int64, bool) {
	if a == nil {
		return 0, false
	}
	a.mu.Lock()
	derived := append([]derivation(nil), a.derived...)
	var since int64
	found := false
	take := func(s int64) {
		if !found || s < since {
			since, found = s, true
		}
	}
	if s, ok := a.heldLocked(l.Name); ok {
		take(s)
	}
	a.mu.Unlock()
	for _, dv := range derived { // outside the lock: a derivation reads the engine
		if s, ok := dv.fn(l, now); ok {
			take(s)
		}
	}
	return since, found
}

// Held says whether a source holds the served component of that name
// unplugged, and since when (unix seconds, the earliest of them). No
// derivation is asked: it is what this simulator tells another, which works out
// the scripted problems itself (#4014).
func (a *Arbiter) Held(hostname string) (int64, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.heldLocked(hostname)
}

func (a *Arbiter) heldLocked(hostname string) (since int64, found bool) {
	id, ok := a.hostID[hostname]
	if !ok {
		return 0, false
	}
	for source, byDev := range a.wants {
		if w, ok := byDev[id]; ok && w.Impairment.Unplugged {
			if s := a.since[source][id].Unix(); !found || s < since {
				since, found = s, true
			}
		}
	}
	return since, found
}
