package labload

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/capacity/catalogread"
	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/transport"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// The lab's catalog snapshot (#3619): the capacity estimator's view of the
// lab, read from the same files the lab seeds from (the scenario's standards,
// the lab's products and their drivers, the official rules, the room rules)
// and the simulators' declared rates. How often a value faults is not the
// catalog's: it is how the fleet is driven, a Drive, so the same catalog can
// be read as the bench drove it or, later, as an install's history says.

// Drive is how a fleet of the lab's products is driven: the script that
// faults its keys, the endpoint checks it carries, and what it cannot move.
// The bench's own figures are in its report's settings and fleet.
type Drive struct {
	// CadenceS is how often a key no product reports (an endpoint check) is
	// sampled.
	CadenceS int
	// ChangeEveryS is a key's mean seconds between faults, before the hold.
	ChangeEveryS int
	// FaultHoldS is how long a fault lasts, and how long a key then holds
	// before it may move again.
	FaultHoldS int
	// FaultRate multiplies how often a key faults; 0 and 1 leave it.
	FaultRate float64
	// EndpointTransport is the transport of the endpoint a share of the
	// components carry, and EndpointShare that share.
	EndpointTransport string
	EndpointShare     float64
	// Unchurned are keys whose values move only with their faults.
	Unchurned []string
	// Undriven are component rules the script cannot fire; their keys still
	// fault.
	Undriven []string
	// Unlanded are keys the drive never lands at all.
	Unlanded []string
	// Outposts is how many outposts the install has beside its one server.
	Outposts int
}

// BenchDrive is how the standards campaign (#3618) drove the lab: its
// reports' settings (cadence_s 30, change_every_s 600, fault_hold_s 330), the
// bench's probed endpoint on one component in eight (evalbench probeEvery),
// and what its fleet says it could not move (undriven_rules).
var BenchDrive = Drive{
	CadenceS: 30, ChangeEveryS: 600, FaultHoldS: 330, FaultRate: 1,
	EndpointTransport: "icmp", EndpointShare: 1.0 / 8,
	Unchurned: []string{"filter-state", "link-state"},
	Undriven:  []string{"outlet-off", "port-link-down", "process-goroutines-growing", "process-heap-growing", "queue-forecast-high", "queue-saturating"},
	Unlanded:  []string{"queue-forecast-utilization", "queue-saturation-days"},
	Outposts:  1,
}

// CatalogSnapshot is the lab's catalog, the standards scenarioName builds,
// driven as d says.
func CatalogSnapshot(scenarioName string, d Drive) (capacity.CatalogSnapshot, error) {
	facts, err := readFacts()
	if err != nil {
		return capacity.CatalogSnapshot{}, err
	}
	loads, err := ProductLoads()
	if err != nil {
		return capacity.CatalogSnapshot{}, err
	}
	reports, err := productReports()
	if err != nil {
		return capacity.CatalogSnapshot{}, err
	}
	var snap capacity.CatalogSnapshot
	snap.ComponentRules = componentRules(facts, d, reports)
	// The drive faults a key a rule reads by its value, whether or not the
	// fault fires the rule; a key read only over time is landed steadily.
	faults := map[string]bool{}
	for _, r := range snap.ComponentRules {
		faults[r.Key] = faults[r.Key] || !r.ReadsTime
	}
	for _, p := range platformLoads(d) {
		loads[p.Product] = p
	}
	names := append(labcatalog.ProductNames(), storage.ServerProductName, storage.OutpostProductName)
	for _, name := range names {
		sp := capacity.SnapshotProduct{Name: name}
		for _, k := range loads[name].Keys {
			if slices.Contains(d.Unlanded, k.Key) {
				continue
			}
			key := capacity.SnapshotKey{Key: k.Key, Lane: facts.lane(k.Key), SamplesPerS: k.SamplesPerS, ChangesPerS: k.ChangesPerS}
			if slices.Contains(d.Unchurned, k.Key) {
				key.ChangesPerS = 0
			}
			if faults[k.Key] {
				key.Fault = d.fault(k.SamplesPerS)
			}
			sp.Keys = append(sp.Keys, key)
		}
		snap.Products = append(snap.Products, sp)
	}
	snap.Endpoints = endpoints(snap.ComponentRules, facts, d)
	snap.PlatformRules = platformRules(facts)
	for _, c := range devseed.RoomRules() {
		cr := capacity.SnapshotCalcRule{Name: c.Name}
		for _, in := range c.Inputs {
			cr.Keys = append(cr.Keys, in.Key)
		}
		snap.CalcRules = append(snap.CalcRules, cr)
	}
	if snap.Standards, err = standards(scenarioName, facts, loads, d); err != nil {
		return capacity.CatalogSnapshot{}, err
	}
	snap.Platform = capacity.SnapshotStandard{Name: "platform", Slots: []capacity.SnapshotSlot{
		{Product: storage.ServerProductName, Count: 1}, {Product: storage.OutpostProductName, Count: d.Outposts}}}
	return snap, nil
}

