package scenario

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/template"
)

func corporate(t *testing.T) (*Manifest, Catalog) {
	t.Helper()
	m, err := Shipped("corporate")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := ShippedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	return m, cat
}

func TestCorporateValidates(t *testing.T) {
	m, cat := corporate(t)
	if err := Validate(m, cat); err != nil {
		t.Fatalf("the corporate manifest is refused:\n%v", err)
	}
}

func TestNamesListsTheShippedManifests(t *testing.T) {
	if got := Names(); !reflect.DeepEqual(got, []string{"corporate", "university"}) {
		t.Fatalf("Names() = %v, want [corporate university]", got)
	}
	if _, err := Shipped("nope"); !errors.Is(err, ErrUnknown) || !strings.Contains(err.Error(), "corporate") {
		t.Fatalf("Shipped(nope) = %v, want ErrUnknown naming corporate", err)
	}
}

// TestResolveAtScale resolves corporate at the scale lab's three sizes from
// the one manifest and holds the documented rules: the site count is
// SiteCount's, inside the manifest's bounds and never falling as the size
// grows; the headquarters is placed once and the repeated archetypes share the
// rest by weight; the totals sum to the size; each site is within one system
// of its quota (one, plus its typical-size share of the rest); each standard
// within one of its ratio quota at a site; and fleet-wide each standard is
// within two per site of its exact share.
func TestResolveAtScale(t *testing.T) {
	m, cat := corporate(t)
	arch := map[string]Archetype{}
	repeatedWeight := 0
	for _, a := range m.Archetypes {
		arch[a.Name.Name] = a
		if !a.Headquarters {
			repeatedWeight += a.Weight
		}
	}
	prevSites := 0
	for _, size := range []int{100, 1000, 3000} {
		p, err := Resolve(m, cat, size)
		if err != nil {
			t.Fatalf("size %d: %v", size, err)
		}
		if p.Totals.Systems != size || len(p.allSystems()) != size {
			t.Fatalf("size %d: planned %d systems (%d listed)", size, p.Totals.Systems, len(p.allSystems()))
		}

		n := len(p.Sites)
		if n != SiteCount(m, size) || n < m.Sites.Min || n > m.Sites.Max {
			t.Fatalf("size %d: %d sites, SiteCount %d, bounds %d to %d", size, n, SiteCount(m, size), m.Sites.Min, m.Sites.Max)
		}
		if n < prevSites {
			t.Fatalf("size %d: %d sites, fewer than the %d of a smaller size", size, n, prevSites)
		}
		prevSites = n
		placed := 0
		for _, ap := range p.Archetypes {
			a := arch[ap.Name]
			placed += ap.Sites
			if a.Headquarters {
				if ap.Sites != 1 {
					t.Errorf("size %d: the headquarters %s is placed %d times", size, ap.Name, ap.Sites)
				}
				continue
			}
			quota := float64(n-1) * float64(a.Weight) / float64(repeatedWeight)
			if diff := float64(ap.Sites) - quota; diff <= -1 || diff >= 1 {
				t.Errorf("size %d: archetype %s has %d sites, quota %.2f", size, ap.Name, ap.Sites, quota)
			}
		}
		if placed != n {
			t.Errorf("size %d: the archetypes place %d sites, the plan lists %d", size, placed, n)
		}

		sumW := 0
		for _, sp := range p.Sites {
			sumW += arch[sp.Archetype].TypicalSystems
		}
		exact := map[string]float64{}
		for _, sp := range p.Sites {
			a := arch[sp.Archetype]
			got := sp.Totals.Systems
			quota := 1 + float64(size-n)*float64(a.TypicalSystems)/float64(sumW)
			if diff := float64(got) - quota; diff <= -1 || diff >= 1 {
				t.Errorf("size %d: site %s has %d systems, quota %.2f", size, sp.Name, got, quota)
			}
			sumR := 0
			for _, r := range a.Systems {
				sumR += r.Weight
			}
			// A one_each room (#2932) is one, taken from the largest share,
			// so the ratios split what is left and the donor may be short
			// by up to one a one_each standard.
			once := 0
			for _, st := range a.OneEach {
				if have := countOf(sp.Totals.Standards, st.Name); have != 1 {
					t.Errorf("size %d: site %s has %d %s, want one", size, sp.Name, have, st.Name)
				}
				once++
			}
			for _, r := range a.Systems {
				siteQuota := float64(got-once) * float64(r.Weight) / float64(sumR)
				have := countOf(sp.Totals.Standards, r.Standard.Name)
				if diff := float64(have) - siteQuota; diff <= -1-float64(once) || diff >= 1+float64(once) {
					t.Errorf("size %d: site %s has %d %s, quota %.2f", size, sp.Name, have, r.Standard.Name, siteQuota)
				}
				exact[r.Standard.Name] += quota * float64(r.Weight) / float64(sumR)
			}
		}
		bound := 2 * float64(n)
		for _, st := range p.Totals.Standards {
			if diff := float64(st.Count) - exact[st.Name]; diff < -bound || diff > bound {
				t.Errorf("size %d: %d %s, exact share %.2f, outside +/-%v", size, st.Count, st.Name, exact[st.Name], bound)
			}
		}

		components, perProduct := 0, 0
		for _, s := range p.allSystems() {
			for _, c := range s.Components {
				components += c.Count
			}
		}
		for _, c := range p.Totals.Products {
			perProduct += c.Count
		}
		if p.Totals.Components != components || perProduct != components {
			t.Errorf("size %d: components total %d, per product %d, per system %d", size, p.Totals.Components, perProduct, components)
		}
	}
}

// TestCorporateSiteCounts holds corporate to its target (#1357): an
// enterprise of 15 to 30 sites at 1,000 and 3,000 systems, at the top at
// 3,000, and its floor of 3 at 100.
func TestCorporateSiteCounts(t *testing.T) {
	m, _ := corporate(t)
	if got := SiteCount(m, 100); got != 3 {
		t.Errorf("100 systems: %d sites, want 3", got)
	}
	if got := SiteCount(m, 1000); got < 15 || got > 30 {
		t.Errorf("1,000 systems: %d sites, want 15 to 30", got)
	}
	if got := SiteCount(m, 3000); got != 30 {
		t.Errorf("3,000 systems: %d sites, want 30", got)
	}
}

// Across every size the knob takes, the site count stays inside the bounds
// and never falls.
func TestSiteCountNeverFalls(t *testing.T) {
	m, _ := corporate(t)
	prev := 0
	for size := MinSystems(m); size <= MaxSystems; size++ {
		n := SiteCount(m, size)
		if n < prev || n < m.Sites.Min || n > m.Sites.Max {
			t.Fatalf("size %d: %d sites after %d (bounds %d to %d)", size, n, prev, m.Sites.Min, m.Sites.Max)
		}
		prev = n
	}
}

