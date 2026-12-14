package scenario

import (
	"bytes"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func university(t *testing.T) (*Manifest, Catalog) {
	t.Helper()
	m, err := Shipped("university")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := ShippedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	return m, cat
}

func resolveUniversity(t *testing.T, size int) *Plan {
	t.Helper()
	m, cat := university(t)
	p, err := Resolve(m, cat, size)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// teaching is the standards a university teaches in (#3052): the classroom's
// small, medium and large variants, the lecture hall, the active-learning room
// and the hybrid seminar room.
var teaching = map[string]bool{"small-classroom": true, "medium-classroom": true, "large-classroom": true, "lecture-hall": true, "training-room": true, "mr75": true}

func TestUniversityValidates(t *testing.T) {
	m, cat := university(t)
	if err := Validate(m, cat); err != nil {
		t.Fatalf("the university manifest is refused:\n%v", err)
	}
}

// --plan resolves the same plan every run, at the learner's size and at 1,000.
func TestUniversityResolvesTheSamePlanEveryRun(t *testing.T) {
	for _, size := range []int{20, 1000} {
		a, b := resolveUniversity(t, size), resolveUniversity(t, size)
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("two resolutions at %d differ", size)
		}
		var wa, wb bytes.Buffer
		if err := WritePlan(&wa, a); err != nil {
			t.Fatal(err)
		}
		if err := WritePlan(&wb, b); err != nil {
			t.Fatal(err)
		}
		if wa.String() != wb.String() {
			t.Fatalf("two printed plans at %d differ", size)
		}
		if a.Totals.Systems != size {
			t.Errorf("the plan at %d holds %d systems", size, a.Totals.Systems)
		}
	}
}

// Teaching spaces are the bulk of every size, across the fleet and at every
// site big enough to hold a handful of rooms.
func TestUniversityTeachingSpacesAreTheMajorityAtEverySize(t *testing.T) {
	for _, size := range []int{3, 5, 20, 100, 300, 500, 1000, 3000} {
		p := resolveUniversity(t, size)
		taught := func(ss []SystemPlan) int {
			n := 0
			for _, s := range ss {
				if teaching[s.Standard] {
					n++
				}
			}
			return n
		}
		if n := taught(p.allSystems()); 2*n <= p.Totals.Systems {
			t.Errorf("at %d systems %d are teaching spaces, not a majority", size, n)
		}
		for _, site := range p.Sites {
			if len(site.Systems) >= 5 && 2*taught(site.Systems) <= len(site.Systems) {
				t.Errorf("at %d systems site %s teaches in %d of %d rooms", size, site.Name, taught(site.Systems), len(site.Systems))
			}
		}
	}
}

// Every size holds the breadth (#3052, the architect's ruling): at 20 systems
// the main campus (most of the rooms, a room of every standard and one in
// every building), one satellite campus and one research station; and every
// one of them grows with the size, the main campus keeping the most, until the
// manifest's most sites.
func TestUniversityHasEveryKindOfCampusAtEverySizeAndEachGrows(t *testing.T) {
	m, _ := university(t)
	p := resolveUniversity(t, 20)
	if got := siteNames(p); !reflect.DeepEqual(got, []string{"main", "satellite-01", "station-01"}) {
		t.Fatalf("at 20 systems the sites are %v, want the main campus, a satellite and a station", got)
	}
	for _, s := range m.Standards {
		have := 0
		for _, sys := range p.Sites[0].Systems {
			if sys.Standard == s.Name.Name {
				have++
			}
		}
		if have == 0 {
			t.Errorf("at 20 systems the main campus holds no %s", s.Name.Name)
		}
	}
	held := map[string]int{}
	for _, s := range p.Sites[0].Systems {
		held[s.Building]++
	}
	for _, b := range p.Sites[0].Buildings {
		if held[b.Name] == 0 {
			t.Errorf("at 20 systems building %s holds no room", b.Name)
		}
	}
	sizeOf := func(p *Plan, site string) int {
		for _, s := range p.Sites {
			if s.Name == site {
				return len(s.Systems)
			}
		}
		return 0
	}
	prev := p
	for _, size := range []int{100, 300, 1000} {
		q := resolveUniversity(t, size)
		for _, site := range []string{"main", "satellite-01", "station-01"} {
			if sizeOf(q, site) <= sizeOf(prev, site) {
				t.Errorf("site %s holds %d systems at %d, no more than its %d at %d", site, sizeOf(q, site), size, sizeOf(prev, site), prev.Size)
			}
		}
		if 2*sizeOf(q, "main") <= size && len(q.Sites) <= 3 {
			t.Errorf("at %d systems the main campus holds %d, not most of them", size, sizeOf(q, "main"))
		}
		prev = q
	}
	if 2*sizeOf(p, "main") <= 20 {
		t.Errorf("at 20 systems the main campus holds %d, not most of them", sizeOf(p, "main"))
	}
	if got := len(resolveUniversity(t, 1000).Sites); got != m.Sites.Max {
		t.Errorf("at 1000 systems the plan has %d sites, want the %d the manifest allows", got, m.Sites.Max)
	}
}

func siteNames(p *Plan) []string {
	var out []string
	for _, s := range p.Sites {
		out = append(out, s.Name)
	}
	return out
}

// The main campus's buildings are its colleges and shared facilities, each
// labelled for what it is, and its first lecture hall stands on the first
// floor of the first college building at every size.
func TestUniversityMainCampusIsItsCollegesAndSharedFacilities(t *testing.T) {
	for _, size := range []int{20, 1000} {
		p := resolveUniversity(t, size)
		var labels []string
		for _, b := range p.Sites[0].Buildings {
			labels = append(labels, b.Label)
		}
		want := []string{"Engineering", "Arts and Sciences", "Business", "Law", "Library", "Student Union", "Administration"}
		if !reflect.DeepEqual(labels, want) {
			t.Errorf("at %d the main campus's buildings are %v, want %v", size, labels, want)
		}
		hall, ok := p.Pick(Role{Archetype: "main", Standard: "lecture-hall", System: 1})
		if !ok || hall.System != "main-lecture-hall-1" || !strings.HasPrefix(hall.Room, "main-engineering-1-") {
			t.Errorf("at %d the first lecture hall is %+v, want main-lecture-hall-1 on the engineering building's first floor", size, hall)
		}
	}
}

// Teaching spaces book by the semester timetable; lecture halls record most
// sessions; study rooms take walk-ins into the evening on no timetable; the
// event space keeps corporate's conference room knobs.
func TestUniversityCalendarBooksTeachingSpacesByTheTimetable(t *testing.T) {
	m, _ := university(t)
	for std := range teaching {
		k, ok := m.MeetingKnobs(std)
		if !ok || k.Timetable == nil {
			t.Fatalf("%s books by no timetable", std)
		}
		if err := k.Validate(); err != nil {
			t.Errorf("%s: %v", std, err)
		}
		var lengths []int
		for _, b := range k.Timetable.Blocks {
			lengths = append(lengths, b.Minutes)
		}
		if !reflect.DeepEqual(lengths, []int{50, 75}) {
			t.Errorf("%s's periods run %v minutes, want 50 and 75", std, lengths)
		}
	}
	if k, _ := m.MeetingKnobs("lecture-hall"); k.RecordingRate < 0.8 {
		t.Errorf("a lecture hall records %v of its sessions, want most", k.RecordingRate)
	}
	study, _ := m.MeetingKnobs("huddle-room")
	if study.Timetable != nil || study.Hours.End < 21 || study.WalkInRate < 0.3 {
		t.Errorf("a study room's knobs are %+v, want walk-ins into the evening and no timetable", study)
	}
	corp, _ := corporate(t)
	want, _ := corp.MeetingKnobs("divisible-conference")
	if got, _ := m.MeetingKnobs("divisible-conference"); !reflect.DeepEqual(got, want) {
		t.Errorf("the event space's knobs are %+v, want corporate's conference room's %+v", got, want)
	}
	// The site world hands the simulator the timetable with the knobs.
	cat, _ := ShippedCatalog()
	p := resolveUniversity(t, 20)
	w, err := SiteWorld(m, cat, p, "main")
	if err != nil {
		t.Fatal(err)
	}
	if w.Meetings["medium-classroom"].Timetable == nil || w.Meetings["small-classroom"].Timetable == nil {
		t.Error("the main campus's world carries the classroom's knobs without their timetable")
	}
}

// Every room of the fleet sits in the refresh wave, the same place every run,
// and the bands hold the wave's shares and their age ranges; the pinned
// showcase rooms sit in their bands at every size.
func TestUniversityLifecycleSpreadIsDeterministicAndShaped(t *testing.T) {
	m, _ := university(t)
	p := resolveUniversity(t, 1000)
	again := resolveUniversity(t, 1000)
	bands := map[string]int{}
	for i, s := range p.allSystems() {
		lc := s.Lifecycle
		if lc == nil {
			t.Fatalf("%s carries no lifecycle", s.Name)
		}
		if other := again.allSystems()[i].Lifecycle; *other != *lc {
			t.Fatalf("%s's lifecycle differs between two resolutions: %+v, %+v", s.Name, lc, other)
		}
		bands[lc.Band]++
		life := lc.RefreshYears * 365
		switch lc.Band {
		case BandNew:
			if lc.AgeDays < 0 || lc.AgeDays >= 365 {
				t.Errorf("%s is new at %d days old", s.Name, lc.AgeDays)
			}
		case BandMid:
			if lc.AgeDays < 365 || lc.AgeDays >= life {
				t.Errorf("%s is mid-life at %d days of a %d-day refresh cycle", s.Name, lc.AgeDays, life)
			}
		case BandPast:
			if lc.AgeDays < life || lc.AgeDays >= life+2*365 {
				t.Errorf("%s is past its refresh at %d days of a %d-day refresh cycle", s.Name, lc.AgeDays, life)
			}
		default:
			t.Errorf("%s is in band %q", s.Name, lc.Band)
		}
	}
	w := m.Lifecycle.Wave
	for band, share := range map[string]int{BandNew: w.New, BandMid: w.Mid, BandPast: w.Past} {
		got := 100 * bands[band] / p.Totals.Systems
		if got < share-5 || got > share+5 {
			t.Errorf("band %s holds %d%% of the fleet, want about %d%%", band, got, share)
		}
	}
	for _, size := range []int{20, 1000} {
		q := resolveUniversity(t, size)
		for _, pin := range m.Lifecycle.Pinned {
			found := false
			for _, s := range q.allSystems() {
				if s.Name == pin.System.Name {
					found = true
					if s.Lifecycle.Band != pin.Band {
						t.Errorf("at %d %s is %s, pinned %s", size, s.Name, s.Lifecycle.Band, pin.Band)
					}
				}
			}
			if !found {
				t.Errorf("at %d the plan has no %s to pin", size, pin.System.Name)
			}
		}
	}
}

// A room's install date is its age before the seed, and a component's
// warranty ends its product's manufacturer term after that install, not a
// room's or an integrator's (#3052's ruling).
func TestALifecycleDatesTheInstallAndTheProductsWarranty(t *testing.T) {
	asOf := time.Date(2026, 12, 4, 15, 0, 0, 0, time.UTC)
	in := SystemLifecycle{Band: BandMid, AgeDays: 400, RefreshYears: 7}.Installed(asOf)
	if got := LifecycleDate(in); got != "2025-10-30" {
		t.Errorf("install date %s, want 2025-10-30", got)
	}
	if got := (ProductLife{WarrantyYears: 3}).WarrantyEnd(in); got != "2028-10-30" {
		t.Errorf("a three-year term from that install ends %s, want 2028-10-30", got)
	}
}

// Every product the university places carries its manufacturer's warranty
// term, and its end of support and end of life are fixed calendar dates on the
// product, shared by every unit of it; the faulted lecture hall's projector's
// product reached its end of life before the lab was written, so the refresh
// conversation has a date in the past to point at.
func TestUniversityDeclaresEveryPlacedProductsLifecycle(t *testing.T) {
	p := resolveUniversity(t, 1000)
	for _, c := range p.Totals.Products {
		pl, ok := p.ProductLife(c.Name)
		if !ok || pl.WarrantyYears < 1 {
			t.Errorf("product %s carries no manufacturer warranty term: %+v", c.Name, pl)
		}
	}
	hall, placed := p.Pick(Role{Archetype: "main", Standard: "lecture-hall", System: 1, Slot: "projection", N: 1})
	if !placed {
		t.Fatal("the plan places no projector in the first lecture hall")
	}
	proj, ok := p.ProductLife(hall.Product)
	if !ok || proj.EndOfLife == "" || proj.EndOfLife >= "2026-12-04" || proj.EndOfSupport == "" || proj.EndOfSupport > proj.EndOfLife {
		t.Errorf("the lecture hall projector's product life is %+v, want an end of support and an end of life before 2026-12-04", proj)
	}
}

// Corporate declares no lifecycle, so its plan is unchanged by one.
func TestCorporateDeclaresNoLifecycle(t *testing.T) {
	m, cat := corporate(t)
	p, err := Resolve(m, cat, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range p.allSystems() {
		if s.Lifecycle != nil {
			t.Fatalf("corporate's %s carries a lifecycle", s.Name)
		}
	}
	var b bytes.Buffer
	if err := WritePlan(&b, p); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.String(), "REFRESH WAVE") {
		t.Error("corporate's plan prints a refresh wave it does not declare")
	}
}

func TestUniversityPlanPrintsItsRefreshWave(t *testing.T) {
	var b bytes.Buffer
	if err := WritePlan(&b, resolveUniversity(t, 20)); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"scenario university (University): 20 systems", "REFRESH WAVE", BandNew, BandMid, BandPast} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("the plan lacks %q:\n%s", want, b.String())
		}
	}
}

