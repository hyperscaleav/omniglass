package scenario

import (
	"fmt"
	"sort"
	"strings"
)

// MaxSystems bounds the size knob: headroom over the scale lab's largest
// target, 3,000 systems (#1357). Above about 4,000 the account-wide platforms'
// paged polls reach their declared max_pages (and the UCC platform's
// peripherals poll, several records a room, its max_records) and refuse the
// poll, so a lab that large raises those caps first (#2805).
const MaxSystems = 10000

// Count is how many of a named thing: systems of a standard, or components
// of a product.
type Count struct {
	Name  string
	Count int
}

// Plan is a manifest resolved at a size: every site, every system in it and
// the components each takes, with totals per site, per archetype and for the
// whole plan. The bring-up (#1554) builds what a plan says; `lab run --plan`
// prints it.
type Plan struct {
	Scenario string
	Label    string
	// Size is the number of systems asked for, which Totals.Systems equals.
	Size       int
	Archetypes []ArchetypePlan
	Sites      []SitePlan
	Totals     Totals
	// Pushers counts the pushers placed per profile, in declaration order.
	Pushers []Count
	// Products are the manufacturer lifecycle of each product the scenario
	// places (#3052), nil when it declares no lifecycle.
	Products ProductLives
}

// ProductLife is the manufacturer lifecycle the plan carries for a product.
func (p *Plan) ProductLife(name string) (ProductLife, bool) {
	for _, pl := range p.Products {
		if pl.Product.Name == name {
			return pl, true
		}
	}
	return ProductLife{}, false
}

// ArchetypePlan is one archetype of a plan: how many sites it placed, the
// floors each has, and their totals together.
type ArchetypePlan struct {
	Name   string
	Label  string
	Sites  int
	Floors int
	Totals Totals
}

// SitePlan is one site of a plan: its archetype, its buildings, its systems
// and its totals.
type SitePlan struct {
	Name      string
	Label     string
	Archetype string
	Buildings []BuildingPlan
	Systems   []SystemPlan
	Pushers   []PusherPlan
	Totals    Totals
}

// PusherPlan is one service placed at a site (#1743, #3633): a component of
// its own, with its name (the site's, the declaration's and its index), its
// emulator profile, and the systems it speaks for. How its data arrives is
// what its profile says: it sends it itself (Pushes), posts signed webhooks
// (Webhook, #1747), is polled (Service, #2765), or more than one of these. Its
// token is minted per run and its signing secret per seed, never planned.
type PusherPlan struct {
	Name    string
	Profile string
	Systems []string
	Webhook bool
	// Pushes says it sends its own data through POST /telemetry:push, as a
	// user who may push as its component and do nothing else.
	Pushes bool
	// Service is a polled cloud service (#2765): a component seeded once for
	// the fleet, covering Systems. It is also a webhook sender (Webhook) when
	// its profile posts webhooks as well (#2790).
	Service bool
	// Label is the service's manifest label (#2757), "" for none.
	Label string
}

// HasAddress says whether the site's simulator serves the service at an
// address (a webhook sender or a polled service). One that only pushes answers
// on nothing.
func (p PusherPlan) HasAddress() bool { return p.Webhook || p.Service }

// Simulated is how many components the site's simulator serves: the site's
// own but its passive ones (#2932), and each webhook sender's (#1747), a component with an address on the
// site's outpost. A service that only pushes has no address and is not counted.
func (s SitePlan) Simulated() int {
	n := s.Totals.Components - s.Totals.Passive
	for _, p := range s.Pushers {
		if p.HasAddress() {
			n++
		}
	}
	return n
}

// Simulated is how many components every site's simulator serves together.
func (p *Plan) Simulated() int {
	n := 0
	for _, s := range p.Sites {
		n += s.Simulated()
	}
	return n
}

// BuildingPlan is one building and its floor count. Its Label is what the
// site calls it, the manifest's building name in words ("Tower", "Annex"),
// never the address its Name spells (#2934).
type BuildingPlan struct {
	Name   string
	Label  string
	Floors int
}