// TestResolveCorporateAt100 pins the small plan, so a change to the rounding
// or the manifest shows here as a diff.
func TestResolveCorporateAt100(t *testing.T) {
	m, cat := corporate(t)
	p, err := Resolve(m, cat, 100)
	if err != nil {
		t.Fatal(err)
	}
	var perSite []Count
	for _, s := range p.Sites {
		perSite = append(perSite, Count{s.Name, s.Totals.Systems})
	}
	// 3 sites take one system each; the other 97 split 250:80:25 (sum 355)
	// are 68, 22 and 7.
	if want := []Count{{"hq", 69}, {"regional-01", 23}, {"branch-01", 8}}; !reflect.DeepEqual(perSite, want) {
		t.Fatalf("systems per site = %v, want %v", perSite, want)
	}
	// hq's 69 split 30:20:12:6:4:8 (sum 80) is 26, 17, 10, 5, 4, 7, and its
	// one room of each of four standards (#2932) comes out of the largest,
	// the huddle rooms.
	want := []Count{{"huddle-room", 22}, {"mr65", 17}, {"mr75", 10}, {"mr86", 5}, {"divisible-conference", 4}, {"ds55", 7},
		{"auditorium", 1}, {"training-room", 1}, {"classroom", 1}, {"mr55", 1}}
	if got := p.Sites[0].Totals.Standards; !reflect.DeepEqual(got, want) {
		t.Fatalf("hq per standard = %v, want %v", got, want)
	}
}

// A repeated archetype's sites are numbered from its name, in order, the same
// at the same size; the headquarters keeps its own name.
func TestResolveNamesSitesFromTheirArchetype(t *testing.T) {
	m, cat := corporate(t)
	p, err := Resolve(m, cat, 1000)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"hq"}
	for _, ap := range p.Archetypes[1:] {
		for k := 1; k <= ap.Sites; k++ {
			want = append(want, fmt.Sprintf("%s-%02d", ap.Name, k))
		}
	}
	var got []string
	for _, s := range p.Sites {
		got = append(got, s.Name)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sites = %v, want %v", got, want)
	}
	if s := p.Sites[1]; s.Name != "regional-01" || s.Label != "Regional Office 01" || s.Archetype != "regional" {
		t.Fatalf("second site = %s %q (%s), want regional-01 \"Regional Office 01\" (regional)", s.Name, s.Label, s.Archetype)
	}
}

// Every planned component is a product the manifest names for its system's
// standard, and every system takes its standard's system type.
func TestResolveComponentsFollowTheManifest(t *testing.T) {
	m, cat := corporate(t)
	p, err := Resolve(m, cat, 1000)
	if err != nil {
		t.Fatal(err)
	}
	named := map[string]map[string]bool{}
	types := map[string]string{}
	for _, st := range m.Standards {
		named[st.Name.Name] = map[string]bool{}
		for _, ref := range st.Products {
			named[st.Name.Name][ref.Name] = true
		}
		for _, ref := range st.Members {
			named[st.Name.Name][ref.Name] = true
		}
		types[st.Name.Name] = st.SystemType.Name
	}
	for _, s := range p.allSystems() {
		if len(s.Components) == 0 {
			t.Fatalf("system %s takes no components", s.Name)
		}
		for _, c := range s.Components {
			if !named[s.Standard][c.Name] || c.Count < 1 {
				t.Fatalf("system %s (%s) takes %d %s, which the manifest does not name for it", s.Name, s.Standard, c.Count, c.Name)
			}
		}
		if s.SystemType != types[s.Standard] {
			t.Fatalf("system %s is a %s, want %s", s.Name, s.SystemType, types[s.Standard])
		}
	}
}

// A slot's quorum is how many of its product each system takes, through the
// shared system planner.
func TestResolveStaffsASlotToItsQuorum(t *testing.T) {
	m, err := Parse("t.yaml", []byte(`name: t
standards:
  - name: room
    system_type: meeting
    products:
      screen: t-panel-75
      bar: t-bar
`+strings.ReplaceAll(oneArchetype, "sign-55", "room")))
	if err != nil {
		t.Fatal(err)
	}
	p, err := Resolve(m, fakeCatalog(), 3)
	if err != nil {
		t.Fatal(err)
	}
	want := []Count{{"t-bar", 3}, {"t-panel-75", 6}}
	if !reflect.DeepEqual(p.Totals.Products, want) || p.Totals.Components != 9 {
		t.Fatalf("products = %v (%d components), want %v: two screens and a bar a room", p.Totals.Products, p.Totals.Components, want)
	}
}

