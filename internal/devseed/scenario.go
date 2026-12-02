package devseed

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A scenario is a named fleet `seed-dev --scenario` can stand up, so a
// throwaway stack can come up as the situation a test or an exploratory run
// needs (#964): a fresh install, the example fleet, that fleet in trouble, or
// that fleet at enterprise size. Every scenario other than the fresh install is
// the example fleet plus a pure expansion of it, never a second hand-written
// fixture: the expansions read the products, standards, slots and location
// types off the fixture itself, so they cannot drift from the boot seed or name
// a location type in code (location types are customer data).

// Scenario is one named fleet.
type Scenario struct {
	Name    string
	Summary string
	// Empty seeds nothing beyond what migrate and the boot seed already
	// installed: the first run of a fresh install.
	Empty  bool
	expand func(Doc) Doc
}

// LargeFleet is the large scenario's shape: the example fleet's self-contained
// rooms, copied under that many replica sites, that many times each.
var LargeFleet = ReplicaParams{Sites: 5, RoomCopies: 6}

// DegradedEvery is the degraded scenario's density: an alarm on every n-th
// component that has none.
const DegradedEvery = 3

// StormFloor is the fewest open alarms the storm scenario carries (#2333): the
// alarm queue's scale check reads a fleet of at least this many.
const StormFloor = 150

var scenarios = []Scenario{
	{Name: "dev", Summary: "the example fleet a lab comes up with"},
	{Name: "empty", Summary: "nothing beyond the boot seed: a fresh install's first run", Empty: true},
	{
		Name:    "degraded",
		Summary: "the example fleet with an open alarm on one in every " + strconv.Itoa(DegradedEvery) + " components (beside the simulator, only on components it does not serve)",
		expand: func(d Doc) Doc {
			return Degrade(d, DegradedEvery, shippedProductTypes(), seed.ShippedComponentTypeParents())
		},
	},
	{
		Name: "storm",
		Summary: fmt.Sprintf("the large fleet with an open alarm on one in every %d components: an alarm storm of %d or more, for the alarm queue's scale checks",
			DegradedEvery, StormFloor),
		expand: func(d Doc) Doc {
			return Degrade(Replicate(d, LargeFleet), DegradedEvery, shippedProductTypes(), seed.ShippedComponentTypeParents())
		},
	},
	{
		Name: "large",
		Summary: fmt.Sprintf("the example fleet plus its self-contained rooms copied %d times under each of %d replica sites (only the example fleet is simulated)",
			LargeFleet.RoomCopies, LargeFleet.Sites),
		expand: func(d Doc) Doc { return Replicate(d, LargeFleet) },
	},
}

// Scenarios lists every scenario, the default first.
func Scenarios() []Scenario {
	out := make([]Scenario, len(scenarios))
	copy(out, scenarios)
	return out
}

// LookupScenario finds a scenario by name; an unknown name is refused with the
// names that exist, so the error is the help.
func LookupScenario(name string) (Scenario, error) {
	names := make([]string, 0, len(scenarios))
	for _, s := range scenarios {
		if s.Name == name {
			return s, nil
		}
		names = append(names, s.Name)
	}
	return Scenario{}, fmt.Errorf("devseed: unknown scenario %q (known: %s)", name, strings.Join(names, ", "))
}

// Doc is the fixture this scenario seeds: empty for the fresh install, else the
// example fleet run through the scenario's expansion.
func (s Scenario) Doc() (Doc, error) {
	if s.Empty {
		return Doc{}, nil
	}
	doc, err := Fixtures()
	if err != nil {
		return Doc{}, err
	}
	if s.expand != nil {
		doc = s.expand(doc)
	}
	return doc, nil
}

// RunScenario seeds one scenario idempotently. The expansions only append rows
// to the example fleet, so everything Run seeds around the fixture (the worked
// telemetry, the reachability demo, the maps) lands exactly as it does for dev.
func RunScenario(ctx context.Context, gw storage.Gateway, actorID string, s Scenario, opts Options) error {
	if s.Empty {
		return nil
	}
	doc, err := s.Doc()
	if err != nil {
		return err
	}
	return runDoc(ctx, gw, actorID, doc, opts)
}

// ReplicaParams sizes a Replicate.
type ReplicaParams struct {
	Sites      int
	RoomCopies int
}