// placeLabel is a manifest name in words, each hyphenated word capitalized
// but a joining word after the first (#3052): "tower" reads "Tower",
// "north-wing" "North Wing", "arts-and-sciences" "Arts and Sciences".
func placeLabel(name string) string {
	words := strings.Split(name, "-")
	for i, w := range words {
		if w != "" && (i == 0 || !joiningWords[w]) {
			words[i] = strings.ToUpper(w[:1]) + w[1:]
		}
	}
	return strings.Join(words, " ")
}

// joiningWords stay lower case inside a place's label.
var joiningWords = map[string]bool{"and": true, "of": true, "the": true, "for": true, "at": true}

// FloorLabel is what a site calls its n-th floor (#2934): "Floor 12", the
// building it sits in being the place above it.
func FloorLabel(n int) string { return fmt.Sprintf("Floor %d", n) }

// SlotFill is one slot of a planned system and the product staffing it: Count
// components of Product fill Slot. A slot's fill is how a seeded system comes
// up staffed (#1555).
type SlotFill struct {
	Slot    string
	Product string
	Count   int
	// Control is a slot the standard wires with its product's control face
	// as well (Standard.Control, #2649).
	Control bool
	// Platform is the kind a meeting platform lists the component as
	// (PlatformDeviceType), "" when it lists none (#2790).
	Platform string
	// PoweredBy are the outlets that power each component of the slot
	// (Standard.Feeds, #2915), in the order the standard declares them.
	PoweredBy []PowerFeed
	// Member is a component in the room that fills no slot (Standard.Members,
	// #2932): Slot is the name it is known by, and the seed makes it a member
	// of the system rather than staffing a slot.
	Member bool
	// Passive is a product with no network interface (Catalog.Passive,
	// #2932): placed and staffing its slot, served by no simulator.
	Passive bool
}

// PowerFeed is one outlet powering a slot's components: the slot whose first
// component is the power source, and the outlet as it numbers them.
type PowerFeed struct {
	Slot   string
	Outlet string
}

// SystemPlan is one planned system: its name, its generated label, its
// standard and system type, the room it sits in, its components, and the slot
// each component fills (Slots, the same components Components counts by
// product).
type SystemPlan struct {
	Name       string
	Label      string
	Standard   string
	SystemType string
	Building   string
	Floor      string
	Room       string
	Components []Count
	Slots      []SlotFill
	// Lifecycle is where the room sits in the scenario's refresh wave
	// (#3052): nil when the scenario declares none.
	Lifecycle *SystemLifecycle
}

// SiteOutpost is the name of the edge outpost a site's components are placed on:
// the scale lab runs one outpost per site (#1554), named for the site.
func SiteOutpost(site string) string { return "edge-" + site }

// Totals counts systems and components, systems per standard (in manifest
// order) and components per product (by name).
type Totals struct {
	Systems    int
	Components int
	// Passive is how many of Components are passive (SlotFill.Passive): placed,
	// served by no simulator.
	Passive   int
	Standards []Count
	Products  []Count
}

// MinSystems is the smallest size the manifest resolves at: one system for
// each of its fewest sites.
func MinSystems(m *Manifest) int { return max(m.Sites.Min, 1) }