func TestValidateChecksTheLifecycleBlock(t *testing.T) {
	_, cat := university(t)
	base := func() *Manifest {
		mm, _ := Shipped("university")
		return mm
	}
	// A room's warranty is no longer a standard's: the product's term is.
	src := strings.Replace(shippedText(t, "university"), "lecture-hall: { refresh_years: 10 }", "lecture-hall: { refresh_years: 10, warranty_years: 5 }", 1)
	if _, err := Parse("university.yaml", []byte(src)); err == nil || !strings.Contains(err.Error(), "warranty_years") {
		t.Errorf("a standard's warranty_years: %v, want it refused", err)
	}
	for want, mut := range map[string]func(*Manifest){
		"add to 100":           func(m *Manifest) { m.Lifecycle.Wave.Past = 30 },
		"no lifecycle for":     func(m *Manifest) { m.Lifecycle.Standards = m.Lifecycle.Standards[1:] },
		"no standard":          func(m *Manifest) { m.Lifecycle.Standards[0].Standard.Name = "nope" },
		"refresh_years":        func(m *Manifest) { m.Lifecycle.Standards[0].RefreshYears = 1 },
		"warranty_years":       func(m *Manifest) { m.Lifecycle.Products[0].WarrantyYears = 0 },
		"no warranty term for": func(m *Manifest) { m.Lifecycle.Products = m.Lifecycle.Products[1:] },
		"places no product":    func(m *Manifest) { m.Lifecycle.Products[0].Product.Name = "no-such-product" },
		"end_of_life":          func(m *Manifest) { m.Lifecycle.Products[0].EndOfLife = "2025-13-01" },
		"after its end of life": func(m *Manifest) {
			m.Lifecycle.Products[0].EndOfSupport, m.Lifecycle.Products[0].EndOfLife = "2030-01-01", "2029-01-01"
		},
		"band":                  func(m *Manifest) { m.Lifecycle.Pinned[0].Band = "ancient" },
		"no system of the plan": func(m *Manifest) { m.Lifecycle.Pinned[0].System.Name = "main-lounge-1" },
		"given twice":           func(m *Manifest) { m.Lifecycle.Standards[1].Standard.Name = m.Lifecycle.Standards[0].Standard.Name },
	} {
		mm := base()
		mut(mm)
		err := Validate(mm, cat)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}

func TestValidateChecksTheTimetables(t *testing.T) {
	_, cat := university(t)
	for want, mut := range map[string]func(*Manifest){
		"names no timetable":       func(m *Manifest) { m.Calendar.Meetings[0].Timetable.Name = "quarter" },
		"timetable.blocks[0].days": func(m *Manifest) { m.Calendar.Timetables[0].Timetable.Blocks[0].Days = []string{"someday"} },
		"declared twice":           func(m *Manifest) { m.Calendar.Timetables = append(m.Calendar.Timetables, m.Calendar.Timetables[0]) },
	} {
		mm, _ := Shipped("university")
		mut(mm)
		err := Validate(mm, cat)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
	// A knob refuses a timetable inline: the manifest declares it once, by name.
	src := strings.Replace(shippedText(t, "university"), "      timetable: semester\n      booking_rate: 0.80", "      timetable: { blocks: [] }\n      booking_rate: 0.80", 1)
	if _, err := Parse("university.yaml", []byte(src)); err == nil || !strings.Contains(err.Error(), "timetable") {
		t.Errorf("an inline timetable: %v", err)
	}
}

func shippedText(t *testing.T, name string) string {
	t.Helper()
	b, err := shipped.ReadFile("manifests/" + name + ".yaml")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A university's classroom is one design in three sizes (#3052, #3391, the
// architect's rulings): small, medium and large are variants of the classroom
// standard, differing in the numbers. The small classroom is a flat panel and
// touch control; the medium one the projection room with two ceiling speakers
// and one wireless microphone; the large one the same chain with four speakers
// and two wireless microphones. Together they are the bulk of the teaching
// spaces at every size, the medium the most common.
func TestUniversityClassroomIsOneStandardInThreeSizes(t *testing.T) {
	staffs := func(p *Plan, std string) map[string]int {
		for _, sys := range p.allSystems() {
			if sys.Standard == std {
				got := map[string]int{}
				for _, f := range sys.Slots {
					got[f.Slot] = f.Count
				}
				return got
			}
		}
		return nil
	}
	p := resolveUniversity(t, 20)
	if got, want := staffs(p, "small-classroom"), map[string]int{"class-display": 1, "touch-control": 1, "lectern-pc": 1, "document-camera": 1}; !reflect.DeepEqual(got, want) {
		t.Errorf("a small classroom staffs %v, want %v", got, want)
	}
	want := map[string]int{"projection": 1, "podium-mic": 1, "instructor-mic": 1, "speakers": 2, "amplifier": 1,
		"video-switcher": 1, "control-system": 1, "touch-control": 1, "lectern-pc": 1, "document-camera": 1}
	if got := staffs(p, "medium-classroom"); !reflect.DeepEqual(got, want) {
		t.Errorf("a medium classroom staffs %v, want %v", got, want)
	}
	large := map[string]int{"projection": 1, "podium-mic": 1, "instructor-mic": 2, "speakers": 4, "amplifier": 1,
		"video-switcher": 1, "control-system": 1, "touch-control": 1, "lectern-pc": 1, "document-camera": 1}
	if got := staffs(resolveUniversity(t, 300), "large-classroom"); !reflect.DeepEqual(got, large) {
		t.Errorf("a large classroom staffs %v, want %v", got, large)
	}
	_, cat := university(t)
	for _, v := range []string{"small-classroom", "medium-classroom", "large-classroom"} {
		if st, ok := cat.Standard(v); !ok || st.Parent != "classroom" {
			t.Errorf("%s is not a variant of the classroom standard", v)
		}
	}
	for _, size := range []int{20, 300, 1000} {
		q := resolveUniversity(t, size)
		small, medium, large := countOf(q.Totals.Standards, "small-classroom"), countOf(q.Totals.Standards, "medium-classroom"), countOf(q.Totals.Standards, "large-classroom")
		taught := 0
		for std := range teaching {
			taught += countOf(q.Totals.Standards, std)
		}
		if 2*(small+medium+large) <= taught {
			t.Errorf("at %d systems %d small, %d medium and %d large classrooms of %d teaching spaces, want the classrooms the bulk", size, small, medium, large, taught)
		}
		for std := range teaching {
			if std != "medium-classroom" && countOf(q.Totals.Standards, std) >= medium {
				t.Errorf("at %d systems %s (%d) is no rarer than the medium classroom (%d)", size, std, countOf(q.Totals.Standards, std), medium)
			}
		}
	}
}

// The teaching gear goes where the tiers put it (#3176, the architect's
// ruling): a lectern PC and a document camera in every classroom and lecture
// hall, and the lecture-capture appliance and the assistive listening
// transmitter in the lecture halls alone, one of each, every room of a slot
// staffed with the one product the manifest names for it.
func TestUniversityTeachingGearFollowsTheTiers(t *testing.T) {
	p := resolveUniversity(t, 300)
	want := map[string][]string{
		"small-classroom":  {"document-camera", "lectern-pc"},
		"medium-classroom": {"document-camera", "lectern-pc"},
		"large-classroom":  {"document-camera", "lectern-pc"},
		"lecture-hall":     {"assistive-listening", "capture-appliance", "document-camera", "lectern-pc"},
	}
	gear := map[string]bool{"lectern-pc": true, "document-camera": true, "capture-appliance": true, "assistive-listening": true}
	product := map[string]string{}
	seen := map[string]bool{}
	for _, sys := range p.allSystems() {
		var got []string
		for _, f := range sys.Slots {
			if !gear[f.Slot] {
				continue
			}
			got = append(got, f.Slot)
			if was, ok := product[f.Slot]; (ok && was != f.Product) || f.Product == "" || f.Count != 1 {
				t.Errorf("%s staffs %s with %d of %q, want one of %q", sys.Name, f.Slot, f.Count, f.Product, was)
			}
			product[f.Slot] = f.Product
		}
		slices.Sort(got)
		if !slices.Equal(got, want[sys.Standard]) {
			t.Errorf("%s (%s) carries %v of the teaching gear, want %v", sys.Name, sys.Standard, got, want[sys.Standard])
		}
		seen[sys.Standard] = true
	}
	for std := range want {
		if !seen[std] {
			t.Errorf("no %s at 300 systems", std)
		}
	}
	if len(product) != len(gear) {
		t.Errorf("the gear staffed is %v, want all four slots", product)
	}
}
