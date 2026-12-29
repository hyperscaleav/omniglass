package scenario

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/systemplan"
	"github.com/hyperscaleav/omniglass/internal/template"
	"github.com/hyperscaleav/omniglass/sim/calendar"
)

// Problem is one thing wrong with a manifest, at the line to fix.
type Problem struct {
	Line    int
	Message string
}

// Error is every problem a manifest has, by line: a refusal lists them all at
// once rather than one per run.
type Error struct {
	File     string
	Problems []Problem
}

func (e *Error) Error() string {
	lines := make([]string, 0, len(e.Problems))
	for _, p := range e.Problems {
		lines = append(lines, fmt.Sprintf("%s:%d: %s", e.File, p.Line, p.Message))
	}
	return strings.Join(lines, "\n")
}

// maxNameLen bounds an archetype or building name, so the site, floor and
// room names built from them stay inside the platform's 100-character name
// rule.
const maxNameLen = 40

// nameRule is the platform's entity name rule (internal/template, storage).
var nameRule = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// repeatedName is the suffix a repeated archetype's site names take.
var repeatedName = regexp.MustCompile(`^-[0-9]+$`)

// compiled is a validated manifest: each standard with the components one of
// its systems takes, in slot order.
type compiled struct {
	standards map[string]compiledStandard
}

type compiledStandard struct {
	name       string
	systemType string
	roomName   string
	// sharesRoomWith is the standard whose rooms this one's systems share
	// (Standard.SharesRoomWith), "" for a room of their own.
	sharesRoomWith string
	components     []Count
	slots          []SlotFill
}

// Validate checks a manifest against the catalog: every standard a template
// standard, every system type registered, every product a catalog product a
// simulator profile serves, every standard's products staffing it, every
// archetype well formed with exactly one headquarters, and the site bounds
// in order. A refusal is an *Error naming each problem and its line.
func Validate(m *Manifest, cat Catalog) error {
	_, err := compile(m, cat)
	return err
}

func compile(m *Manifest, cat Catalog) (*compiled, error) {
	var probs []Problem
	add := func(line int, format string, args ...any) {
		probs = append(probs, Problem{Line: line, Message: fmt.Sprintf(format, args...)})
	}
	if m.Name == "" {
		add(1, "the manifest has no name")
	}

	out := &compiled{standards: map[string]compiledStandard{}}
	declared := map[string]int{}
	for _, s := range m.Standards {
		name := s.Name.Name
		switch {
		case name == "":
			add(s.Line, "a standard has no name")
			continue
		case declared[name] != 0:
			add(s.Name.Line, "standard %q is declared twice (first on line %d)", name, declared[name])
			continue
		}
		declared[name] = s.Name.Line
		cs, sprobs := compileStandard(s, m.Services, cat)
		probs = append(probs, sprobs...)
		if len(sprobs) == 0 {
			out.standards[name] = cs
		}
	}

	probs = append(probs, checkZones(m)...)
	archetypes := map[string]int{}
	for _, a := range m.Archetypes {
		probs = append(probs, checkArchetype(a, declared, archetypes)...)
	}
	probs = append(probs, checkRoomNames(m)...)
	probs = append(probs, checkSharedRooms(m, declared)...)
	probs = append(probs, checkSiteBounds(m)...)
	probs = append(probs, checkPushers(m, cat)...)
	probs = append(probs, checkServices(m, cat)...)
	probs = append(probs, checkHealthHistory(m)...)
	probs = append(probs, checkCalendar(m)...)
	probs = append(probs, checkLifecycle(m)...)

	if len(probs) > 0 {
		sort.SliceStable(probs, func(i, j int) bool { return probs[i].Line < probs[j].Line })
		return nil, &Error{File: m.File, Problems: probs}
	}
	return out, nil
}