// Resolve validates the manifest and resolves it at size systems: the size
// picks the number of sites (SiteCount) and the repeated archetypes share the
// sites besides the headquarters by weight; each site takes one system and
// the rest are split across the sites by their archetype's typical size; each
// site splits its systems across its standards by ratio (every split by
// apportion); and each system lands in a room and takes a label. The same
// manifest, catalog and size give the same plan.
func Resolve(m *Manifest, cat Catalog, size int) (*Plan, error) {
	c, err := compile(m, cat)
	if err != nil {
		return nil, err
	}
	if lo := MinSystems(m); size < lo || size > MaxSystems {
		return nil, fmt.Errorf("scenario %s: %d systems is out of range; ask for %d to %d", m.Name, size, lo, MaxSystems)
	}

	type site struct {
		name, label string
		arch        *Archetype
		ordinal     int // the repeat of its archetype, 1 for the headquarters
	}
	var sites []site
	perArchetype := archetypeSites(m, SiteCount(m, size))
	for i := range m.Archetypes {
		a := &m.Archetypes[i]
		if a.Headquarters {
			sites = append(sites, site{name: a.Name.Name, label: a.Label, arch: a, ordinal: 1})
			continue
		}
		for k := 1; k <= perArchetype[i]; k++ {
			sites = append(sites, site{name: fmt.Sprintf("%s-%02d", a.Name.Name, k), label: siteLabel(a, k), arch: a, ordinal: k})
		}
	}
	weights := make([]int, len(sites))
	for i, s := range sites {
		weights[i] = s.arch.TypicalSystems
	}
	perSite := apportion(size-len(sites), weights)

	plan := &Plan{Scenario: m.Name, Label: m.Label, Size: size}
	if m.Lifecycle != nil {
		plan.Products = m.Lifecycle.Products
	}
	byArchetype := map[string][]SystemPlan{}
	for i, s := range sites {
		sp := resolveSite(m.Name, s.name, s.label, s.arch, s.ordinal, perSite[i]+1, c)
		for j := range sp.Systems {
			sys := &sp.Systems[j]
			sys.Lifecycle = m.Lifecycle.systemLifecycle(m.Name, sys.Name, sys.Standard)
		}
		sp.Totals = count(m, sp.Systems)
		sp.Pushers = placePushers(m.Pushers, sp.Name, sp.Systems, cat)
		plan.Sites = append(plan.Sites, sp)
		byArchetype[sp.Archetype] = append(byArchetype[sp.Archetype], sp.Systems...)
	}
	for i, a := range m.Archetypes {
		n := perArchetype[i]
		if a.Headquarters {
			n = 1
		}
		floors := 0
		for _, b := range a.Buildings {
			floors += b.Floors
		}
		plan.Archetypes = append(plan.Archetypes, ArchetypePlan{Name: a.Name.Name, Label: a.Label, Sites: n,
			Floors: floors, Totals: count(m, byArchetype[a.Name.Name])})
	}
	plan.Totals = count(m, plan.allSystems())
	for _, d := range m.Pushers {
		plan.Pushers = addCount(plan.Pushers, d.Profile.Name, d.PerSite*len(plan.Sites))
	}
	// A polled service is one account for the whole fleet (#2765): placed once,
	// at the headquarters, covering every room of every site, each room by the
	// first system the plan puts there. A room a sign shares (shares_room_with)
	// is booked, held and recorded once, as the room it is, not once more for
	// the sign.
	if len(plan.Sites) > 0 {
		var all []string
		booked := map[string]bool{}
		for _, s := range plan.allSystems() {
			if booked[s.Room] {
				continue
			}
			booked[s.Room] = true
			all = append(all, s.Name)
		}
		hq := &plan.Sites[0]
		for _, d := range m.Services {
			// A service whose profile also posts webhooks (the meeting
			// platform, #2790) is a sender too: its signed posts name the
			// rooms it covers as a polled list does.
			sender := cat.Sender != nil && cat.Sender(d.Profile.Name)
			pushes := cat.Pusher != nil && cat.Pusher(d.Profile.Name)
			hq.Pushers = append(hq.Pushers, PusherPlan{Name: fmt.Sprintf("%s-%s-1", hq.Name, d.Name.Name), Profile: d.Profile.Name, Systems: all, Service: true, Webhook: sender, Pushes: pushes, Label: d.Label})
			plan.Pushers = addCount(plan.Pushers, d.Profile.Name, 1)
		}
	}
	return plan, nil
}