// A system's Slots say which product fills which slot and how many, and sum to
// the same components its Components count by product, so a seed can staff a
// planned system without going back to the manifest.
func TestResolveKeepsEachSystemsSlotFills(t *testing.T) {
	m, cat := corporate(t)
	p, err := Resolve(m, cat, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range p.allSystems() {
		if len(s.Slots) == 0 {
			t.Fatalf("system %s has no slot fills", s.Name)
		}
		byProduct := map[string]int{}
		for _, f := range s.Slots {
			if f.Slot == "" || f.Product == "" || f.Count < 1 {
				t.Fatalf("system %s has an incomplete slot fill %+v", s.Name, f)
			}
			byProduct[f.Product] += f.Count
		}
		for _, c := range s.Components {
			if byProduct[c.Name] != c.Count {
				t.Fatalf("system %s: slots fill %d %s, components count %d", s.Name, byProduct[c.Name], c.Name, c.Count)
			}
			delete(byProduct, c.Name)
		}
		if len(byProduct) != 0 {
			t.Fatalf("system %s: slots name products its components do not: %v", s.Name, byProduct)
		}
	}
}

func TestResolvePlacesEverySystemInARoomOfItsOwnButASharer(t *testing.T) {
	m, cat := corporate(t)
	p, err := Resolve(m, cat, 3000)
	if err != nil {
		t.Fatal(err)
	}
	// A name and an address are unique across the plan; a label (the room's name,
	// as a company gives it) is unique within its site, as two buildings may
	// each have a "Huddle 1" (#2757). A room holds a second system only as a
	// standard shares it (#2934): a sign at a conference room's door.
	names, rooms := map[string]bool{}, map[string]string{}
	shares := map[string]string{}
	for _, st := range m.Standards {
		shares[st.Name.Name] = st.SharesRoomWith.Name
	}
	for _, s := range p.allSystems() {
		if names[s.Name] {
			t.Fatalf("%q is planned twice", s.Name)
		}
		names[s.Name] = true
		if first, ok := rooms[s.Room]; ok && shares[s.Standard] != first {
			t.Fatalf("room %q holds a %s and a %s, which does not share it", s.Room, first, s.Standard)
		} else if !ok {
			rooms[s.Room] = s.Standard
		}
		if !strings.HasPrefix(s.Room, s.Floor+"-") || !strings.HasPrefix(s.Floor, s.Building+"-") {
			t.Fatalf("system %s sits in room %s, floor %s, building %s: not one path", s.Name, s.Room, s.Floor, s.Building)
		}
		for _, n := range []string{s.Name, s.Building, s.Floor, s.Room} {
			if !nameRule.MatchString(n) || len(n) > 100 {
				t.Fatalf("%q breaks the name rule", n)
			}
		}
	}
}

func TestResolveIsDeterministic(t *testing.T) {
	m, cat := corporate(t)
	a, err := Resolve(m, cat, 1000)
	if err != nil {
		t.Fatal(err)
	}
	m2, _ := corporate(t)
	b, err := Resolve(m2, cat, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatal("two resolutions of the same manifest at the same size differ")
	}
	var wa, wb bytes.Buffer
	if err := WritePlan(&wa, a); err != nil {
		t.Fatal(err)
	}
	if err := WritePlan(&wb, b); err != nil {
		t.Fatal(err)
	}
	if wa.String() != wb.String() {
		t.Fatal("two printed plans differ")
	}
}

func TestResolveRefusesASizeOutOfRange(t *testing.T) {
	m, cat := corporate(t)
	for _, size := range []int{0, -1, m.Sites.Min - 1, MaxSystems + 1} {
		if _, err := Resolve(m, cat, size); err == nil || !strings.Contains(err.Error(), "out of range") {
			t.Errorf("size %d resolved: %v", size, err)
		}
	}
	if _, err := Resolve(m, cat, m.Sites.Min); err != nil {
		t.Errorf("size %d, one system a site: %v", m.Sites.Min, err)
	}
}

func TestWritePlan(t *testing.T) {
	m, cat := corporate(t)
	p, err := Resolve(m, cat, 100)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := WritePlan(&b, p); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{"scenario corporate (Corporate): 100 systems", "across 3 sites",
		"ARCHETYPE", "SITE ", "huddle-room", "hq ", "regional-01 ", "branch-01 ", "total ", "PRODUCT", p.Totals.Products[0].Name} {
		if !strings.Contains(out, want) {
			t.Errorf("plan output lacks %q:\n%s", want, out)
		}
	}
}

func TestApportion(t *testing.T) {
	for _, tc := range []struct {
		total   int
		weights []int
		want    []int
	}{
		{100, []int{40, 25, 20, 15}, []int{40, 25, 20, 15}},
		{10, []int{1, 1, 1}, []int{4, 3, 3}}, // a tie goes to the earlier weight
		{7, []int{3, 3, 1}, []int{3, 3, 1}},  // 3, 3, 1 exactly
		{5, []int{1, 2}, []int{2, 3}},        // 1.67 and 3.33: the larger remainder rounds up
		{2, []int{40, 25, 20, 15}, []int{1, 1, 0, 0}},
		{0, []int{1, 2}, []int{0, 0}},
	} {
		got := apportion(tc.total, tc.weights)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("apportion(%d, %v) = %v, want %v", tc.total, tc.weights, got, tc.want)
		}
	}
}