// compileStandard checks one standard and plans the components a system of
// it takes, through the shared system planner (internal/systemplan) with
// each slot's one candidate the product the manifest names for it, the way
// a system created from a standard is planned. A slot that asks for a service
// takes one of the scenario's own services, through its link to the system
// (#3756), so the standard names no product for it.
func compileStandard(s Standard, services []Service, cat Catalog) (compiledStandard, []Problem) {
	var probs []Problem
	add := func(line int, format string, args ...any) {
		probs = append(probs, Problem{Line: line, Message: fmt.Sprintf(format, args...)})
	}
	name := s.Name.Name
	cs := compiledStandard{name: name, systemType: s.SystemType.Name, roomName: strings.TrimSpace(s.RoomName), sharesRoomWith: s.SharesRoomWith.Name}

	st, known := cat.Standard(name)
	if !known {
		add(s.Name.Line, "unknown standard %q: no standard template has that name", name)
	}
	switch {
	case s.SystemType.Name == "":
		add(s.Line, "standard %q has no system_type", name)
	case !cat.SystemType(s.SystemType.Name):
		add(s.SystemType.Line, "unknown system type %q", s.SystemType.Name)
	}
	if len(s.Products) == 0 {
		add(s.Line, "standard %q names no products", name)
		return cs, probs
	}

	slots := sortedSlots(s.Products)
	fills := map[string]string{}
	products := []systemplan.Product{}
	productsOK := true
	for _, slot := range slots {
		ref := s.Products[slot]
		ct, ok := cat.Product(ref.Name)
		switch {
		case !ok:
			add(ref.Line, "unknown product %q: the catalog has no product of that name", ref.Name)
			productsOK = false
			continue
		case !cat.Simulated(ref.Name) && !cat.passive(ref.Name):
			add(ref.Line, "product %q has no simulator profile, so the lab cannot simulate it", ref.Name)
			productsOK = false
		}
		fills[slot] = ref.Name
		products = append(products, systemplan.Product{Name: ref.Name, ComponentType: ct})
	}
	if !known {
		return cs, probs
	}

	slotDeclared := map[string]bool{}
	for _, r := range st.Slots {
		slotDeclared[r.Name] = true
	}
	undeclared := false
	for _, slot := range slots {
		if !slotDeclared[slot] {
			add(s.Products[slot].Line, "standard %q declares no slot %q", name, slot)
			undeclared = true
		}
	}
	if undeclared {
		return cs, probs
	}
	filled := make([]string, 0, len(s.Products))
	for slot := range s.Products {
		filled = append(filled, slot)
	}
	served := map[string]bool{}
	for _, r := range st.Slots {
		if !asksForService(r, cat) {
			continue
		}
		served[r.Name] = true
		if ref := s.Products[r.Name]; ref.Name != "" {
			add(ref.Line, "slot %s of standard %q takes a service, which fills it by its link: name none under products", r.Name, name)
		} else if !slices.ContainsFunc(services, func(sv Service) bool { return fitsSlot(r, sv.Profile.Name, cat) }) {
			add(s.Line, "slot %s of standard %q takes %s, and the scenario runs no such service", r.Name, name, strings.Join(append(r.PinnedProducts, r.AcceptedTypes...), " or "))
		}
		filled = append(filled, r.Name)
	}
	staffed, err := template.StaffedSlots(st, name, filled)
	if err != nil {
		add(s.Line, "standard %q: the products %v", name, err)
		return cs, probs
	}
	if !productsOK {
		return cs, probs
	}

	planSlots := make([]systemplan.Slot, 0, len(staffed))
	for _, r := range staffed {
		if served[r.Name] {
			continue
		}
		alt := ""
		if r.Choice != "" {
			alt = r.Choice + "/" + r.Alternate
		}
		planSlots = append(planSlots, systemplan.Slot{Name: r.Name, Quorum: r.Quorate(), Capacity: r.Capacity,
			AcceptedTypes: r.AcceptedTypes, PinnedProducts: r.PinnedProducts, Alternate: alt})
	}
	plan := systemplan.PlanSystem(planSlots, products, systemplan.Catalog{
		Candidate: func(slot, product string) bool { return fills[slot] == product },
		Within:    cat.Within,
		Noun:      "named",
	})
	control := map[string]bool{}
	for _, c := range s.Control {
		switch {
		case control[c.Name]:
			add(c.Line, "standard %q names slot %q under control twice", name, c.Name)
		case s.Products[c.Name].Name == "":
			add(c.Line, "standard %q controls slot %q, which it fills with no product", name, c.Name)
		}
		control[c.Name] = true
	}
	powered := compileFeeds(s, cat, add)
	for _, f := range plan.Slots {
		if f.Missing > 0 {
			ref := s.Products[f.Slot]
			add(ref.Line, "slot %s of standard %q takes %s: %s", f.Slot, name, ref.Name, f.Reason)
			continue
		}
		cs.components = append(cs.components, Count{Name: f.Product, Count: f.Count})
		cs.slots = append(cs.slots, SlotFill{Slot: f.Slot, Product: f.Product, Count: f.Count, Control: control[f.Slot],
			Platform: PlatformDeviceType(cat, f.Product), PoweredBy: powered[f.Slot], Passive: cat.passive(f.Product)})
	}
	// The members (#2932): one component each, in the room, filling no slot.
	for _, member := range sortedSlots(s.Members) {
		ref := s.Members[member]
		_, ok := cat.Product(ref.Name)
		switch {
		case slotDeclared[member]:
			add(ref.Line, "member %q of standard %q is named like its slot: a member fills no slot, so name it for what it is", member, name)
			continue
		case !legalName(member):
			add(ref.Line, "member name %q of standard %q is not a name (lowercase letters, digits and dashes, at most %d)", member, name, maxNameLen)
			continue
		case !ok:
			add(ref.Line, "unknown product %q: the catalog has no product of that name", ref.Name)
			continue
		case !cat.Simulated(ref.Name) && !cat.passive(ref.Name):
			add(ref.Line, "product %q has no simulator profile, so the lab cannot simulate it", ref.Name)
			continue
		}
		cs.components = append(cs.components, Count{Name: ref.Name, Count: 1})
		cs.slots = append(cs.slots, SlotFill{Slot: member, Product: ref.Name, Count: 1, Member: true, Platform: PlatformDeviceType(cat, ref.Name), Passive: cat.passive(ref.Name)})
	}
	return cs, probs
}

