package capacity

import (
	"math"
	"slices"
)

// Rate bounds (#3619): an install's products declare no rates, and until its
// own are measured (#3954) the estimate is a range. Each rate not measured is
// read at the lowest the benched catalog showed for its kind of key at the
// low end, and at the highest at the high end.
//
// A key's kind is two plain facts the catalog holds on any install: its lane
// (property or metric) and whether a component rule bound to its product, or
// to a transport, reads its value (not over a window or a variable), which is
// what makes a fault of it count. So
// there are at most four kinds. A fault is a faulted kind's alone: a key no
// rule reads by value has no fault to count.
//
// Pure: no I/O, no clock.

// RangeEnd is which end of the range a fill reads.
type RangeEnd int

const (
	RangeLow RangeEnd = iota
	RangeHigh
)

// RateBound is one kind of key's lowest and highest rates in the benched
// catalog.
type RateBound struct {
	Lane    string    `json:"lane"`
	Faulted bool      `json:"faulted"`
	Low     RateValue `json:"low"`
	High    RateValue `json:"high"`
}

// RateValue is how one key moves: its samples a second, its healthy changes
// a second over all the time (the time it is down or held after a fault
// included, so a bench's pause after a fault is not carried to an install
// that has none), how many faults begin each second and how long one lasts.
// A key of a kind no rule reads by value has no fault.
type RateValue struct {
	SamplesPerS float64 `json:"samples_per_s"`
	ChangesPerS float64 `json:"changes_per_s"`
	FaultsPerS  float64 `json:"faults_per_s"`
	FaultS      float64 `json:"fault_s"`
}

// faulted is which keys a component rule reads by value, product by product.
// A product's key is faulted when a rule bound to that product reads it, or
// when a rule bound to a transport reads it: every component carries the
// endpoint checks (bindsMember), and a member reads its product's own value
// of a key before an endpoint's. An endpoint's key is faulted only when a
// rule bound to a transport reads it.
type faulted struct {
	product  map[[2]string]bool // product, key
	endpoint map[string]bool
}

func faultedKeys(snap CatalogSnapshot) faulted {
	out := faulted{product: map[[2]string]bool{}, endpoint: map[string]bool{}}
	landed := map[string]bool{}
	for _, e := range snap.Endpoints {
		landed[e.Key] = true
	}
	for _, r := range snap.ComponentRules {
		if r.ReadsTime {
			continue
		}
		for _, p := range r.Products {
			out.product[[2]string{p, r.Key}] = true
		}
		if len(r.Transports) > 0 && landed[r.Key] {
			out.endpoint[r.Key] = true
		}
	}
	return out
}

// of is whether product's key is faulted.
func (f faulted) of(product, key string) bool {
	return f.product[[2]string{product, key}] || f.endpoint[key]
}

// RateBoundsOf are the bounds of each kind of key among the keys of the
// products that fill the named standards' slots, ordered by lane, the steady
// kind before the faulted. A kind no such key has is absent.
func RateBoundsOf(snap CatalogSnapshot, standards []string) []RateBound {
	products := map[string]SnapshotProduct{}
	for _, p := range snap.Products {
		products[p.Name] = p
	}
	faulted := faultedKeys(snap)
	by := map[[2]any]*RateBound{}
	for _, s := range snap.Standards {
		if !slices.Contains(standards, s.Name) {
			continue
		}
		for _, sl := range s.Slots {
			for _, k := range products[sl.Product].Keys {
				f := faulted.of(sl.Product, k.Key)
				v := RateValue{SamplesPerS: k.SamplesPerS, ChangesPerS: k.ChangesPerS * k.Fault.upShare()}
				if f {
					v.FaultsPerS, v.FaultS = k.Fault.PerS, k.Fault.DurationS
				}
				id := [2]any{k.Lane, f}
				b, ok := by[id]
				if !ok {
					by[id] = &RateBound{Lane: k.Lane, Faulted: f, Low: v, High: v}
					continue
				}
				b.Low = RateValue{SamplesPerS: math.Min(b.Low.SamplesPerS, v.SamplesPerS), ChangesPerS: math.Min(b.Low.ChangesPerS, v.ChangesPerS),
					FaultsPerS: math.Min(b.Low.FaultsPerS, v.FaultsPerS), FaultS: math.Min(b.Low.FaultS, v.FaultS)}
				b.High = RateValue{SamplesPerS: math.Max(b.High.SamplesPerS, v.SamplesPerS), ChangesPerS: math.Max(b.High.ChangesPerS, v.ChangesPerS),
					FaultsPerS: math.Max(b.High.FaultsPerS, v.FaultsPerS), FaultS: math.Max(b.High.FaultS, v.FaultS)}
			}
		}
	}
	out := make([]RateBound, 0, len(by))
	for _, b := range by {
		out = append(out, *b)
	}
	slices.SortFunc(out, func(a, b RateBound) int {
		if a.Lane != b.Lane {
			if a.Lane < b.Lane {
				return 1 // property before metric
			}
			return -1
		}
		if a.Faulted == b.Faulted {
			return 0
		}
		if a.Faulted {
			return 1
		}
		return -1
	})
	return out
}