// TestValidateNamesTheProblemAndItsLine is the refusal contract: an unknown
// product, a product no simulator profile serves, an unknown standard, an
// unknown system type and a slot the standard does not declare are each named
// with the manifest line to fix.
func TestValidateNamesTheProblemAndItsLine(t *testing.T) {
	cat := fakeCatalog()
	for _, tc := range []struct {
		name, yaml, want string
	}{
		{"unknown product", `
name: t
standards:
  - name: sign-55
    system_type: sign
    products:
      panel: t-panel-55
      player: t-player-9
` + oneArchetype, `t.yaml:7: unknown product "t-player-9"`},
		{"no simulator profile", `
name: t
standards:
  - name: room
    system_type: meeting
    products:
      screen: t-panel-75
      bar: t-bar
  - name: sign-55
    system_type: sign
    products:
      panel: t-panel-55
      player: t-horn
` + oneArchetype, `t.yaml:12: product "t-horn" has no simulator profile`},
		{"unknown standard", `
name: t
standards:
  - name: sign-54
    system_type: sign
    products:
      panel: t-panel-55
` + oneArchetype, `t.yaml:3: unknown standard "sign-54"`},
		{"undeclared standard at an archetype", `
name: t
sites: { min: 1, max: 1 }
standards:
  - name: sign-55
    system_type: sign
    products:
      panel: t-panel-55
      player: t-player
archetypes:
  - name: a
    headquarters: true
    typical_systems: 1
    buildings: [{ name: b, floors: 1 }]
    systems:
      mr65: 1
`, `t.yaml:15: unknown standard "mr65"`},
		{"unknown system type", `
name: t
standards:
  - name: sign-55
    system_type: signage
    products:
      panel: t-panel-55
      player: t-player
` + oneArchetype, `t.yaml:4: unknown system type "signage"`},
		{"undeclared slot", `
name: t
standards:
  - name: sign-55
    system_type: sign
    products:
      panel: t-panel-55
      player: t-player
      speaker: t-player
` + oneArchetype, `t.yaml:8: standard "sign-55" declares no slot "speaker"`},
		{"product off its pin", `
name: t
standards:
  - name: sign-55
    system_type: sign
    products:
      panel: t-panel-75
      player: t-player
` + oneArchetype, `t.yaml:6: slot panel of standard "sign-55" takes t-panel-75: no pinned product (t-panel-55) is named`},
		{"slot left unfilled", `
name: t
standards:
  - name: sign-55
    system_type: sign
    products:
      panel: t-panel-55
` + oneArchetype, `leaves slot "player" unfilled`},
		{"a slot for a service nobody runs", `
name: t
standards:
  - name: served
    system_type: meeting
    products:
      panel: t-panel-55
` + strings.ReplaceAll(oneArchetype, "sign-55", "served") + `services:
  - name: recording
    profile: t-recorder
`, `t.yaml:3: slot meetings of standard "served" takes meeting-service, and the scenario runs no such service`},
		{"a product in a slot for a service", `
name: t
standards:
  - name: served
    system_type: meeting
    products:
      panel: t-panel-55
      meetings: t-meetings
` + strings.ReplaceAll(oneArchetype, "sign-55", "served"), `t.yaml:7: slot meetings of standard "served" takes a service, which fills it by its link: name none under products`},
		{"control of an unfilled slot", `
name: t
standards:
  - name: sign-55
    system_type: sign
    products:
      panel: t-panel-55
      player: t-player
    control: [speaker]
` + oneArchetype, `t.yaml:8: standard "sign-55" controls slot "speaker", which it fills with no product`},
		{"control named twice", `
name: t
standards:
  - name: sign-55
    system_type: sign
    products:
      panel: t-panel-55
      player: t-player
    control: [panel, panel]
` + oneArchetype, `t.yaml:8: standard "sign-55" names slot "panel" under control twice`},
		{"misspelt field", `
name: t
standards:
  - name: sign-55
    system_typ: sign
`, `t.yaml: line 4: unknown field "system_typ"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := Parse("t.yaml", []byte(strings.TrimPrefix(tc.yaml, "\n")))
			if err == nil {
				err = Validate(m, cat)
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error containing %q", err, tc.want)
			}
		})
	}
}

func TestValidateChecksArchetypes(t *testing.T) {
	cat := fakeCatalog()
	m, err := Parse("t.yaml", []byte(`name: t
sites: { min: 1, max: 2 }
standards:
  - name: sign-55
    system_type: sign
    products:
      panel: t-panel-55
      player: t-player
archetypes:
  - name: hq
    headquarters: true
    typical_systems: 1
    buildings: [{ name: b, floors: 1 }]
    systems:
      sign-55: 1
  - name: Bad_Name
    weight: 0
    typical_systems: 0
    buildings: [{ name: b, floors: 0 }]
    systems:
      sign-55: 0
`))
	if err != nil {
		t.Fatal(err)
	}
	err = Validate(m, cat)
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("got %v, want an *Error", err)
	}
	for _, want := range []string{`t.yaml:16: archetype name "Bad_Name" is not a name`, `has weight 0`,
		`has typical_systems 0`, `has 0 floors`, `ratio 0`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal lacks %q:\n%v", want, err)
		}
	}
	for i := 1; i < len(e.Problems); i++ {
		if e.Problems[i].Line < e.Problems[i-1].Line {
			t.Fatalf("problems are not in line order: %v", e.Problems)
		}
	}
}

// TestValidateChecksSiteBounds refuses bounds the site count cannot keep and
// a scenario without exactly one headquarters, each named with its line.
func TestValidateChecksSiteBounds(t *testing.T) {
	const standards = `standards:
  - name: sign-55
    system_type: sign
    products:
      panel: t-panel-55
      player: t-player
`
	archetype := func(name, placement string) string {
		return `  - name: ` + name + `
    ` + placement + `
    typical_systems: 5
    buildings: [{ name: b, floors: 1 }]
    systems:
      sign-55: 1
`
	}
	hq, office := archetype("hq", "headquarters: true"), archetype("office", "weight: 1")
	for _, tc := range []struct {
		name, yaml, want string
	}{
		{"min above max", "name: t\nsites: { min: 5, max: 3 }\n" + standards + "archetypes:\n" + hq + office,
			`t.yaml:2: sites max 3 is below min 5`},
		{"min below one", "name: t\nsites: { min: 0, max: 3 }\n" + standards + "archetypes:\n" + hq + office,
			`t.yaml:2: sites min is 0`},
		{"no bounds", "name: t\n" + standards + "archetypes:\n" + hq + office,
			`t.yaml:1: the manifest declares no site bounds`},
		{"no headquarters", "name: t\nsites: { min: 1, max: 3 }\n" + standards + "archetypes:\n" + office,
			`t.yaml:10: no archetype is the headquarters`},
		{"two headquarters", "name: t\nsites: { min: 1, max: 3 }\n" + standards + "archetypes:\n" + hq + archetype("hq2", "headquarters: true"),
			`t.yaml:10: 2 archetypes are the headquarters (hq (line 10), hq2 (line 16))`},
		{"headquarters with a weight", "name: t\nsites: { min: 1, max: 3 }\n" + standards + "archetypes:\n" + archetype("hq", "headquarters: true\n    weight: 2") + office,
			`t.yaml:10: archetype "hq" is the headquarters, placed exactly once, so it takes no weight`},
		{"many sites, nothing repeats", "name: t\nsites: { min: 1, max: 3 }\n" + standards + "archetypes:\n" + hq,
			`t.yaml:2: sites max is 3, but every archetype is the headquarters`},
		{"headquarters named like a repeated site", "name: t\nsites: { min: 1, max: 3 }\n" + standards + "archetypes:\n" + archetype("office-02", "headquarters: true") + office,
			`t.yaml:10: headquarters "office-02" is named like a site of archetype "office"`},
		{"no archetypes", "name: t\nsites: { min: 1, max: 3 }\n" + standards,
			`t.yaml:1: the manifest declares no site archetypes`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := Parse("t.yaml", []byte(tc.yaml))
			if err == nil {
				err = Validate(m, fakeCatalog())
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error containing %q", err, tc.want)
			}
		})
	}
}

const oneArchetype = `sites: { min: 1, max: 1 }
archetypes:
  - name: a
    headquarters: true
    typical_systems: 1
    buildings: [{ name: b, floors: 1 }]
    systems:
      sign-55: 1
`

// fakeCatalog is a small fictional catalog, so the refusal tests name no
// seeded product and a catalog rename cannot break them (#804): a 55-inch
// sign pinned to its panel, a room taking two screens and a bar, and a
// speaker no simulator profile serves, and a system served by a meeting service.
func fakeCatalog() Catalog {
	products := map[string]string{"t-panel-55": "display", "t-panel-75": "display", "t-player": "media-player",
		"t-bar": "video-bar", "t-horn": "speaker", "t-meetings": "meeting-service", "t-recorder": "recording-service"}
	parents := map[string]string{"av": "", "display": "av", "media-player": "av", "video-bar": "av", "speaker": "av",
		"service": "", "meeting-service": "service", "recording-service": "service"}
	standards := map[string]*template.Standard{
		"sign-55": {Slots: []template.Slot{
			{Name: "panel", AcceptedTypes: []string{"display"}, PinnedProducts: []string{"t-panel-55"}},
			{Name: "player", AcceptedTypes: []string{"media-player"}},
		}},
		"room": {Slots: []template.Slot{
			{Name: "screen", Quorum: new(2), AcceptedTypes: []string{"display"}},
			{Name: "bar", AcceptedTypes: []string{"video-bar"}},
		}},
		"served": {Slots: []template.Slot{
			{Name: "panel", AcceptedTypes: []string{"display"}},
			{Name: "meetings", AcceptedTypes: []string{"meeting-service"}},
		}},
	}
	return Catalog{
		Standard: func(name string) (*template.Standard, bool) {
			st, ok := standards[name]
			return st, ok
		},
		Product: func(name string) (string, bool) {
			ct, ok := products[name]
			return ct, ok
		},
		Simulated:  func(product string) bool { return product != "t-horn" },
		Within:     func(have, accepted string) bool { return within(parents, have, accepted) },
		SystemType: func(name string) bool { return name == "sign" || name == "meeting" },
		Pusher:     func(profile string) bool { return profile == "t-pusher" },
		Sender:     func(profile string) bool { return profile == "t-platform" },
	}
}

func countOf(cs []Count, name string) int {
	for _, c := range cs {
		if c.Name == name {
			return c.Count
		}
	}
	return 0
}

func TestWithin(t *testing.T) {
	parents := map[string]string{"av": "", "display": "av", "lcd": "display", "loop-a": "loop-b", "loop-b": "loop-a"}
	for _, tc := range []struct {
		have, accepted string
		want           bool
	}{
		{"lcd", "lcd", true},
		{"lcd", "display", true},
		{"lcd", "av", true},
		{"display", "lcd", false},
		{"unknown", "av", false},
		{"loop-a", "av", false}, // a cycle ends
	} {
		if got := within(parents, tc.have, tc.accepted); got != tc.want {
			t.Errorf("within(%s, %s) = %v, want %v", tc.have, tc.accepted, got, tc.want)
		}
	}
}

// Every planned system says which slot each of its components fills, as the
// manifest names the product for the slot, and the staffing is exactly the
// components it takes: the seed staffs each slot from it.
func TestResolveStaffsEverySlotWithItsProduct(t *testing.T) {
	m, cat := corporate(t)
	p, err := Resolve(m, cat, 100)
	if err != nil {
		t.Fatal(err)
	}
	fills := map[string]map[string]string{}
	for _, st := range m.Standards {
		fills[st.Name.Name] = map[string]string{}
		for slot, ref := range st.Products {
			fills[st.Name.Name][slot] = ref.Name
		}
		for member, ref := range st.Members {
			fills[st.Name.Name][member] = ref.Name
		}
	}
	for _, s := range p.allSystems() {
		perProduct := map[string]int{}
		for _, f := range s.Slots {
			if want := fills[s.Standard][f.Slot]; f.Product != want || f.Count < 1 {
				t.Fatalf("system %s staffs %s with %d %s, want the manifest's %s", s.Name, f.Slot, f.Count, f.Product, want)
			}
			perProduct[f.Product] += f.Count
		}
		for _, c := range s.Components {
			if perProduct[c.Name] != c.Count {
				t.Fatalf("system %s takes %d %s but staffs %d", s.Name, c.Count, c.Name, perProduct[c.Name])
			}
			delete(perProduct, c.Name)
		}
		if len(perProduct) > 0 {
			t.Fatalf("system %s staffs products it does not take: %v", s.Name, perProduct)
		}
	}
}

// Each site's outpost is named for the site, so the plan's every site has a
// outpost of its own and two sites never share one.
func TestSiteOutpostIsNamedForItsSite(t *testing.T) {
	m, cat := corporate(t)
	p, err := Resolve(m, cat, 1000)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, s := range p.Sites {
		n := SiteOutpost(s.Name)
		if prev, ok := seen[n]; ok {
			t.Fatalf("sites %s and %s share the outpost %s", prev, s.Name, n)
		}
		seen[n] = s.Name
	}
	if got := SiteOutpost("regional-01"); got != "edge-regional-01" {
		t.Fatalf("SiteOutpost(regional-01) = %q, want edge-regional-01", got)
	}
}

// The corporate scenario declares its pushers like its devices (#1743): one
// booking service a site, each scoped to four of the site's systems, named
// for its site, and the plan prints how many without a token.
func TestCorporateDeclaresABookingServiceASite(t *testing.T) {
	m, cat := corporate(t)
	p, err := Resolve(m, cat, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range p.Sites {
		var booking []PusherPlan
		for _, ps := range s.Pushers {
			if ps.Pushes && !ps.HasAddress() {
				booking = append(booking, ps)
			}
		}
		if len(booking) != 1 {
			t.Fatalf("site %s has %d token pushers, want one booking service", s.Name, len(booking))
		}
		ps := booking[0]
		if ps.Name != s.Name+"-booking-1" || ps.Profile != "booking-service" {
			t.Errorf("site %s pusher = %s (%s), want %s-booking-1 (booking-service)", s.Name, ps.Name, ps.Profile, s.Name)
		}
		if len(ps.Systems) != min(4, len(s.Systems)) {
			t.Errorf("pusher %s is scoped to %d systems, want %d", ps.Name, len(ps.Systems), min(4, len(s.Systems)))
		}
		own := map[string]bool{}
		for _, sys := range s.Systems {
			own[sys.Name] = true
		}
		seen := map[string]bool{}
		for _, sys := range ps.Systems {
			if !own[sys] || seen[sys] {
				t.Errorf("pusher %s is scoped to %s, which is not a distinct system of site %s", ps.Name, sys, s.Name)
			}
			seen[sys] = true
		}
	}
	want := []Count{{"booking-service", len(p.Sites)}}
	for _, svc := range m.Services {
		want = append(want, Count{svc.Profile.Name, 1})
	}
	if !reflect.DeepEqual(p.Pushers, want) {
		t.Errorf("plan pushers = %v, want %v", p.Pushers, want)
	}
	var b bytes.Buffer
	if err := WritePlan(&b, p); err != nil {
		t.Fatal(err)
	}
	if out := b.String(); !strings.Contains(out, "PUSHER") || !strings.Contains(out, "booking-service") {
		t.Errorf("plan output does not list the pushers:\n%s", out)
	}
}

// The corporate scenario declares one meeting platform account for the whole
// fleet (#2790), a polled service that is also a signed-webhook sender: its
// profile's webhook face makes it one, and it is placed once at the
// headquarters covering every system of every site, none anywhere else.
func TestCorporateDeclaresOneMeetingPlatformForTheWholeFleet(t *testing.T) {
	m, cat := corporate(t)
	p, err := Resolve(m, cat, 100)
	if err != nil {
		t.Fatal(err)
	}
	var platform string
	for _, d := range m.Services {
		if d.Name.Name == "meeting" {
			platform = d.Profile.Name
		}
	}
	if platform == "" {
		t.Fatal("the corporate manifest declares no meeting service")
	}
	if cat.Sender == nil || !cat.Sender(platform) {
		t.Fatalf("the corporate manifest's meeting service declares profile %s, which the catalog names no webhook sender", platform)
	}
	var found []PusherPlan
	for i, s := range p.Sites {
		for _, ps := range s.Pushers {
			if ps.Webhook {
				if i != 0 {
					t.Errorf("site %s carries the webhook sender %s, want the headquarters only", s.Name, ps.Name)
				}
				found = append(found, ps)
			}
		}
	}
	if len(found) != 1 {
		t.Fatalf("the plan places %d webhook senders, want the one meeting platform", len(found))
	}
	ps := found[0]
	if ps.Name != p.Sites[0].Name+"-meeting-1" || ps.Profile != platform || !ps.Service {
		t.Errorf("sender = %s (%s, service %v), want %s-meeting-1 (%s), a polled service as well", ps.Name, ps.Profile, ps.Service, p.Sites[0].Name, platform)
	}
	if got, want := len(ps.Systems), roomsOf(p); got != want {
		t.Errorf("the platform speaks for %d rooms, want all %d of the fleet", got, want)
	}
}

// The corporate scenario declares one recording service for the whole fleet
// (#2757), a polled cloud service like the scheduling and meeting platforms:
// placed once at the headquarters covering every system of every site, and no
// standard carries a recorder of its own.
func TestCorporateDeclaresOneRecordingServiceForTheWholeFleet(t *testing.T) {
	m, cat := corporate(t)
	p, err := Resolve(m, cat, 100)
	if err != nil {
		t.Fatal(err)
	}
	var profile string
	for _, d := range m.Services {
		if d.Name.Name == "recording" {
			profile = d.Profile.Name
		}
	}
	if profile == "" {
		t.Fatal("the corporate manifest declares no recording service")
	}
	var placed []PusherPlan
	for i, s := range p.Sites {
		for _, ps := range s.Pushers {
			if ps.Profile != profile {
				continue
			}
			if i != 0 || !ps.Service || ps.Webhook {
				t.Errorf("site %s carries %s (service %v, webhook %v), want one polled service at the headquarters", s.Name, ps.Name, ps.Service, ps.Webhook)
			}
			placed = append(placed, ps)
		}
	}
	if len(placed) != 1 || len(placed[0].Systems) != roomsOf(p) {
		t.Fatalf("recording services placed %v, want one covering all %d rooms", placed, roomsOf(p))
	}
	for _, st := range m.Standards {
		if _, ok := st.Products["recorder"]; ok {
			t.Errorf("standard %s names a recorder product, want the recording service to be the account's one component", st.Name.Name)
		}
	}
}

// A webhook sender is a component the site's simulator serves beside the
// site's own (#1747), so the count a site's bring-up waits for includes it,
// while a service that only pushes, which answers at no address, adds nothing.
func TestASiteSimulatesItsWebhookSendersBesideItsComponents(t *testing.T) {
	m, cat := corporate(t)
	p, err := Resolve(m, cat, 100)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for i, s := range p.Sites {
		want := s.Totals.Components - s.Totals.Passive // a passive product is placed, never simulated (#2932)
		if i == 0 {
			want += len(m.Services) // the headquarters also runs the fleet's services, each answering at an address (#2765, #2790, #2757, #3633)
		}
		if got := s.Simulated(); got != want {
			t.Errorf("site %s simulates %d components, want %d: its %d and the fleet's services if it is the headquarters", s.Name, got, want, s.Totals.Components)
		}
		total += s.Simulated()
	}
	if got := p.Simulated(); got != total {
		t.Errorf("plan simulates %d components, want the sum of its sites' %d", got, total)
	}
}

// A declaration whose systems are omitted is scoped to every system of its
// site, and a profile with a webhook face places as a webhook sender.
func TestResolveOmittedSystemsScopesEverySystem(t *testing.T) {
	m, err := Parse("t.yaml", []byte(`name: t
standards:
  - name: sign-55
    system_type: sign
    products:
      panel: t-panel-55
      player: t-player
`+oneArchetype+`pushers:
  - name: book
    profile: t-pusher
    per_site: 1
    systems: 2
  - name: plat
    profile: t-platform
    per_site: 1
`))
	if err != nil {
		t.Fatal(err)
	}
	p, err := Resolve(m, fakeCatalog(), 5)
	if err != nil {
		t.Fatal(err)
	}
	ps := p.Sites[0].Pushers
	if len(ps) != 2 || ps[0].Webhook || !ps[1].Webhook {
		t.Fatalf("pushers = %+v, want a token pusher then a webhook sender", ps)
	}
	want := []string{"a-sign-55-1", "a-sign-55-2", "a-sign-55-3", "a-sign-55-4", "a-sign-55-5"}
	if !reflect.DeepEqual(ps[1].Systems, want) {
		t.Errorf("sender systems = %v, want %v", ps[1].Systems, want)
	}
}

// Two pushers at a site take different systems while the site has enough.
func TestResolveSharesASitesSystemsAmongItsPushers(t *testing.T) {
	m, err := Parse("t.yaml", []byte(`name: t
standards:
  - name: sign-55
    system_type: sign
    products:
      panel: t-panel-55
      player: t-player
`+oneArchetype+`pushers:
  - name: book
    profile: t-pusher
    per_site: 2
    systems: 2
`))
	if err != nil {
		t.Fatal(err)
	}
	p, err := Resolve(m, fakeCatalog(), 5)
	if err != nil {
		t.Fatal(err)
	}
	ps := p.Sites[0].Pushers
	if len(ps) != 2 || ps[0].Name != "a-book-1" || ps[1].Name != "a-book-2" {
		t.Fatalf("pushers = %+v, want a-book-1 and a-book-2", ps)
	}
	got := append(append([]string{}, ps[0].Systems...), ps[1].Systems...)
	want := []string{"a-sign-55-1", "a-sign-55-2", "a-sign-55-3", "a-sign-55-4"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("pusher systems = %v, want %v", got, want)
	}
}

// A pusher declaration is refused, at its line, when it could not push: no
// systems to scope it to, a profile with no push face or none at all, no
// pushers a site, or a name that is not one.
func TestValidateChecksPushers(t *testing.T) {
	base := `name: t
standards:
  - name: sign-55
    system_type: sign
    products:
      panel: t-panel-55
      player: t-player
` + oneArchetype + "pushers:\n"
	pusher := func(name, prof string, perSite, systems int) string {
		return fmt.Sprintf("  - name: %s\n    profile: %s\n    per_site: %d\n    systems: %d\n", name, prof, perSite, systems)
	}
	sender := "  - name: plat\n    profile: t-platform\n    per_site: 1\n"
	for _, ok := range []string{base + pusher("book", "t-pusher", 1, 4), base + sender} {
		if m, err := Parse("t.yaml", []byte(ok)); err != nil {
			t.Fatal(err)
		} else if err := Validate(m, fakeCatalog()); err != nil {
			t.Fatalf("a pusher declaration is refused: %v", err)
		}
	}
	for _, tc := range []struct{ name, yaml, want string }{
		{"no systems", base + pusher("book", "t-pusher", 1, 0), `t.yaml:17: pusher "book" has no systems to scope it to`},
		{"no push face", base + pusher("book", "t-panel", 1, 2), `t.yaml:18: profile "t-panel" of pusher "book" has no push face and no webhook face`},
		{"unknown profile", base + pusher("book", "t-nope", 1, 2), `t.yaml:18: profile "t-nope" of pusher "book" has no push face`},
		{"none a site", base + pusher("book", "t-pusher", 0, 2), `t.yaml:17: pusher "book" has per_site 0`},
		{"bad name", base + pusher("Book_1", "t-pusher", 1, 2), `t.yaml:17: pusher name "Book_1" is not a name`},
		{"twice", base + pusher("book", "t-pusher", 1, 2) + pusher("book", "t-pusher", 1, 2), `t.yaml:21: pusher "book" is declared twice (first on line 17)`},
		{"unknown field", base + pusher("book", "t-pusher", 1, 2) + "    token: x\n", `unknown field "token"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := Parse("t.yaml", []byte(tc.yaml))
			if err == nil {
				err = Validate(m, fakeCatalog())
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error containing %q", err, tc.want)
			}
		})
	}
}

