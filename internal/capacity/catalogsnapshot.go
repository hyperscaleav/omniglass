package capacity

import "slices"

// The catalog snapshot (#3619): what an install's catalog says about its
// standards, as plain values, and the one step that turns it into the
// CatalogStandard the estimator reads. A lab fills the snapshot from its
// catalog files and its simulators' declared rates; an install fills the same
// struct from its database, and its rates from what it measured. Nothing here
// knows where a figure came from.
//
// Pure: no I/O, no clock.

// The health a rule's alarm moves its component to, as a severity level
// names it.
const (
	EffectOutage   = "outage"
	EffectDegraded = "degraded"
)

// CatalogSnapshot is a catalog as the estimator needs it.
type CatalogSnapshot struct {
	Products  []SnapshotProduct
	Standards []SnapshotStandard
	// ComponentRules bind to every component of a product they are bound to
	// that reports their key, and, when they are bound to a transport, to
	// every component that carries an endpoint check of their key.
	ComponentRules []SnapshotComponentRule
	// CalcRules are the system calc rules, bound to every standard: each
	// reads its keys on every member in a slot that reports them.
	CalcRules []SnapshotCalcRule
	// PlatformRules are the platform's own system rules, bound to every
	// system, reading its members' alarms.
	PlatformRules []SnapshotPlatformRule
	// Endpoints are the keys an endpoint check lands on the components it
	// reaches.
	Endpoints []SnapshotEndpoint
	// Platform is the install's own system: the server and outpost
	// components the platform lands its keys on, in no slot. Its work is the
	// install's once, however many systems it holds.
	Platform SnapshotStandard
}

// SnapshotKey is one key a product reports and how its values move: how
// often it is sampled, how often a sample carries a new value while it is up,
// and how it faults.
type SnapshotKey struct {
	Key         string
	Lane        string
	SamplesPerS float64
	ChangesPerS float64
	Fault       CatalogFault
}

// SnapshotProduct is a product and the keys it reports.
type SnapshotProduct struct {
	Name string
	Keys []SnapshotKey
}

// SnapshotSlot is a slot of a standard: the product that fills it, how many
// of it, and how many the system needs.
type SnapshotSlot struct {
	Name    string
	Product string
	Count   int
	Quorum  int
}

// SnapshotStandard is a standard: its slots and its own rules.
type SnapshotStandard struct {
	Name  string
	Slots []SnapshotSlot
	Rules []SnapshotSystemRule
}

// SnapshotComponentRule is a component event rule.
type SnapshotComponentRule struct {
	Name string
	Key  string
	// FireSustainS and ClearSustainS are how long a fire or a clear must hold.
	FireSustainS, ClearSustainS float64
	// ReadsTime is true when it reads a window, an age or a variable.
	ReadsTime bool
	// Fires is true when a fault of its key fires it.
	Fires bool
	// Effect is the health its alarm moves its component to (EffectOutage,
	// EffectDegraded), empty for none.
	Effect string
	// Products are the products it is bound to and switched on for: a member
	// of one of them that reports its key carries it. None binds it to no
	// product. A rule bound with different overrides on two products is two
	// entries of one name, each with its own products.
	Products []string
	// Transports are the transports it is bound to and switched on for: a
	// member that carries an endpoint check of its key carries it. None binds
	// it to no endpoint.
	Transports []string
}

// SnapshotSystemRule is a standard's own system event rule.
type SnapshotSystemRule struct {
	Name  string
	Reads []CatalogRead
	// FireSustainS and ClearSustainS are as a component rule's.
	FireSustainS, ClearSustainS float64
	// Fires and Fault say how often it fires on each fill.
	Fires bool
	Fault CatalogFault
	// Together is true when the keys it reads move as one: every key that any
	// such rule of the standard reads changes at the same moments, at the
	// fastest of their rates, and faults when the rule does.
	Together bool
}

// SnapshotCalcRule is a system calc rule.
type SnapshotCalcRule struct {
	Name           string
	Keys           []string
	Window         bool
	UnchangedShare float64
}

// SnapshotPlatformRule is one of the platform's system rules: Alarm is the
// effect of the member alarms it fires on, empty for a rule that reads none.
type SnapshotPlatformRule struct {
	Name  string
	Alarm string
}

// SnapshotEndpoint is a key an endpoint check lands: Share is the share of
// components that carry the endpoint, and the rest is how its values move
// where it is carried.
type SnapshotEndpoint struct {
	Key         string
	Lane        string
	Share       float64
	SamplesPerS float64
	ChangesPerS float64
	Fault       CatalogFault
}

// togetherLabel names the one movement of a standard's keys that move
// together.
const togetherLabel = "together"

// BuildCatalogStandards turns a snapshot into one CatalogStandard per
// standard, by name.
//
//   - A slot of Count components is Count members (in no slot when it has no
//     name), each reporting its product's keys and carrying every component
//     rule bound to its product that reads one of them.
//   - A component rule bound to a transport binds to every member that
//     carries an endpoint check of its key.
//   - An endpoint check reaches a share of the components. Each member
//     carries it with its rates and faults scaled by that share, so its work,
//     and the alarms it moves, are that share of a whole endpoint's: exact in
//     expectation where who carries one is independent of who else does.
//   - Every calc rule and every platform rule binds to every standard.
//   - Keys that a standard's Together rules read are one movement, at the
//     fastest rate among them, faulting as the first such rule does.
func BuildCatalogStandards(snap CatalogSnapshot) map[string]CatalogStandard {
	products := make(map[string]SnapshotProduct, len(snap.Products))
	for _, p := range snap.Products {
		products[p.Name] = p
	}
	out := make(map[string]CatalogStandard, len(snap.Standards))
	for _, s := range snap.Standards {
		out[s.Name] = buildStandard(s, products, snap)
	}
	return out
}