// serviceGroup is the component type every kind of service is under.
const serviceGroup = "service"

// asksForService says whether a slot takes services alone: every type it accepts,
// or the type of every product it pins, is a kind of service.
func asksForService(r template.Slot, cat Catalog) bool {
	types := r.AcceptedTypes
	for _, p := range r.PinnedProducts {
		ct, _ := cat.Product(p)
		types = append(types[:len(types):len(types)], ct)
	}
	return len(types) > 0 && !slices.ContainsFunc(types, func(t string) bool { return !cat.Within(t, serviceGroup) })
}

// fitsSlot says whether a slot takes a product: one it pins, of a type it accepts.
func fitsSlot(r template.Slot, product string, cat Catalog) bool {
	ct, ok := cat.Product(product)
	return ok && (len(r.PinnedProducts) == 0 || slices.Contains(r.PinnedProducts, product)) &&
		(len(r.AcceptedTypes) == 0 || slices.ContainsFunc(r.AcceptedTypes, func(a string) bool { return cat.Within(ct, a) }))
}

// passive says whether the catalog calls the product passive (Catalog.Passive).
func (c Catalog) passive(product string) bool { return c.Passive != nil && c.Passive(product) }

// compileFeeds checks a standard's feeds (#2915) and returns the outlets
// powering each slot: a feed's source is a slot the standard fills with a
// power source, its outlet numbered from 1, and each slot it powers one the
// standard fills, not the source's own, powered by that outlet once.
func compileFeeds(s Standard, cat Catalog, add func(line int, format string, args ...any)) map[string][]PowerFeed {
	name := s.Name.Name
	out := map[string][]PowerFeed{}
	seen := map[PowerFeed]map[string]bool{}
	for _, f := range s.Feeds {
		src := s.Products[f.From.Name].Name
		switch {
		case f.From.Name == "":
			add(f.Line, "standard %q has a feed with no from: name the slot its power source fills", name)
			continue
		case src == "":
			add(f.From.Line, "standard %q feeds from slot %q, which it fills with no product", name, f.From.Name)
			continue
		case cat.PowerSource != nil && !cat.PowerSource(src):
			add(f.From.Line, "standard %q feeds from slot %q, but %s powers nothing: its simulated component has no outlets", name, f.From.Name, src)
			continue
		case f.Outlet < 1:
			add(f.Line, "standard %q feeds from outlet %d of %q: outlets number from 1", name, f.Outlet, f.From.Name)
			continue
		case len(f.Slots) == 0:
			add(f.Line, "standard %q feeds nothing from outlet %d of %q: name the slots it powers", name, f.Outlet, f.From.Name)
			continue
		}
		feed := PowerFeed{Slot: f.From.Name, Outlet: fmt.Sprint(f.Outlet)}
		if seen[feed] == nil {
			seen[feed] = map[string]bool{}
		}
		for _, slot := range f.Slots {
			switch {
			case s.Products[slot.Name].Name == "":
				add(slot.Line, "standard %q powers slot %q, which it fills with no product", name, slot.Name)
			case slot.Name == f.From.Name:
				add(slot.Line, "standard %q powers slot %q from its own outlet", name, slot.Name)
			case seen[feed][slot.Name]:
				add(slot.Line, "standard %q powers slot %q from outlet %d of %q twice", name, slot.Name, f.Outlet, f.From.Name)
			default:
				seen[feed][slot.Name] = true
				out[slot.Name] = append(out[slot.Name], feed)
			}
		}
	}
	return out
}