// rateFor is the end's rate for a key of lane, faulted or not. A kind the
// bounds lack reads the widest of the kinds they hold: the lowest low and the
// highest high, the fault of the faulted kinds alone.
func rateFor(bounds []RateBound, lane string, faulted bool, e RangeEnd) RateValue {
	for _, b := range bounds {
		if b.Lane == lane && b.Faulted == faulted {
			return b.end(e)
		}
	}
	return widest(bounds, faulted, e)
}

// end is the bound's rate at e. The fault length runs the other way: a
// longer fault keeps its key down longer, so it makes fewer healthy changes
// and its alarms overlap more and open fewer episodes. The low end reads the
// longest fault and the high end the shortest.
func (b RateBound) end(e RangeEnd) RateValue {
	if e == RangeHigh {
		v := b.High
		v.FaultS = b.Low.FaultS
		return v
	}
	v := b.Low
	v.FaultS = b.High.FaultS
	return v
}

// widest is the widest rate across every kind at e (as end reads each), the
// fault read only from the faulted kinds (none when faulted is false).
func widest(bounds []RateBound, faulted bool, e RangeEnd) RateValue {
	var out RateValue
	first, firstFault := true, true
	pick := func(a, b float64) float64 {
		if e == RangeHigh {
			return math.Max(a, b)
		}
		return math.Min(a, b)
	}
	for _, b := range bounds {
		v := b.end(e)
		if first {
			out.SamplesPerS, out.ChangesPerS, first = v.SamplesPerS, v.ChangesPerS, false
		} else {
			out.SamplesPerS, out.ChangesPerS = pick(out.SamplesPerS, v.SamplesPerS), pick(out.ChangesPerS, v.ChangesPerS)
		}
		if !faulted || !b.Faulted {
			continue
		}
		if firstFault {
			out.FaultsPerS, out.FaultS, firstFault = v.FaultsPerS, v.FaultS, false
		} else {
			out.FaultsPerS = pick(out.FaultsPerS, v.FaultsPerS)
			// The fault length runs the other way (end).
			if e == RangeHigh {
				out.FaultS = math.Min(out.FaultS, v.FaultS)
			} else {
				out.FaultS = math.Max(out.FaultS, v.FaultS)
			}
		}
	}
	return out
}

// series is a rate as the estimator reads it, faulting or not: an install
// holds no key quiet after a fault, so QuietS is zero, and the healthy changes
// while up are the changes over all the time spread over the time up, no more
// than one a sample.
func (v RateValue) series(faulted bool) (samples, changes float64, f CatalogFault) {
	if faulted {
		f = CatalogFault{PerS: v.FaultsPerS, DurationS: v.FaultS}
	}
	changes = v.ChangesPerS
	if up := f.upShare(); up > 0 {
		changes /= up
	}
	return v.SamplesPerS, math.Min(changes, v.SamplesPerS), f
}

// FillRates is snap with every rate read from the bounds at end e: each
// product key and endpoint key by its kind, and each system rule that fires
// at the widest fault of the faulted kinds. Nothing else changes, and snap
// itself is left as it was.
func FillRates(snap CatalogSnapshot, bounds []RateBound, e RangeEnd) CatalogSnapshot {
	faulted := faultedKeys(snap)
	out := snap
	out.Products = make([]SnapshotProduct, len(snap.Products))
	for i, p := range snap.Products {
		np := SnapshotProduct{Name: p.Name, Keys: make([]SnapshotKey, len(p.Keys))}
		for j, k := range p.Keys {
			nk := SnapshotKey{Key: k.Key, Lane: k.Lane}
			f := faulted.of(p.Name, k.Key)
			nk.SamplesPerS, nk.ChangesPerS, nk.Fault = rateFor(bounds, k.Lane, f, e).series(f)
			np.Keys[j] = nk
		}
		out.Products[i] = np
	}
	out.Endpoints = make([]SnapshotEndpoint, len(snap.Endpoints))
	for i, ep := range snap.Endpoints {
		ne := SnapshotEndpoint{Key: ep.Key, Lane: ep.Lane, Share: ep.Share}
		f := faulted.endpoint[ep.Key]
		ne.SamplesPerS, ne.ChangesPerS, ne.Fault = rateFor(bounds, ep.Lane, f, e).series(f)
		out.Endpoints[i] = ne
	}
	_, _, ruleFault := widest(bounds, true, e).series(true)
	fill := func(s SnapshotStandard) SnapshotStandard {
		ns := s
		ns.Rules = make([]SnapshotSystemRule, len(s.Rules))
		for i, r := range s.Rules {
			r.Fault = CatalogFault{}
			if r.Fires {
				r.Fault = ruleFault
			}
			ns.Rules[i] = r
		}
		return ns
	}
	out.Standards = make([]SnapshotStandard, len(snap.Standards))
	for i, s := range snap.Standards {
		out.Standards[i] = fill(s)
	}
	out.Platform = fill(snap.Platform)
	return out
}