// BuildPlatformStandard is the install's own system as the estimator reads
// it: its work is the install's, once, not each system's.
func BuildPlatformStandard(snap CatalogSnapshot) CatalogStandard {
	products := make(map[string]SnapshotProduct, len(snap.Products))
	for _, p := range snap.Products {
		products[p.Name] = p
	}
	return buildStandard(snap.Platform, products, snap)
}

func buildStandard(s SnapshotStandard, products map[string]SnapshotProduct, snap CatalogSnapshot) CatalogStandard {
	var st CatalogStandard
	for _, sl := range s.Slots {
		if sl.Name != "" {
			st.Slots = append(st.Slots, CatalogSlot{Name: sl.Name, Quorum: sl.Quorum})
		}
		for range sl.Count {
			st.Members = append(st.Members, buildMember(sl.Name, products[sl.Product], snap))
		}
	}
	moveTogether(&st, s.Rules)
	for _, r := range s.Rules {
		st.SystemRules = append(st.SystemRules, CatalogSystemRule{Reads: r.Reads, FireSustainS: r.FireSustainS,
			ClearSustainS: r.ClearSustainS, Fires: r.Fires, Fault: r.Fault})
	}
	for _, r := range snap.PlatformRules {
		st.SystemRules = append(st.SystemRules, CatalogSystemRule{Alarm: r.Alarm})
	}
	for _, c := range snap.CalcRules {
		st.SystemCalc = append(st.SystemCalc, CatalogCalc{Keys: c.Keys, Window: c.Window, UnchangedShare: c.UnchangedShare})
	}
	return st
}

// buildMember is one component of product p in slot: its product's keys and
// the endpoint checks it carries at their share, and the component rules
// bound to any of them (bindsMember).
func buildMember(slot string, p SnapshotProduct, snap CatalogSnapshot) CatalogMember {
	m := CatalogMember{Slot: slot}
	for _, k := range p.Keys {
		m.Series = append(m.Series, CatalogSeries{Key: k.Key, Lane: k.Lane, SamplesPerS: k.SamplesPerS, ChangesPerS: k.ChangesPerS, Fault: k.Fault})
	}
	for _, e := range snap.Endpoints {
		f := e.Fault
		f.PerS *= e.Share
		m.Series = append(m.Series, CatalogSeries{Key: e.Key, Lane: e.Lane, SamplesPerS: e.SamplesPerS * e.Share,
			ChangesPerS: e.ChangesPerS * e.Share, Fault: f})
	}
	for _, r := range snap.ComponentRules {
		if !bindsMember(r, p, snap.Endpoints) {
			continue
		}
		m.Rules = append(m.Rules, CatalogComponentRule{Key: r.Key, FireSustainS: r.FireSustainS, ClearSustainS: r.ClearSustainS,
			ReadsTime: r.ReadsTime, Fires: r.Fires, Effect: r.Effect})
	}
	return m
}

// bindsMember is whether a component of product p carries r: r is bound to
// p and p reports its key, or r is bound to a transport and an endpoint check
// lands its key. A member carries a rule once, however it is bound.
func bindsMember(r SnapshotComponentRule, p SnapshotProduct, endpoints []SnapshotEndpoint) bool {
	if slices.Contains(r.Products, p.Name) && slices.ContainsFunc(p.Keys, func(k SnapshotKey) bool { return k.Key == r.Key }) {
		return true
	}
	return len(r.Transports) > 0 && slices.ContainsFunc(endpoints, func(e SnapshotEndpoint) bool { return e.Key == r.Key })
}

// moveTogether labels the series that the Together rules read as one
// movement, each at the fastest rate among them and the first rule's fault.
func moveTogether(st *CatalogStandard, rules []SnapshotSystemRule) {
	type at struct{ m, s int }
	var group []at
	var fault CatalogFault
	first := true
	for _, r := range rules {
		if !r.Together {
			continue
		}
		if first {
			fault, first = r.Fault, false
		}
		for _, rd := range r.Reads {
			for mi, m := range st.Members {
				if m.Slot != rd.Slot {
					continue
				}
				for si, s := range m.Series {
					if s.Key == rd.Key && s.Together == "" {
						st.Members[mi].Series[si].Together = togetherLabel
						group = append(group, at{mi, si})
					}
				}
			}
		}
	}
	if len(group) == 0 {
		return
	}
	fastest := st.Members[group[0].m].Series[group[0].s]
	for _, g := range group[1:] {
		if s := st.Members[g.m].Series[g.s]; s.ChangesPerS > fastest.ChangesPerS {
			fastest = s
		}
	}
	for _, g := range group {
		s := &st.Members[g.m].Series[g.s]
		s.SamplesPerS, s.ChangesPerS, s.Fault = fastest.SamplesPerS, fastest.ChangesPerS, fault
	}
}