// checkSiteBounds checks the archetypes against the site bounds: exactly one
// headquarters, the bounds in order and above zero, and room for more than
// one site only if an archetype repeats.
func checkSiteBounds(m *Manifest) []Problem {
	var probs []Problem
	add := func(line int, format string, args ...any) {
		probs = append(probs, Problem{Line: line, Message: fmt.Sprintf(format, args...)})
	}
	if len(m.Archetypes) == 0 {
		add(1, "the manifest declares no site archetypes")
		return probs
	}
	var hqs []string
	repeated := false
	for _, a := range m.Archetypes {
		if a.Headquarters {
			hqs = append(hqs, fmt.Sprintf("%s (line %d)", a.Name.Name, a.Line))
		} else {
			repeated = true
		}
	}
	switch {
	case len(hqs) == 0:
		add(m.Archetypes[0].Line, "no archetype is the headquarters; mark the one placed exactly once with headquarters: true")
	case len(hqs) > 1:
		add(m.Archetypes[0].Line, "%d archetypes are the headquarters (%s); a scenario has one", len(hqs), strings.Join(hqs, ", "))
	}

	// A repeated archetype's sites are <name>-NN, so a headquarters named
	// like one would be planned twice.
	for _, hq := range m.Archetypes {
		for _, a := range m.Archetypes {
			if hq.Headquarters && !a.Headquarters && repeatedName.MatchString(strings.TrimPrefix(hq.Name.Name, a.Name.Name)) {
				add(hq.Name.Line, "headquarters %q is named like a site of archetype %q (%s-01, %s-02 and on)", hq.Name.Name, a.Name.Name, a.Name.Name, a.Name.Name)
			}
		}
	}

	b := m.Sites
	line := lineOr(b.Line, 1)
	switch {
	case b.Line == 0:
		add(1, "the manifest declares no site bounds; say sites: { min: N, max: M }")
	case b.Min < 1:
		add(line, "sites min is %d; a scenario has at least its headquarters, so min is 1 or more", b.Min)
	case b.Max < b.Min:
		add(line, "sites max %d is below min %d", b.Max, b.Min)
	case b.Max > 1 && !repeated:
		add(line, "sites max is %d, but every archetype is the headquarters, so the scenario has one site", b.Max)
	}
	return probs
}