// The corporate lab's second faces (#2649, #2754): every mr86 system's
// main-display fill is marked for its control face (the boardroom display
// takes commands), every divisible-conference system's video-bar fill for
// its control socket (the bar talks over two protocols), every people-counter
// fill for its raw-TCP head-count band (#2757), every conference PDU for its
// switching face (#2915, so a console reboots an outlet), every conference switch for its
// web API (#4168, so a console turns a port's power off and on), and no other fill
// of any system is.
func TestCorporateControlsOnlyTheBoardroomDisplaysAndConferenceBars(t *testing.T) {
	m, cat := corporate(t)
	p, err := Resolve(m, cat, 100)
	if err != nil {
		t.Fatal(err)
	}
	boardrooms, conferences := 0, 0
	for _, s := range p.allSystems() {
		for _, f := range s.Slots {
			display := s.Standard == "mr86" && f.Slot == "main-display"
			bar := s.Standard == "divisible-conference" && f.Slot == "video-bar"
			counter := s.Standard == "divisible-conference" && f.Slot == "people-counter"
			pdu := s.Standard == "divisible-conference" && f.Slot == "power"
			sw := s.Standard == "divisible-conference" && f.Slot == "network-switch"
			if f.Control != (display || bar || counter || pdu || sw) {
				t.Fatalf("system %s (%s) slot %s: control = %v, want %v", s.Name, s.Standard, f.Slot, f.Control, display || bar || counter || pdu || sw)
			}
			if display {
				boardrooms++
			}
			if bar {
				conferences++
			}
		}
	}
	if boardrooms == 0 || conferences == 0 {
		t.Fatalf("at 100 systems %d boardroom displays and %d conference bars are controlled, want some of each", boardrooms, conferences)
	}
}

