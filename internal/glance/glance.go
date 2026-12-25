// Package glance picks an owner's values worth seeing first (#3069): the
// values whose producing driver stars their key. The star rides each value's
// origin (valueorigin.Origin.Star), worked out from the sample's provenance,
// so a value fanned out by a managing component is starred by the managing component's driver on the
// owner it landed on, and no reader needs the driver catalog or the endpoint
// list to know which values those are.
//
// It also says which component an owner is (#4039, Identify): the values its
// drivers list as identity, which the first lines of its page show.
//
// The package is pure: the views tier hands it an owner's effective reads and
// takes back the starred subset, in a fixed order.
package glance

import (
	"cmp"
	"slices"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/valueorigin"
)

// Key is one starred key an owner holds: its lane, and how often the
// producing driver polls it (0 when no scheduled poll does), which a reader
// judges staleness against.
type Key struct {
	Key   string
	Lane  string // "property" or "metric"
	Every time.Duration
}

// Glance is an owner's starred keys in order, and the rows of the owner's
// reads that hold them.
type Glance struct {
	Keys       []Key
	Properties []storage.EffectiveProperty
	Metrics    []storage.EffectiveMetric
	Instances  []storage.KeyInstances
}

// place is where a starred key sits: its first driver by name, then its
// place in that driver's stars.
type place struct {
	driver string
	star   int
	lane   string
	every  time.Duration
}

// pick folds one origin into a key's place: the lowest driver, and the
// fastest cadence among the starring ones.
func pick(at map[string]*place, order *[]string, key, lane string, o valueorigin.Origin) {
	if o.Star <= 0 {
		return
	}
	p, ok := at[key]
	// An origin restricted from the caller names no driver: it sorts by the
	// name of the component it came through, which the caller may see.
	drv := o.Driver
	if o.Restricted {
		drv = o.Upstream
	}
	if !ok {
		at[key] = &place{driver: drv, star: o.Star, lane: lane, every: o.Every}
		*order = append(*order, key)
		return
	}
	if drv < p.driver || (drv == p.driver && o.Star < p.star) {
		p.driver, p.star = drv, o.Star
	}
	if o.Every > 0 && (p.every == 0 || o.Every < p.every) {
		p.every = o.Every
	}
}

// Select is the owner's glance, read from origins already redacted for the
// caller (a restricted one names its managing component and no driver or cadence): every key some value of which its producing
// driver stars (a row's standing value, an observed reading, any observer's,
// any instance's, any table row's), ordered by driver name then star, each
// key once.
func Select(props []storage.EffectiveProperty, metrics []storage.EffectiveMetric, instances []storage.KeyInstances) Glance {
	at := map[string]*place{}
	var seen []string
	for _, p := range props {
		pick(at, &seen, p.PropertyTypeName, "property", p.ValueOrigin)
		if r := p.Reconciliation; r != nil {
			pick(at, &seen, p.PropertyTypeName, "property", r.IsOrigin)
			for _, o := range r.Observers {
				pick(at, &seen, p.PropertyTypeName, "property", o.ValueOrigin)
			}
		}
	}
	for _, m := range metrics {
		pick(at, &seen, m.MetricTypeName, "metric", m.ValueOrigin)
		for _, i := range m.Instances {
			pick(at, &seen, m.MetricTypeName, "metric", i.ValueOrigin)
		}
		for _, o := range m.Observers {
			pick(at, &seen, m.MetricTypeName, "metric", o.ValueOrigin)
		}
	}
	for _, k := range instances {
		for _, i := range k.Instances {
			pick(at, &seen, k.Key, k.Lane, i.ValueOrigin)
		}
	}
	slices.SortStableFunc(seen, func(a, b string) int {
		pa, pb := at[a], at[b]
		return cmp.Or(cmp.Compare(pa.driver, pb.driver), cmp.Compare(pa.star, pb.star))
	})
	g := Glance{Keys: make([]Key, 0, len(seen))}
	rank := map[string]int{}
	for i, k := range seen {
		g.Keys = append(g.Keys, Key{Key: k, Lane: at[k].lane, Every: at[k].every})
		rank[k] = i
	}
	starred := func(key string) bool { _, ok := rank[key]; return ok }
	for _, p := range props {
		if starred(p.PropertyTypeName) {
			g.Properties = append(g.Properties, p)
		}
	}
	for _, m := range metrics {
		if starred(m.MetricTypeName) {
			g.Metrics = append(g.Metrics, m)
		}
	}
	for _, k := range instances {
		if starred(k.Key) {
			g.Instances = append(g.Instances, k)
		}
	}
	slices.SortStableFunc(g.Properties, func(a, b storage.EffectiveProperty) int {
		return cmp.Compare(rank[a.PropertyTypeName], rank[b.PropertyTypeName])
	})
	slices.SortStableFunc(g.Metrics, func(a, b storage.EffectiveMetric) int {
		return cmp.Compare(rank[a.MetricTypeName], rank[b.MetricTypeName])
	})
	return g
}