// platformLoads are what the platform's own components report: every key the
// server or an outpost lands on its component, sampled at the cadence and
// moving only with its faults.
func platformLoads(d Drive) []ProductLoad {
	every := 1 / float64(max(1, d.CadenceS))
	keys := func(ks []string) []KeyRate {
		out := make([]KeyRate, 0, len(ks))
		for _, k := range ks {
			out = append(out, KeyRate{Key: k, SamplesPerS: every})
		}
		return out
	}
	return []ProductLoad{
		{Product: storage.ServerProductName, Keys: keys(writerclass.ServerComponentKeys())},
		{Product: storage.OutpostProductName, Keys: keys(writerclass.OutpostComponentKeys())},
	}
}

// fault is how a key sampled samplesPerS times a second faults, on its
// sample grid: once it may move, each sample faults it one time in
// ChangeEvery's samples; the fault is held FaultHold, to the next sample, and
// the key then holds FaultHold more, to the next sample, before it may move
// again. Its healthy changes come only on the samples it may move on.
func (d Drive) fault(samplesPerS float64) capacity.CatalogFault {
	every := d.CadenceS
	if samplesPerS > 0 {
		every = max(1, int(math.Round(1/samplesPerS)))
	}
	every = max(1, every)
	span := max(1, d.ChangeEveryS/every)
	if d.FaultRate > 0 && d.FaultRate != 1 {
		span = max(1, int(math.Round(float64(span)/d.FaultRate)))
	}
	hold := float64((d.FaultHoldS + every - 1) / every * every)
	return capacity.CatalogFault{PerS: 1 / (2*hold + float64((span-1)*every)), DurationS: hold, QuietS: hold}
}

// componentRules are the official event rules that ship on, each firing on
// a fault of its key unless it reads a window, a variable or more of the
// sample than its value, or the drive cannot fire it. Each is bound where the
// seed binds an official rule (storage.BindOfficialEventRules): a rule on a
// key a transport's probe lands to every such transport, any other to every
// product of the snapshot that reports its key.
func componentRules(f facts, d Drive, reports map[string]func(string) bool) []capacity.SnapshotComponentRule {
	names := make([]string, 0, len(reports))
	for name := range reports {
		names = append(names, name)
	}
	slices.Sort(names)
	var out []capacity.SnapshotComponentRule
	for _, r := range f.EventRules {
		if r.Disabled {
			continue
		}
		cr := catalogread.ComponentRule(catalogread.ComponentRuleText{
			Name: r.Name, Key: r.SampleKey, Fire: r.Fire, Clear: r.Clear,
			FireSustainS: seconds(r.FireSustain), ClearSustainS: seconds(r.ClearSustain),
			Windowed: r.SampleWindow != "", Effect: f.effect(r.Severity),
		})
		cr.Fires = cr.Fires && !slices.Contains(d.Undriven, r.Name)
		if probing := transport.Probing(r.SampleKey); len(probing) > 0 {
			cr.Transports = slices.Sorted(slices.Values(probing))
		} else {
			for _, name := range names {
				if reports[name](r.SampleKey) {
					cr.Products = append(cr.Products, name)
				}
			}
		}
		out = append(out, cr)
	}
	return out
}