// checkArchetype checks one archetype: a legal unique name, a positive
// typical size, a weight only if it repeats, its buildings, and ratios over
// declared standards.
func checkArchetype(a Archetype, standards, seen map[string]int) []Problem {
	var probs []Problem
	add := func(line int, format string, args ...any) {
		probs = append(probs, Problem{Line: line, Message: fmt.Sprintf(format, args...)})
	}
	name := a.Name.Name
	switch {
	case name == "":
		add(a.Line, "an archetype has no name")
	case !legalName(name):
		add(a.Name.Line, "archetype name %q is not a name (lowercase letters, digits and dashes, at most %d)", name, maxNameLen)
	case seen[name] != 0:
		add(a.Name.Line, "archetype %q is declared twice (first on line %d)", name, seen[name])
	default:
		seen[name] = a.Name.Line
	}
	switch {
	case a.Headquarters && a.Weight != 0:
		add(a.Line, "archetype %q is the headquarters, placed exactly once, so it takes no weight", name)
	case !a.Headquarters && a.Weight < 1:
		add(a.Line, "archetype %q has weight %d; a repeated archetype's weight is a whole number above zero", name, a.Weight)
	}
	if a.TypicalSystems < 1 {
		add(a.Line, "archetype %q has typical_systems %d; a site has at least one system", name, a.TypicalSystems)
	}
	if len(a.Buildings) == 0 {
		add(a.Line, "archetype %q has no buildings to place its rooms in", name)
	}
	buildings := map[string]bool{}
	for _, b := range a.Buildings {
		switch {
		case !legalName(b.Name.Name):
			add(lineOr(b.Name.Line, a.Line), "building name %q of archetype %q is not a name (lowercase letters, digits and dashes, at most %d)", b.Name.Name, name, maxNameLen)
		case buildings[b.Name.Name]:
			add(b.Name.Line, "building %q of archetype %q is declared twice", b.Name.Name, name)
		}
		buildings[b.Name.Name] = true
		if b.Floors < 1 {
			add(lineOr(b.Name.Line, a.Line), "building %q of archetype %q has %d floors; it needs at least one", b.Name.Name, name, b.Floors)
		}
	}

	if len(a.Systems) == 0 {
		add(a.Line, "archetype %q places no systems", name)
	}
	ratios := map[string]bool{}
	for _, r := range a.Systems {
		ratios[r.Standard.Name] = true
	}
	once := map[string]bool{}
	for _, st := range a.OneEach {
		switch {
		case standards[st.Name] == 0:
			add(st.Line, "archetype %q's one_each names unknown standard %q", name, st.Name)
		case ratios[st.Name]:
			add(st.Line, "archetype %q places standard %q both by ratio and one_each", name, st.Name)
		case once[st.Name]:
			add(st.Line, "archetype %q names standard %q under one_each twice", name, st.Name)
		}
		once[st.Name] = true
	}
	ratios = map[string]bool{}
	for _, r := range a.Systems {
		st := r.Standard
		switch {
		case standards[st.Name] == 0:
			add(st.Line, "unknown standard %q: archetype %q places it, but the manifest's standards do not declare it", st.Name, name)
		case ratios[st.Name]:
			add(st.Line, "archetype %q places standard %q twice", name, st.Name)
		}
		ratios[st.Name] = true
		if r.Weight < 1 {
			add(st.Line, "standard %q has ratio %d at archetype %q; a ratio is a whole number above zero", st.Name, r.Weight, name)
		}
	}
	return probs
}

// checkSharedRooms checks each standard that shares its room (#2934): the
// standard it names is declared, is not itself, and keeps a room of its own,
// and every archetype placing both places the named one first (one_each
// before the ratios, each in its order), so a sharer always finds the room it
// is bound in already placed.
func checkSharedRooms(m *Manifest, declared map[string]int) []Problem {
	var probs []Problem
	add := func(line int, format string, args ...any) {
		probs = append(probs, Problem{Line: line, Message: fmt.Sprintf(format, args...)})
	}
	shares := map[string]string{}
	for _, s := range m.Standards {
		if s.SharesRoomWith.Name != "" {
			shares[s.Name.Name] = s.SharesRoomWith.Name
		}
	}
	for _, s := range m.Standards {
		name, with := s.Name.Name, s.SharesRoomWith
		switch {
		case with.Name == "":
		case with.Name == name:
			add(with.Line, "standard %q shares its room with itself", name)
		case declared[with.Name] == 0:
			add(with.Line, "standard %q shares its room with unknown standard %q", name, with.Name)
		case shares[with.Name] != "":
			add(with.Line, "standard %q shares its room with %q, which shares its own; a shared room is one system's", name, with.Name)
		}
	}
	for _, a := range m.Archetypes {
		at := map[string]int{}
		var lines []int
		for _, r := range a.OneEach {
			at[r.Name] = len(lines) + 1
			lines = append(lines, r.Line)
		}
		for _, r := range a.Systems {
			at[r.Standard.Name] = len(lines) + 1
			lines = append(lines, r.Standard.Line)
		}
		for sharer, with := range shares {
			i, j := at[sharer], at[with]
			if i != 0 && j != 0 && i < j {
				add(lines[i-1], "archetype %q places standard %q before %q, whose room it shares; place %q first", a.Name.Name, sharer, with, with)
			}
		}
	}
	return probs
}