// Replicate returns base plus copies of its self-contained rooms: under each of
// p.Sites replica sites (a copy of every location above a template room, each
// renamed for its site), p.RoomCopies copies of every template room with its
// components, systems, memberships and staffing. Copied names carry the site
// and copy number, so every location name stays fleet-unique (the seed finds an
// existing location by bare name). Components and systems stay nameless when
// the template's are, so the platform mints their names exactly as it does for
// the example fleet. Pure: the same base and params give the same document.
func Replicate(base Doc, p ReplicaParams) Doc {
	out := base
	out.Locations = append([]Location(nil), base.Locations...)
	out.Components = append([]Component(nil), base.Components...)
	out.Systems = append([]System(nil), base.Systems...)
	out.Members = append([]Member(nil), base.Members...)
	out.SlotAssignments = append([]SlotAssignment(nil), base.SlotAssignments...)
	out.ComponentDependencies = append([]ComponentDependency(nil), base.ComponentDependencies...)

	rooms := selfContainedRooms(base)
	if len(rooms) == 0 || p.Sites <= 0 || p.RoomCopies <= 0 {
		return out
	}
	isRoom := map[string]bool{}
	for _, r := range rooms {
		isRoom[r] = true
	}
	parent := map[string]string{}
	for _, l := range base.Locations {
		parent[l.Key] = l.Parent
	}
	above := map[string]bool{}
	for _, r := range rooms {
		for k := parent[r]; k != ""; k = parent[k] {
			above[k] = true
		}
	}
	sysAt := map[string]string{}
	for _, s := range base.Systems {
		sysAt[s.Key] = s.Location
	}
	compAt := map[string]string{}
	for _, c := range base.Components {
		compAt[c.Key] = c.Location
	}

	for site := 1; site <= p.Sites; site++ {
		tag := fmt.Sprintf("s%03d", site)
		siteKey := func(k string) string { return tag + "/" + k }
		for _, l := range base.Locations {
			if !above[l.Key] {
				continue
			}
			c := l
			c.Key, c.Name, c.Label = siteKey(l.Key), l.Name+"-"+tag, suffixLabel(l.Label, strconv.Itoa(site))
			if l.Parent != "" {
				c.Parent = siteKey(l.Parent)
			}
			out.Locations = append(out.Locations, c)
		}
		for _, l := range base.Locations {
			if !isRoom[l.Key] {
				continue
			}
			for n := 1; n <= p.RoomCopies; n++ {
				num := strconv.Itoa(n)
				copyKey := func(k string) string { return tag + "/" + num + "/" + k }
				room := l
				room.Key, room.Name, room.Label = copyKey(l.Key), l.Name+"-"+tag+"-"+num, suffixLabel(l.Label, num)
				if l.Parent != "" {
					room.Parent = siteKey(l.Parent)
				}
				out.Locations = append(out.Locations, room)
				for _, c := range base.Components {
					if c.Location != l.Key {
						continue
					}
					cc := c
					cc.Key, cc.Location = copyKey(c.Key), room.Key
					if c.Name != "" {
						cc.Name = c.Name + "-" + tag + "-" + num
					}
					out.Components = append(out.Components, cc)
				}
				for _, s := range base.Systems {
					if s.Location != l.Key {
						continue
					}
					sc := s
					sc.Key, sc.Location = copyKey(s.Key), room.Key
					if s.Name != "" {
						sc.Name = s.Name + "-" + tag + "-" + num
					}
					out.Systems = append(out.Systems, sc)
				}
				for _, m := range base.Members {
					if sysAt[m.System] == l.Key {
						out.Members = append(out.Members, Member{System: copyKey(m.System), Component: copyKey(m.Component)})
					}
				}
				for _, ra := range base.SlotAssignments {
					if sysAt[ra.System] == l.Key {
						out.SlotAssignments = append(out.SlotAssignments, SlotAssignment{System: copyKey(ra.System), Slot: ra.Slot, Component: copyKey(ra.Component)})
					}
				}
				for _, d := range base.ComponentDependencies {
					if compAt[d.Component] == l.Key && compAt[d.Upstream] == l.Key {
						cd := d
						cd.Component, cd.Upstream = copyKey(d.Component), copyKey(d.Upstream)
						out.ComponentDependencies = append(out.ComponentDependencies, cd)
					}
				}
			}
		}
	}
	return out
}

// suffixLabel numbers a copied label; an absent label stays absent, so the
// label rule renders the copy from its name as it does the original.
func suffixLabel(label, n string) string {
	if label == "" {
		return ""
	}
	return label + " " + n
}