// productReports is, for each product of the snapshot, whether its
// components report a key as the seed reads it when it binds an official
// rule (storage's reportedBySQL): a key of its contract, a key its driver's
// polls or listeners emit (or an instance of one, key[...]), heard-age-ratio
// for a driver that only receives pushes and expects them, and
// listed-by-service, which every product may carry. The platform's products
// report the keys the platform lands on them.
func productReports() (map[string]func(string) bool, error) {
	out := map[string]func(string) bool{}
	keysOf := func(keys, emitted []string) func(string) bool {
		return func(k string) bool {
			return k == writerclass.ListedByService || slices.Contains(keys, k) ||
				slices.ContainsFunc(emitted, func(e string) bool { return e == k || strings.HasPrefix(e, k+"[") })
		}
	}
	out[storage.ServerProductName] = keysOf(writerclass.ServerComponentKeys(), nil)
	out[storage.OutpostProductName] = keysOf(writerclass.OutpostComponentKeys(), nil)
	for _, p := range labcatalog.Products() {
		var keys, emitted []string
		for _, pp := range p.Properties {
			keys = append(keys, pp.Name)
		}
		if p.Driver != "" {
			spec, err := labcatalog.DriverSpec(p.Driver)
			if err != nil {
				return nil, err
			}
			for _, poll := range spec.Polls {
				for _, e := range poll.Emits {
					emitted = append(emitted, e.Name)
				}
			}
			for _, l := range spec.Listeners {
				for _, e := range l.Emits {
					emitted = append(emitted, e.Name)
				}
			}
			if spec.Transport == "" && slices.ContainsFunc(spec.Provides, func(pr driver.Provide) bool { return pr.ExpectEvery != "" }) {
				keys = append(keys, writerclass.HeardAgeRatio)
			}
		}
		out[p.Name] = keysOf(keys, emitted)
	}
	return out, nil
}

// endpoints are the keys the drive's endpoint transport probes that a rule
// bound to that transport reads: sampled at the cadence, never moving but for their faults.
func endpoints(rs []capacity.SnapshotComponentRule, f facts, d Drive) []capacity.SnapshotEndpoint {
	if d.EndpointShare <= 0 {
		return nil
	}
	var probes []string
	for _, t := range transport.All() {
		if t.Name == d.EndpointTransport {
			probes = t.ProbeKeys
		}
	}
	var out []capacity.SnapshotEndpoint
	for _, key := range probes {
		faults, read := false, false
		for _, r := range rs {
			if r.Key == key && slices.Contains(r.Transports, d.EndpointTransport) {
				read, faults = true, faults || !r.ReadsTime
			}
		}
		if !read {
			continue
		}
		e := capacity.SnapshotEndpoint{Key: key, Lane: f.lane(key), Share: d.EndpointShare, SamplesPerS: 1 / float64(max(1, d.CadenceS))}
		if faults {
			e.Fault = d.fault(e.SamplesPerS)
		}
		out = append(out, e)
	}
	return out
}

// platformRules are the official system event rules, each with the effect of
// the components' alarms it fires on, none for one that reads no component's.
func platformRules(f facts) []capacity.SnapshotPlatformRule {
	out := make([]capacity.SnapshotPlatformRule, 0, len(f.SystemEventRules))
	for _, r := range f.SystemEventRules {
		out = append(out, catalogread.PlatformRule(r.Name, r.Fire))
	}
	return out
}

// standards are the standards the scenario builds: each one's slots as its
// first planned system fills them, its quorums and rules from its template.
// A rule of the no-picture shape on a slot that expects an input moves its
// keys together and faults as the drive faults its members' fastest key.
func standards(scenarioName string, f facts, loads map[string]ProductLoad, d Drive) ([]capacity.SnapshotStandard, error) {
	m, err := scenario.Shipped(scenarioName)
	if err != nil {
		return nil, err
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		return nil, err
	}
	systems, err := firstSystems(m, cat)
	if err != nil {
		return nil, err
	}
	var out []capacity.SnapshotStandard
	for _, ms := range m.Standards {
		name := ms.Name.Name
		sys, ok := systems[name]
		if !ok {
			continue
		}
		tmpl, ok := cat.Standard(name)
		if !ok {
			return nil, fmt.Errorf("labload: standard %s has no template", name)
		}
		quorum, expected := map[string]int{}, map[string]string{}
		var slotNames []string
		for _, sl := range tmpl.Slots {
			quorum[sl.Name], expected[sl.Name] = sl.Quorate(), sl.ExpectedInput
			slotNames = append(slotNames, sl.Name)
		}
		st := capacity.SnapshotStandard{Name: name}
		products := map[string][]string{} // slot -> products in it
		for _, fill := range sys.Slots {
			q, ok := quorum[fill.Slot]
			if fill.Member || !ok {
				q = 0
			}
			slot := fill.Slot
			if fill.Member {
				slot = ""
			}
			st.Slots = append(st.Slots, capacity.SnapshotSlot{Name: slot, Product: fill.Product, Count: fill.Count, Quorum: q})
			products[fill.Slot] = append(products[fill.Slot], fill.Product)
		}
		spec := rules.StandardEnvSpec{Slots: slotNames, Property: f.propertyType, Metric: f.isMetric}
		for _, r := range tmpl.Rules {
			clear := ""
			if r.ClearCriteria != nil {
				clear = r.ClearCriteria.Expr
			}
			sr, err := catalogread.StandardRule(spec, r.Name, r.FireCriteria.Expr, clear, seconds(r.FireSustain), seconds(r.ClearSustain),
				func(slot string) string { return expected[slot] })
			if err != nil {
				return nil, fmt.Errorf("labload: standard %s rule %s: %w", name, r.Name, err)
			}
			if sr.Fires {
				sr.Fault = d.fault(fastestSamples(products[sr.Reads[0].Slot], loads))
			}
			st.Rules = append(st.Rules, sr)
		}
		out = append(out, st)
	}
	return out, nil
}

