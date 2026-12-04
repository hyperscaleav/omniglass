package scenario

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// A role is read back as written, and a malformed one is refused (#2932).
func TestParseRoleReadsEachPart(t *testing.T) {
	for in, want := range map[string]Role{
		"hq":                  {Archetype: "hq", System: 1, N: 1},
		"regional/mr65#2":     {Archetype: "regional", Standard: "mr65", System: 2, N: 1},
		"hq/auditorium/dsp":   {Archetype: "hq", Standard: "auditorium", System: 1, Slot: "dsp", N: 1},
		"hq/auditorium/spk#3": {Archetype: "hq", Standard: "auditorium", System: 1, Slot: "spk", N: 3},
		"hq/mr65#2/video-bar": {Archetype: "hq", Standard: "mr65", System: 2, Slot: "video-bar", N: 1},
	} {
		got, err := ParseRole(in)
		if err != nil || got != want {
			t.Errorf("ParseRole(%q) = %+v, %v; want %+v", in, got, err, want)
		}
		if got.String() != in {
			t.Errorf("%q reads back as %q", in, got.String())
		}
	}
	for _, bad := range []string{"", "/mr65", "hq/a/b/c", "hq/mr65#0", "hq/mr65#x", "hq/#2"} {
		if _, err := ParseRole(bad); err == nil {
			t.Errorf("ParseRole(%q) accepted", bad)
		}
	}
}

// A role picks the world's own names out of a plan: the site, a standard's
// k-th system and its room, a slot's n-th component; a role the size does not
// place picks nothing.
func TestPlanPickFindsWhatARoleNames(t *testing.T) {
	m, cat := corporate(t)
	p, err := Resolve(m, cat, 20)
	if err != nil {
		t.Fatal(err)
	}
	pick := func(s string) (Picked, bool) {
		t.Helper()
		r, err := ParseRole(s)
		if err != nil {
			t.Fatal(err)
		}
		return p.Pick(r)
	}
	if got, ok := pick("regional"); !ok || got.Site != "regional-01" || got.Location() != "regional-01" {
		t.Errorf("regional picks %+v %v", got, ok)
	}
	speakers := ""
	for _, st := range m.Standards {
		if st.Name.Name == "auditorium" {
			speakers = st.Products["speakers"].Name
		}
	}
	got, ok := pick("hq/auditorium/speakers#4")
	if !ok || got.System != "hq-auditorium-1" || got.Component != "hq-auditorium-1-speakers-4" || speakers == "" || got.Product != speakers || got.Location() != got.Room || got.Room == "" {
		t.Errorf("hq/auditorium/speakers#4 picks %+v %v", got, ok)
	}
	if got, ok := pick("hq/mr65#2"); !ok || got.System != "hq-mr65-2" || got.Component != "" {
		t.Errorf("hq/mr65#2 picks %+v %v", got, ok)
	}
	for _, none := range []string{"hq/mr86#2", "branch/mr75", "hq/auditorium/speakers#5", "hq/auditorium/nope", "nowhere"} {
		if got, ok := pick(none); ok {
			t.Errorf("%s picks %+v at 20 systems, want nothing", none, got)
		}
	}
}

// Scenes are one registry (#2932): each shipped scene by name, an unknown one
// refused naming the scenes there are.
func TestScenesAreOneRegistry(t *testing.T) {
	names := SceneNames()
	if !slices.Contains(names, "training") || !slices.Contains(names, "campus") {
		t.Fatalf("SceneNames() = %v, want training and campus among them", names)
	}
	if _, err := ShippedScene("training"); err != nil {
		t.Fatal(err)
	}
	if _, err := ShippedScene("nope"); !errors.Is(err, ErrUnknownScene) || !strings.Contains(err.Error(), "training") {
		t.Fatalf("ShippedScene(nope) = %v, want ErrUnknownScene naming training", err)
	}
}

// A role names a building of a site as <archetype>@<building> (#3052): the
// place a scoped grant is given on, read back as written; a building takes
// no standard after it.
func TestParseRoleReadsABuilding(t *testing.T) {
	got, err := ParseRole("main@engineering")
	if want := (Role{Archetype: "main", Building: "engineering", System: 1, N: 1}); err != nil || got != want {
		t.Fatalf("ParseRole(main@engineering) = %+v, %v; want %+v", got, err, want)
	}
	if got.String() != "main@engineering" {
		t.Errorf("main@engineering reads back as %q", got.String())
	}
	for _, bad := range []string{"main@", "@engineering", "main@engineering/classroom", "main@a@b"} {
		if _, err := ParseRole(bad); err == nil {
			t.Errorf("ParseRole(%q) accepted", bad)
		}
	}
}

// A building role picks the building's own name, which is its location; a
// building the archetype has not picks nothing.
func TestPlanPickFindsABuilding(t *testing.T) {
	p := resolveUniversity(t, 20)
	r, _ := ParseRole("main@arts-and-sciences")
	got, ok := p.Pick(r)
	if !ok || got.Site != "main" || got.Building != "main-arts-and-sciences" || got.Location() != "main-arts-and-sciences" {
		t.Errorf("main@arts-and-sciences picks %+v %v", got, ok)
	}
	r, _ = ParseRole("main@observatory")
	if got, ok := p.Pick(r); ok {
		t.Errorf("main@observatory picks %+v, want nothing", got)
	}
}