// placePushers places a site's pushers in declaration order, each scoped to
// the next Systems of the site's systems (in plan order, wrapping), so the
// site's pushers share its systems while it has enough and every one is
// scoped to at least one. A declaration with Systems omitted is scoped to
// every system of the site and takes none from the others' share. A profile
// the catalog names a webhook sender places as one (#1747).
func placePushers(decls []Pusher, site string, systems []SystemPlan, c Catalog) []PusherPlan {
	if len(systems) == 0 {
		return nil
	}
	var out []PusherPlan
	next := 0
	for _, d := range decls {
		pushes := c.Pusher != nil && c.Pusher(d.Profile.Name)
		sender := !pushes && c.Sender != nil && c.Sender(d.Profile.Name)
		for k := 1; k <= d.PerSite; k++ {
			pp := PusherPlan{Name: fmt.Sprintf("%s-%s-%d", site, d.Name.Name, k), Profile: d.Profile.Name, Webhook: sender, Pushes: pushes, Label: d.Label}
			if d.Systems == nil {
				for _, s := range systems {
					pp.Systems = append(pp.Systems, s.Name)
				}
				out = append(out, pp)
				continue
			}
			for i := 0; i < min(*d.Systems, len(systems)); i++ {
				pp.Systems = append(pp.Systems, systems[(next+i)%len(systems)].Name)
			}
			next += len(pp.Systems)
			out = append(out, pp)
		}
	}
	return out
}

func addCount(cs []Count, name string, n int) []Count {
	for i := range cs {
		if cs[i].Name == name {
			cs[i].Count += n
			return cs
		}
	}
	return append(cs, Count{Name: name, Count: n})
}

// SiteCount is how many sites the manifest places at size systems: the
// headquarters, plus one site for each average repeated site's worth of
// systems beyond the headquarters' typical size, rounded half up and clamped
// to the manifest's site bounds. The average repeated site is the repeated
// archetypes' typical sizes weighted by their weights. It never falls as the
// size grows. The manifest is valid.
func SiteCount(m *Manifest, size int) int {
	weight, systems, hq := 0, 0, 0
	for _, a := range m.Archetypes {
		if a.Headquarters {
			hq = a.TypicalSystems
			continue
		}
		weight += a.Weight
		systems += a.Weight * a.TypicalSystems
	}
	n := 1
	if beyond := size - hq; beyond > 0 && systems > 0 {
		// beyond / (systems/weight), rounded half up, in whole numbers.
		n += (2*beyond*weight + systems) / (2 * systems)
	}
	return min(max(n, m.Sites.Min), m.Sites.Max)
}

// archetypeSites is how many sites each archetype has, in manifest order,
// when the plan has n sites: one headquarters, and the rest shared among the
// repeated archetypes by weight.
func archetypeSites(m *Manifest, n int) []int {
	var repeated, weights []int
	for i, a := range m.Archetypes {
		if !a.Headquarters {
			repeated = append(repeated, i)
			weights = append(weights, a.Weight)
		}
	}
	out := make([]int, len(m.Archetypes))
	for j, k := range apportion(n-1, weights) {
		out[repeated[j]] = k
	}
	for i, a := range m.Archetypes {
		if a.Headquarters {
			out[i] = 1
		}
	}
	return out
}

func siteLabel(a *Archetype, k int) string {
	if a.Label == "" {
		return ""
	}
	return fmt.Sprintf("%s %02d", a.Label, k)
}