// fastestSamples is how often the fastest-changing picture key of the
// products is sampled.
func fastestSamples(products []string, loads map[string]ProductLoad) float64 {
	var fastest KeyRate
	for _, p := range products {
		for _, k := range loads[p].Keys {
			if catalogread.IsPictureKey(k.Key) && k.ChangesPerS > fastest.ChangesPerS {
				fastest = k
			}
		}
	}
	return fastest.SamplesPerS
}

// firstSystems are each standard's first planned system, from the smallest
// plan of the scenario holding one.
func firstSystems(m *scenario.Manifest, cat scenario.Catalog) (map[string]scenario.SystemPlan, error) {
	out := map[string]scenario.SystemPlan{}
	for _, size := range []int{50, 250, 1000, 10000} {
		if size < scenario.MinSystems(m) {
			continue
		}
		p, err := scenario.Resolve(m, cat, size)
		if err != nil {
			return nil, err
		}
		for _, site := range p.Sites {
			for _, sys := range site.Systems {
				if _, ok := out[sys.Standard]; !ok {
					out[sys.Standard] = sys
				}
			}
		}
		if len(out) == len(m.Standards) {
			break
		}
	}
	return out, nil
}

func seconds(s string) float64 {
	if s == "" {
		return 0
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0
	}
	return d.Seconds()
}

// facts are the seed's rendered facts the snapshot reads: the key types,
// the severity levels and the official rules.
type facts struct {
	PropertyTypes []struct {
		Name     string `json:"name"`
		DataType string `json:"data_type"`
	} `json:"property_types"`
	MetricTypes []struct {
		Name string `json:"name"`
	} `json:"metric_types"`
	SeverityLevels []struct {
		Name         string `json:"name"`
		HealthEffect string `json:"health_effect"`
	} `json:"severity_levels"`
	EventRules []struct {
		Name         string `json:"name"`
		SampleKey    string `json:"sample_key"`
		Fire         string `json:"fire"`
		Clear        string `json:"clear"`
		FireSustain  string `json:"fire_sustain"`
		ClearSustain string `json:"clear_sustain"`
		SampleWindow string `json:"sample_window"`
		Disabled     bool   `json:"disabled"`
		Severity     string `json:"severity"`
	} `json:"event_rules"`
	SystemEventRules []struct {
		Name string `json:"name"`
		Fire string `json:"fire"`
	} `json:"system_event_rules"`
	props   map[string]string
	metrics map[string]bool
}

func readFacts() (facts, error) {
	b, err := seed.FactsJSON()
	if err != nil {
		return facts{}, err
	}
	var f facts
	if err := json.Unmarshal(b, &f); err != nil {
		return facts{}, fmt.Errorf("labload: read the seed facts: %w", err)
	}
	f.props, f.metrics = map[string]string{}, map[string]bool{}
	for _, p := range f.PropertyTypes {
		f.props[p.Name] = p.DataType
	}
	for _, p := range labcatalog.PropertyTypes() {
		if _, ok := f.props[p.Name]; !ok {
			f.props[p.Name] = p.DataType
		}
	}
	for _, m := range f.MetricTypes {
		f.metrics[m.Name] = true
	}
	return f, nil
}

func (f facts) propertyType(key string) (string, bool) {
	dt, ok := f.props[key]
	return dt, ok
}

func (f facts) isMetric(key string) bool { return f.metrics[key] }

// lane is a key's lane: a metric's, else a property's.
func (f facts) lane(key string) string {
	_, prop := f.props[key]
	return catalogread.Lane(prop, f.metrics[key])
}

// effect is the health a severity's alarm moves its component to, empty for
// none.
func (f facts) effect(severity string) string {
	for _, l := range f.SeverityLevels {
		if l.Name == severity && l.HealthEffect != "none" {
			return l.HealthEffect
		}
	}
	return ""
}
