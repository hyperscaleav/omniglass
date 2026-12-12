package capacity

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

// The facts a standard's shape is read from (#3391), wherever they live: the
// lab reads them from its catalog (internal/labload), the server from its
// database (storage.StandardFacts). ShapeOf is the one derivation both call,
// so a lab standard and the same standard in a database cannot be estimated
// two ways.

// PollFacts is one poll of a driver: how often it runs and the keys it
// reports a sample of each time.
type PollFacts struct {
	EverySeconds float64
	Keys         []string
	// Transport and Collector are the driver's: the transport its polls run
	// on, and who collects them (CollectorOutpost, or CollectorServer for a
	// driver that declares it). They price the polls (PollLoadsOf).
	Transport string
	Collector string
}

// ProductFacts is what one product reports. ChangesKnown is false when
// nothing says how often its values change (a product with no simulator):
// every sample is then taken as a change, an upper bound.
type ProductFacts struct {
	Product        string
	Polls          []PollFacts
	ChangesPerS    float64
	ChangesKnown   bool
	EventLinesPerS float64
}

// SlotFacts is one slot of a standard: the product that fills it, how many
// of it, and the rules bound to that product.
type SlotFacts struct {
	Slot    string
	Product ProductFacts
	Count   int
	Rules   []KeyRule
}

// KeyCalcRule is a system calc rule a standard binds: it reads its keys on
// every slot whose product reports them.
type KeyCalcRule struct {
	Name   string
	Keys   []string
	Window bool
}

// StandardFacts are a standard's facts: its filled slots, its system event
// rules with the keys each reads on each slot, and its system calc rules.
type StandardFacts struct {
	Name        string
	Slots       []SlotFacts
	SystemRules []SystemRule
	CalcRules   []KeyCalcRule
}

// ShapeOf is the shape of a standard from its facts. A slot filled Count
// times reports Count times over (each copy a slot of its own, numbered
// after the first). A product's changes are spread over its keys by their
// share of its samples (SpreadChanges); unknown changes are every sample.
// Shape.ChangesUpperBound is set when any slot's changes were unknown.
func ShapeOf(f StandardFacts) StandardShape {
	out := StandardShape{Name: f.Name}
	for _, s := range f.Slots {
		p, upper := ProductLoadOf(s.Product)
		out.ChangesUpperBound = out.ChangesUpperBound || upper
		for i := range max(s.Count, 1) {
			name := s.Slot
			if i > 0 {
				name = s.Slot + "#" + strconv.Itoa(i+1)
			}
			out.Slots = append(out.Slots, SlotFill{Slot: name, Product: p, Rules: slices.Clone(s.Rules)})
		}
	}
	out.Rules = append(out.Rules, f.SystemRules...)
	for _, r := range f.CalcRules {
		sr := SystemRule{Name: r.Name, Calc: true, Window: r.Window}
		for _, k := range r.Keys {
			for _, fill := range out.Slots {
				if slices.ContainsFunc(fill.Product.Keys, func(kr KeyRate) bool { return kr.Key == k }) {
					sr.Reads = append(sr.Reads, SlotRead{Slot: fill.Slot, Key: k})
				}
			}
		}
		out.Rules = append(out.Rules, sr)
	}
	return out
}

// ProductLoadOf is what one product reports, from its facts: each key's
// samples a second from its driver's polls, the product's changes spread
// over its keys (SpreadChanges), and its event lines. Unknown changes are
// every sample, and upper is then true (for a product that reports a key).
// ShapeOf reads each slot's product through it, and the bench drives each
// component at the same rates (#3454), so the two cannot differ.
func ProductLoadOf(pf ProductFacts) (load ProductLoad, upper bool) {
	keys := KeysFromPolls(pf.Polls)
	changes := pf.ChangesPerS
	if !pf.ChangesKnown {
		changes = 0
		for _, k := range keys {
			changes += k.SamplesPerS
		}
		upper = len(keys) > 0
	}
	return ProductLoad{Product: pf.Product, Keys: SpreadChanges(keys, changes), EventLinesPerS: pf.EventLinesPerS}, upper
}

// PollsOfDriver is a driver's polls as the shape reads them: each poll's
// interval and the keys it reports a sample of (an emit that is not an
// event or a log line; a static instance, name[instance], is its key).
func PollsOfDriver(sp *driver.Spec) []PollFacts {
	if sp == nil {
		return nil
	}
	var out []PollFacts
	for _, p := range sp.Polls {
		every := p.Schedule.Interval().Seconds()
		if every <= 0 {
			continue
		}
		pf := PollFacts{EverySeconds: every, Transport: sp.Transport, Collector: sp.Collector}
		for _, e := range p.Emits {
			if e.Name == "" || e.Log != nil || e.Message != nil {
				continue
			}
			k, _, _ := strings.Cut(e.Name, "[")
			pf.Keys = append(pf.Keys, k)
		}
		out = append(out, pf)
	}
	return out
}

// KeysFromPolls are the keys polls report, each a sample per poll (a table
// poll counted as one row), in the order first reported; a key two polls
// report sums.
func KeysFromPolls(polls []PollFacts) []KeyRate {
	by := map[string]float64{}
	var order []string
	for _, p := range polls {
		if p.EverySeconds <= 0 {
			continue
		}
		for _, k := range p.Keys {
			if _, ok := by[k]; !ok {
				order = append(order, k)
			}
			by[k] += 1 / p.EverySeconds
		}
	}
	out := make([]KeyRate, 0, len(order))
	for _, k := range order {
		out = append(out, KeyRate{Key: k, SamplesPerS: by[k]})
	}
	return out
}

// SpreadChanges spreads a product's changes a second over its keys by their
// share of its samples, no key changing more often than it is sampled.
func SpreadChanges(keys []KeyRate, changesPerS float64) []KeyRate {
	var total float64
	for _, k := range keys {
		total += k.SamplesPerS
	}
	if total <= 0 {
		return keys
	}
	out := slices.Clone(keys)
	for i := range out {
		out[i].ChangesPerS = min(out[i].SamplesPerS, changesPerS*out[i].SamplesPerS/total)
	}
	return out
}

// windowOrAge matches criteria that read the window or the age binding.
var windowOrAge = regexp.MustCompile(`\b(window|age)\b`)

// ReadsWindowOrAge is whether any of the criteria read the series' window
// or age, which no evaluation can skip.
func ReadsWindowOrAge(exprs ...string) bool {
	for _, e := range exprs {
		if windowOrAge.MatchString(e) {
			return true
		}
	}
	return false
}

// slotKey matches a system rule's read of a key on a slot, the slot named
// in brackets or as a field: slot["s"]["k"] or slot.s["k"].
var slotKey = regexp.MustCompile(`slot(?:\["([^"]+)"\]|\.([A-Za-z_][A-Za-z0-9_]*))\["([^"]+)"\]`)

// SlotReadsOf are the slot reads system rule criteria make, each once, in
// the order written.
func SlotReadsOf(exprs ...string) []SlotRead {
	seen := map[SlotRead]bool{}
	var out []SlotRead
	for _, e := range exprs {
		for _, m := range slotKey.FindAllStringSubmatch(e, -1) {
			rd := SlotRead{Slot: m[1] + m[2], Key: m[3]}
			if !seen[rd] {
				seen[rd] = true
				out = append(out, rd)
			}
		}
	}
	return out
}