// resolveSite splits a site's systems across its archetype's standards and
// places each one. Systems are placed in the archetype's standard order, then
// by index: system j lands on floor j mod F of the site's F floors (buildings
// in order, floors bottom up) in that floor's room j/F+1, so every floor
// fills evenly. A system of a standard that shares its room (#2934) takes no
// room of its own while the standard it names has one left to share: the k-th
// sits in that standard's k-th system's room.
func resolveSite(scenario, name, label string, a *Archetype, ordinal, n int, c *compiled) SitePlan {
	sp := SitePlan{Name: name, Label: label, Archetype: a.Name.Name}
	type floor struct{ building, name string }
	var floors []floor
	for _, b := range a.Buildings {
		building := name + "-" + b.Name.Name
		sp.Buildings = append(sp.Buildings, BuildingPlan{Name: building, Label: placeLabel(b.Name.Name), Floors: b.Floors})
		for f := 1; f <= b.Floors; f++ {
			floors = append(floors, floor{building: building, name: fmt.Sprintf("%s-%d", building, f)})
		}
	}

	ratios := make([]int, len(a.Systems))
	for i, r := range a.Systems {
		ratios[i] = r.Weight
	}
	perStandard := apportion(n, ratios)
	// The one_each standards (#2932): one room each, first, each taken from
	// the largest share that holds more than one (the earlier on a tie).
	type placed struct {
		standard string
		count    int
	}
	var order []placed
	for _, ref := range a.OneEach {
		donor := -1
		for i, k := range perStandard {
			if k > 1 && (donor < 0 || k > perStandard[donor]) {
				donor = i
			}
		}
		if donor < 0 {
			break
		}
		perStandard[donor]--
		order = append(order, placed{ref.Name, 1})
	}
	for i, r := range a.Systems {
		order = append(order, placed{r.Standard.Name, perStandard[i]})
	}

	theme := defaultRoomTheme
	if len(a.RoomNames) > 0 {
		theme = a.RoomNames[(ordinal-1)%len(a.RoomNames)].Name
	}
	namer := newRoomNamer(scenario, name, theme)

	// rooms is each standard's systems' places, in order, for a standard
	// that shares one (#2934).
	type place struct{ building, floor, room string }
	rooms := map[string][]place{}
	j := 0
	for _, o := range order {
		cs := c.standards[o.standard]
		for k := 1; k <= o.count; k++ {
			var at place
			if shared := rooms[cs.sharesRoomWith]; cs.sharesRoomWith != "" && k <= len(shared) {
				at = shared[k-1]
			} else {
				fl := floors[j%len(floors)]
				at = place{fl.building, fl.name, fmt.Sprintf("%s-%02d", fl.name, j/len(floors)+1)}
				j++
			}
			rooms[cs.name] = append(rooms[cs.name], at)
			sp.Systems = append(sp.Systems, SystemPlan{
				Name:       fmt.Sprintf("%s-%s-%d", name, cs.name, k),
				Label:      roomLabel(namer, cs, k, o.count),
				Standard:   cs.name,
				SystemType: cs.systemType,
				Building:   at.building,
				Floor:      at.floor,
				Room:       at.room,
				Components: cs.components,
				Slots:      cs.slots,
			})
		}
	}
	return sp
}

func (p *Plan) allSystems() []SystemPlan {
	var out []SystemPlan
	for i := range p.Sites {
		out = append(out, p.Sites[i].Systems...)
	}
	return out
}

// count totals systems per standard (manifest order) and components per
// product (by name).
func count(m *Manifest, systems []SystemPlan) Totals {
	t := Totals{Systems: len(systems)}
	perStandard := map[string]int{}
	perProduct := map[string]int{}
	for _, s := range systems {
		perStandard[s.Standard]++
		for _, c := range s.Components {
			perProduct[c.Name] += c.Count
			t.Components += c.Count
		}
		for _, f := range s.Slots {
			if f.Passive {
				t.Passive += f.Count
			}
		}
	}
	for _, s := range m.Standards {
		t.Standards = append(t.Standards, Count{Name: s.Name.Name, Count: perStandard[s.Name.Name]})
	}
	products := make([]string, 0, len(perProduct))
	for p := range perProduct {
		products = append(products, p)
	}
	sort.Strings(products)
	for _, p := range products {
		t.Products = append(t.Products, Count{Name: p, Count: perProduct[p]})
	}
	return t
}

// apportion splits total across weights by the largest remainder (Hamilton)
// method, in exact integer arithmetic: each share takes the whole part of
// total*w/W, and the seats left over go one each to the largest remainders,
// a tie going to the earlier weight. Every share is within one of its exact
// quota, and the shares sum to total. Weights are positive.
func apportion(total int, weights []int) []int {
	sum := 0
	for _, w := range weights {
		sum += w
	}
	out := make([]int, len(weights))
	if sum == 0 {
		return out
	}
	rem := make([]int, len(weights))
	left := total
	for i, w := range weights {
		out[i] = total * w / sum
		rem[i] = total * w % sum
		left -= out[i]
	}
	order := make([]int, len(weights))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return rem[order[a]] > rem[order[b]] })
	for _, i := range order[:left] {
		out[i]++
	}
	return out
}

// roomLabel is the name the k-th of n rooms of a standard goes by (#2757): the
// standard's function when it has one, else the next word of the site's theme.
func roomLabel(r *roomNamer, cs compiledStandard, k, n int) string {
	if cs.roomName != "" {
		return function(cs.roomName, k, n)
	}
	return r.themed(cs.name, k)
}