// checkPushers checks each pusher declaration (#1743): a name, unique, an
// emulator profile with a push face or a webhook sender's face (#1747), at
// least one a site, and at least one system to scope each to when systems are
// given, since a pusher granted nothing pushes nothing. Omitted, they are
// every system of the site.
func checkPushers(m *Manifest, cat Catalog) []Problem {
	var probs []Problem
	add := func(line int, format string, args ...any) {
		probs = append(probs, Problem{Line: line, Message: fmt.Sprintf(format, args...)})
	}
	seen := map[string]int{}
	for _, p := range m.Pushers {
		name := p.Name.Name
		switch {
		case !legalName(name):
			add(lineOr(p.Name.Line, p.Line), "pusher name %q is not a name (lowercase letters, digits and dashes, at most %d)", name, maxNameLen)
		case seen[name] != 0:
			add(lineOr(p.Name.Line, p.Line), "pusher %q is declared twice (first on line %d)", name, seen[name])
		default:
			seen[name] = lineOr(p.Name.Line, p.Line)
		}
		pusher := cat.Pusher != nil && cat.Pusher(p.Profile.Name)
		sender := cat.Sender != nil && cat.Sender(p.Profile.Name)
		if !pusher && !sender {
			add(lineOr(p.Profile.Line, p.Line), "profile %q of pusher %q has no push face and no webhook face, so it cannot push", p.Profile.Name, name)
		}
		if p.PerSite < 1 {
			add(p.Line, "pusher %q has per_site %d; a declared pusher places at least one a site", name, p.PerSite)
		}
		if p.Systems != nil && *p.Systems < 1 {
			add(p.Line, "pusher %q has no systems to scope it to; give it systems of at least 1", name)
		}
	}
	return probs
}

// checkServices checks each polled service declaration (#2765): a name unique
// among the pushers and services and a product the simulator serves (the lab
// seeds it as a component, polled like any).
func checkServices(m *Manifest, cat Catalog) []Problem {
	var probs []Problem
	add := func(line int, format string, args ...any) {
		probs = append(probs, Problem{Line: line, Message: fmt.Sprintf(format, args...)})
	}
	seen := map[string]int{}
	for _, p := range m.Pushers {
		seen[p.Name.Name] = lineOr(p.Name.Line, p.Line)
	}
	for _, s := range m.Services {
		name := s.Name.Name
		switch {
		case !legalName(name):
			add(lineOr(s.Name.Line, s.Line), "service name %q is not a name (lowercase letters, digits and dashes, at most %d)", name, maxNameLen)
		case seen[name] != 0:
			add(lineOr(s.Name.Line, s.Line), "service %q has the name of a pusher or service on line %d", name, seen[name])
		default:
			seen[name] = lineOr(s.Name.Line, s.Line)
		}
		if _, ok := cat.Product(s.Profile.Name); !ok || cat.Simulated == nil || !cat.Simulated(s.Profile.Name) {
			add(lineOr(s.Profile.Line, s.Line), "product %q of service %q is not one the simulator serves", s.Profile.Name, name)
		}
	}
	return probs
}

func legalName(s string) bool { return len(s) <= maxNameLen && nameRule.MatchString(s) }

func lineOr(line, fallback int) int {
	if line == 0 {
		return fallback
	}
	return line
}

func sortedSlots(m map[string]Ref) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// checkRoomNames holds each archetype's naming themes to the ones the scenario
// package knows (#2757). An archetype naming none takes the default theme.
func checkRoomNames(m *Manifest) []Problem {
	var probs []Problem
	for _, a := range m.Archetypes {
		for _, t := range a.RoomNames {
			if _, ok := roomThemes[t.Name]; !ok {
				probs = append(probs, Problem{Line: lineOr(t.Line, a.Line), Message: fmt.Sprintf("archetype %q names the room theme %q, which is not one of %s", a.Name.Name, t.Name, strings.Join(RoomThemes(), ", "))})
			}
		}
	}
	return probs
}

// checkZones holds the scenario's zone and each archetype's to the zone
// database, naming the field that is wrong (#3219).
func checkZones(m *Manifest) []Problem {
	var probs []Problem
	check := func(field string, z Ref) {
		if z.Name == "" {
			return
		}
		if _, err := calendar.LoadZone(z.Name); err != nil {
			probs = append(probs, Problem{Line: z.Line, Message: fmt.Sprintf("%s: %v", field, err)})
		}
	}
	if !m.FollowsHost() {
		check("time_zone", m.TimeZone)
	}
	for _, a := range m.Archetypes {
		check("archetypes."+a.Name.Name+".time_zone", a.TimeZone)
	}
	return probs
}