// #2728: a scenario may declare a health storyline, the past a lab seeded with
// --health-history carries: a window of days, and the stretches its showcase
// rooms spent away from healthy, each with the alarm that explained it.
func TestValidateChecksHealthHistory(t *testing.T) {
	base := `name: t
standards:
  - name: sign-55
    system_type: sign
    products:
      panel: t-panel-55
      player: t-player
` + oneArchetype
	stretch := func(system string, daysAgo, minutes int, health string) string {
		return fmt.Sprintf("    - system: %s\n      component: panel-1\n      rule: reachability-lost\n      instance: snmp\n      severity: high\n      message: Reachability lost\n      health: %s\n      days_ago: %d\n      minutes: %d\n",
			system, health, daysAgo, minutes)
	}
	block := func(days int, stretches ...string) string {
		return fmt.Sprintf("health_history:\n  days: %d\n  stretches:\n%s", days, strings.Join(stretches, ""))
	}
	good := base + block(30, stretch("hq-sign-1", 12, 40, "degraded"), stretch("hq-sign-1", 4, 15, "outage"))
	m, err := Parse("t.yaml", []byte(good))
	if err != nil {
		t.Fatal(err)
	}
	if err := Validate(m, fakeCatalog()); err != nil {
		t.Fatalf("a health storyline is refused: %v", err)
	}
	if m.HealthHistory == nil || m.HealthHistory.Days != 30 || len(m.HealthHistory.Stretches) != 2 {
		t.Fatalf("parsed storyline = %+v, want 30 days and two stretches", m.HealthHistory)
	}
	if s := m.HealthHistory.Stretches[0]; s.System.Name != "hq-sign-1" || s.Component.Name != "panel-1" || s.Rule.Name != "reachability-lost" ||
		s.Instance != "snmp" || s.Severity != "high" || s.Health != "degraded" || s.DaysAgo != 12 || s.Minutes != 40 {
		t.Errorf("first stretch = %+v", s)
	}
	for _, tc := range []struct{ name, yaml, want string }{
		{"no days", base + block(0, stretch("hq-sign-1", 1, 5, "degraded")), "health_history days 0"},
		{"past the window the health read serves", base + block(31, stretch("hq-sign-1", 1, 5, "degraded")), "health_history days 31"},
		{"healthy is not a stretch", base + block(30, stretch("hq-sign-1", 2, 5, "healthy")), `health "healthy"`},
		{"not a health", base + block(30, stretch("hq-sign-1", 2, 5, "broken")), `health "broken"`},
		{"before the window", base + block(30, stretch("hq-sign-1", 30, 5, "degraded")), "days_ago 30"},
		{"no length", base + block(30, stretch("hq-sign-1", 2, 0, "degraded")), "minutes 0"},
		{"past the window's end", base + block(30, stretch("hq-sign-1", 1, 24*60, "degraded")), "past the end of the window"},
		{"overlapping", base + block(30, stretch("hq-sign-1", 2, 60*30, "degraded"), stretch("hq-sign-1", 1, 5, "outage")), "overlaps"},
		{"no system", base + block(30, stretch("", 2, 5, "degraded")), "names no system"},
		{"unknown field", base + block(30, stretch("hq-sign-1", 2, 5, "degraded")+"      colour: red\n"), `unknown field "colour"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := Parse("t.yaml", []byte(tc.yaml))
			if err == nil {
				err = Validate(m, fakeCatalog())
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error containing %q", err, tc.want)
			}
		})
	}
}

// The shipped corporate storyline names rooms its plan has at the sizes the
// marketing shots and the perf labs run, so a lab seeded with it never names a
// room that is not there.
func TestShippedCorporateHealthHistoryNamesItsRooms(t *testing.T) {
	m, err := Shipped("corporate")
	if err != nil {
		t.Fatal(err)
	}
	if m.HealthHistory == nil || len(m.HealthHistory.Stretches) == 0 {
		t.Fatal("corporate declares no health storyline")
	}
	cat, err := ShippedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Resolve(m, cat, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if missing := plan.MissingStorylineSystems(m.HealthHistory); len(missing) > 0 {
		t.Errorf("the storyline names systems a 1000-system plan lacks: %v", missing)
	}
}

// The storyline holds at the learner's size (#2932): a stretch on a room a
// small lab has not says from which size it is told (from_systems), and is
// the smallest size that places its room, so --health-history resolves at 20
// with the stretches its plan can hold.
func TestShippedCorporateHealthHistoryHoldsAtEverySize(t *testing.T) {
	m, cat := corporate(t)
	plan := func(n int) *Plan {
		t.Helper()
		p, err := Resolve(m, cat, n)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, n := range []int{20, 300} {
		if missing := plan(n).MissingStorylineSystems(m.HealthHistory.At(n)); len(missing) > 0 {
			t.Errorf("at %d the storyline names systems the plan lacks: %v", n, missing)
		}
	}
	if got := len(m.HealthHistory.At(20).Stretches); got == 0 || got == len(m.HealthHistory.Stretches) {
		t.Errorf("at 20 the storyline tells %d of its %d stretches, want the ones a 20-system lab holds", got, len(m.HealthHistory.Stretches))
	}
	scoped := 0
	for _, s := range m.HealthHistory.Stretches {
		if s.FromSystems == 0 {
			continue
		}
		scoped++
		one := &HealthHistory{Days: m.HealthHistory.Days, Stretches: []Stretch{s}}
		if missing := plan(s.FromSystems).MissingStorylineSystems(one); len(missing) > 0 {
			t.Errorf("the stretch on %s is told from %d systems, which places no %v", s.System.Name, s.FromSystems, missing)
		}
		if missing := plan(s.FromSystems - 1).MissingStorylineSystems(one); len(missing) == 0 {
			t.Errorf("the stretch on %s is told from %d systems, but %d already places it", s.System.Name, s.FromSystems, s.FromSystems-1)
		}
	}
	if scoped == 0 {
		t.Error("no stretch is scoped to a size, so the storyline cannot hold at 20")
	}
}

// A scenario's polled service is one account for the whole fleet (#2765): one
// component at the headquarters, however many sites, covering every system of
// every site, and no other site carries one.
func TestCorporatePlacesOneSchedulingServiceForTheWholeFleet(t *testing.T) {
	m, cat := corporate(t)
	p, err := Resolve(m, cat, 300)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Sites) < 3 {
		t.Fatalf("a 300-system plan has %d sites", len(p.Sites))
	}
	var found []PusherPlan
	for i, s := range p.Sites {
		for _, ps := range s.Pushers {
			if !ps.Service {
				continue
			}
			if i != 0 {
				t.Errorf("site %s carries the polled service %s, want the headquarters only", s.Name, ps.Name)
			}
			if ps.Profile == m.Services[0].Profile.Name {
				found = append(found, ps)
			}
		}
	}
	if len(found) != 1 {
		t.Fatalf("the plan places %d scheduling services, want one", len(found))
	}
	if got, want := len(found[0].Systems), roomsOf(p); got != want {
		t.Errorf("the service covers %d systems, want all %d", got, want)
	}
	w, err := SiteWorld(m, cat, p, p.Sites[0].Name)
	if err != nil {
		t.Fatal(err)
	}
	var covers int
	for _, svc := range w.Services {
		if svc.Name == found[0].Name {
			covers = len(svc.Covers)
		}
	}
	if covers != roomsOf(p) {
		t.Errorf("the headquarters' world covers %d rooms for the service, want %d", covers, roomsOf(p))
	}
	other, err := SiteWorld(m, cat, p, p.Sites[1].Name)
	if err != nil {
		t.Fatal(err)
	}
	for _, svc := range other.Services {
		if svc.Name == found[0].Name {
			t.Errorf("site %s's world holds the account's service", p.Sites[1].Name)
		}
	}
}

// A service entry may carry the label its component reads as (#2757); the plan
// hands it on, and the shipped corporate account-wide services each declare one.
func TestServicesCarryTheirLabelIntoThePlan(t *testing.T) {
	m, err := Shipped("corporate")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := ShippedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Resolve(m, cat, 3)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	for _, s := range m.Services {
		if s.Label == "" {
			t.Errorf("service %s declares no label", s.Name.Name)
		}
		want[fmt.Sprintf("%s-%s-1", plan.Sites[0].Name, s.Name.Name)] = s.Label
	}
	got := map[string]string{}
	for _, p := range plan.Sites[0].Pushers {
		if p.Service {
			got[p.Name] = p.Label
		}
	}
	if len(got) != len(want) {
		t.Fatalf("plan has services %v, manifest has %v", got, want)
	}
	for n, l := range want {
		if got[n] != l {
			t.Errorf("service %s planned with label %q, want %q", n, got[n], l)
		}
	}
}

// roomsOf is how many rooms a plan places: a room two systems share is one.
func roomsOf(p *Plan) int {
	rooms := map[string]bool{}
	for _, s := range p.allSystems() {
		rooms[s.Room] = true
	}
	return len(rooms)
}

// A room a sign shares is one room to the fleet's polled services (#2934): the
// scheduling, meeting and recording accounts list it once, by the system the
// plan put there first, so a shared room's bookings and recordings are not
// counted twice and the sign carries none of its own.
func TestServicesCoverASharedRoomOnce(t *testing.T) {
	m, cat := corporate(t)
	p, err := Resolve(m, cat, 20)
	if err != nil {
		t.Fatal(err)
	}
	roomOf := map[string]string{}
	for _, s := range p.allSystems() {
		roomOf[s.Name] = s.Room
	}
	if roomOf["hq-ds55-1"] == "" || roomOf["hq-ds55-1"] != roomOf["hq-divisible-conference-1"] {
		t.Fatalf("the sign is in %q and the conference room in %q, want one room", roomOf["hq-ds55-1"], roomOf["hq-divisible-conference-1"])
	}
	services := 0
	for _, ps := range p.Sites[0].Pushers {
		if !ps.Service {
			continue
		}
		services++
		seen := map[string]string{}
		for _, sys := range ps.Systems {
			if other, ok := seen[roomOf[sys]]; ok {
				t.Errorf("%s covers the room %s twice, as %s and %s", ps.Name, roomOf[sys], other, sys)
			}
			seen[roomOf[sys]] = sys
		}
		if seen[roomOf["hq-ds55-1"]] != "hq-divisible-conference-1" {
			t.Errorf("%s covers the shared room as %q, want the conference room's system", ps.Name, seen[roomOf["hq-ds55-1"]])
		}
	}
	if services == 0 {
		t.Fatal("the plan places no polled service")
	}
}

// A slot that asks for a service is filled by the scenario's own service,
// through its link to each system, so no component is planned for it.
func TestAServicesSlotPlansNoComponent(t *testing.T) {
	m, err := Parse("t.yaml", []byte(`
name: t
standards:
  - name: served
    system_type: meeting
    products:
      panel: t-panel-55
`+strings.ReplaceAll(oneArchetype, "sign-55", "served")+`services:
  - name: meetings
    profile: t-meetings
`))
	if err != nil {
		t.Fatal(err)
	}
	p, err := Resolve(m, fakeCatalog(), 1)
	if err != nil {
		t.Fatal(err)
	}
	slots := p.allSystems()[0].Slots
	if len(slots) != 1 || slots[0].Slot != "panel" {
		t.Errorf("the system plans %+v, want its panel alone", slots)
	}
}