// selfContainedRooms are the locations Replicate can copy whole: a leaf of the
// tree that holds at least one system, where every system there is staffed and
// joined only by components placed there, and no component placed there serves
// a system elsewhere. A room whose devices serve a neighbour (the divisible
// pair's shared rack) is left out, since a copy of half of it would be a
// different fleet. Ordered as the fixture declares them.
func selfContainedRooms(doc Doc) []string {
	hasChild := map[string]bool{}
	for _, l := range doc.Locations {
		if l.Parent != "" {
			hasChild[l.Parent] = true
		}
	}
	compAt := map[string]string{}
	for _, c := range doc.Components {
		compAt[c.Key] = c.Location
	}
	sysAt := map[string]string{}
	holdsSystem := map[string]bool{}
	for _, s := range doc.Systems {
		sysAt[s.Key] = s.Location
		holdsSystem[s.Location] = true
	}
	broken := map[string]bool{}
	link := func(system, component string) {
		if s, c := sysAt[system], compAt[component]; s != c {
			broken[s], broken[c] = true, true
		}
	}
	for _, m := range doc.Members {
		link(m.System, m.Component)
	}
	for _, ra := range doc.SlotAssignments {
		link(ra.System, ra.Component)
	}
	var out []string
	for _, l := range doc.Locations {
		if holdsSystem[l.Key] && !hasChild[l.Key] && !broken[l.Key] {
			out = append(out, l.Key)
		}
	}
	return out
}

// shippedProductTypes maps each official product id to the component type it is
// classified under: what Degrade reads to fit an alarm to a device.
func shippedProductTypes() map[string]string {
	prods := seed.ShippedProducts()
	out := make(map[string]string, len(prods))
	for _, p := range prods {
		out[p.Name] = p.ComponentType
	}
	return out
}

// alarmFits reports whether template t can be raised on a component of the given
// type: an unrestricted template fits anything, else the type or one of its
// ancestors (walked through parents) must be listed in AppliesTo.
func alarmFits(t Alarm, componentType string, parents map[string]string) bool {
	if len(t.AppliesTo) == 0 {
		return true
	}
	for ty, seen := componentType, 0; ty != "" && seen <= len(parents); ty, seen = parents[ty], seen+1 {
		for _, want := range t.AppliesTo {
			if want == ty {
				return true
			}
		}
	}
	return false
}

// Degrade returns base plus an open alarm on every n-th component (in fixture
// order) that has none, so most rooms carry a fault and the fleet reads as a bad
// day rather than a quiet one. The severities and messages cycle through the
// fixture's alarm templates, so a severity is never named here that the boot
// seed does not ship. A component already alarmed or carrying one of the
// fleet's faults is skipped. A template that declares AppliesTo is raised
// only on a component whose type (via productTypes, product id to component type,
// and its ancestors in typeParents) it lists; a component no cycled template
// fits gets the first unrestricted template instead, so the density holds. Pure;
// a re-run raises the same dedup keys, which the seed's alarm write already
// treats as standing.
func Degrade(base Doc, n int, productTypes, typeParents map[string]string) Doc {
	out := base
	out.Alarms = append([]Alarm(nil), base.Alarms...)
	tmpls := base.AlarmTemplates
	if n <= 0 || len(tmpls) == 0 {
		return out
	}
	fallback := -1
	for i, a := range tmpls {
		if len(a.AppliesTo) == 0 {
			fallback = i
			break
		}
	}
	alarmed := map[string]bool{}
	for _, a := range base.Alarms {
		alarmed[a.Component] = true
	}
	for _, f := range base.Faults {
		alarmed[f.Component] = true
	}
	k := 0
	for i, c := range base.Components {
		if i%n != 0 || alarmed[c.Key] {
			continue
		}
		tmpl := tmpls[k%len(tmpls)]
		if !alarmFits(tmpl, productTypes[c.Product], typeParents) {
			if fallback < 0 {
				continue
			}
			tmpl = tmpls[fallback]
		}
		out.Alarms = append(out.Alarms, Alarm{
			Component: c.Key, Severity: tmpl.Severity, Message: tmpl.Message,
			DedupKey: "degraded-" + tmpl.DedupKey,
		})
		k++
	}
	return out
}

// WithoutSimulatedAlarms returns doc without the hand-raised alarms on a
// component the simulator serves, which collects healthy beside it, so an alarm
// there has no rule behind it and contradicts the component (#2468). A component
// is simulated when it is one of the example fleet's own (base) and its product
// has a simulator profile; a scenario's replica copies are never simulated, so
// their alarms stand and the storm keeps its floor. Pure.
func WithoutSimulatedAlarms(doc, base Doc, hasProfile func(product string) bool) Doc {
	simulated := map[string]bool{}
	for _, c := range base.Components {
		if hasProfile(c.Product) {
			simulated[c.Key] = true
		}
	}
	out := doc
	out.Alarms = nil
	for _, a := range doc.Alarms {
		if !simulated[a.Component] {
			out.Alarms = append(out.Alarms, a)
		}
	}
	return out
}
