// Package labload reads what the lab's products report (#3618): for each
// product of the lab's catalog, how often its driver polls each key and how
// often its simulator changes a value or lands an event line. The bench drives
// each device of a fleet of one standard at these rates, so the fleet reports
// what the real products do and not a made-up cadence. Nothing here is
// written by hand per product: the rates are read from the driver specs and
// the simulators' behaviors.
package labload

import (
	"slices"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	"github.com/hyperscaleav/omniglass/sim/component"
)

// Scenario is the scenario whose standards the bench runs a fleet of: the
// university, whose standards the reference set is drawn from.
const Scenario = "university"

// References are the lab standards the bench measures to fit the model,
// smallest first: the digital sign, the classroom in its three sizes, the
// active-learning room and the lecture hall. Each is named as the variant it
// is (scenario.Manifest.StandardRef).
var References = []string{"digital-sign/ds55", "classroom/small", "classroom/medium", "classroom/large", "training-room", "auditorium/lecture-hall"}

// HeldBack is the standard the bench measures the same way but never fits
// the model with: it is the check on a model fitted to References.
const HeldBack = "divisible-conference"

// KeyRate is one key a product reports: how many samples a second and how
// many of them carry a new value.
type KeyRate struct {
	Key         string  `json:"key"`
	SamplesPerS float64 `json:"samples_per_s"`
	ChangesPerS float64 `json:"changes_per_s"`
}

// ProductLoad is what one product reports: its keys and its event lines.
type ProductLoad struct {
	Product        string    `json:"product"`
	Keys           []KeyRate `json:"keys"`
	EventLinesPerS float64   `json:"event_lines_per_s"`
}

// ProductLoads are what each lab product reports, by its name. A product's
// samples come from its driver's polls (each poll samples each key it emits
// once). Its changes are what its simulator does, spread over its keys by
// their share of its samples, no key changing more often than it is sampled;
// a product with no simulator never changes.
func ProductLoads() (map[string]ProductLoad, error) {
	changes, lines := simRates()
	out := map[string]ProductLoad{}
	for _, p := range labcatalog.Products() {
		var keys []KeyRate
		if p.Driver != "" {
			sp, err := labcatalog.DriverSpec(p.Driver)
			if err != nil {
				return nil, err
			}
			keys = pollRates(sp.Polls)
		}
		out[p.Name] = ProductLoad{Product: p.Name, Keys: spreadChanges(keys, changes[p.Name]), EventLinesPerS: lines[p.Name]}
	}
	return out, nil
}

// pollRates are the keys polls report, each a sample per poll, in the order
// first reported; a key two polls report sums. An emit that is an event or a
// log line is not a key, and a static instance, name[instance], is its key.
func pollRates(polls []driver.Poll) []KeyRate {
	by := map[string]float64{}
	var order []string
	for _, p := range polls {
		every := p.Schedule.Interval().Seconds()
		if every <= 0 {
			continue
		}
		for _, e := range p.Emits {
			if e.Name == "" || e.Log != nil || e.Message != nil {
				continue
			}
			k, _, _ := strings.Cut(e.Name, "[")
			if _, ok := by[k]; !ok {
				order = append(order, k)
			}
			by[k] += 1 / every
		}
	}
	out := make([]KeyRate, 0, len(order))
	for _, k := range order {
		out = append(out, KeyRate{Key: k, SamplesPerS: by[k]})
	}
	return out
}

// spreadChanges spreads a product's changes a second over its keys by their
// share of its samples, no key changing more often than it is sampled.
func spreadChanges(keys []KeyRate, changesPerS float64) []KeyRate {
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

// simRates are each simulated product's value changes a second (every state
// path its behaviors write, once an interval) and event lines a second (every
// behavior that emits, once an interval).
func simRates() (changes, lines map[string]float64) {
	changes, lines = map[string]float64{}, map[string]float64{}
	for _, f := range component.Families() {
		var ch, ln float64
		for _, t := range f.Ticks {
			s := t.Interval.Seconds()
			if s <= 0 {
				continue
			}
			ch += float64(len(t.Writes)) / s
			if t.Emit != nil {
				ln += 1 / s
			}
		}
		for _, m := range f.Models {
			changes[m.Product] += ch
			lines[m.Product] += ln
		}
	}
	return changes, lines
}
