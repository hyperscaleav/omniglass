package template_test

import (
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/template"
)

// The classroom template is built either of two ways (#3052, the architect's
// ruling): a flat panel, as it always was, or a projection chain (a projector,
// a lectern gooseneck, ceiling speakers on an amplifier, a presentation
// switcher and a control processor), beside the wireless microphone and the
// touch panel every classroom has. It is a choice, so a classroom staffs one
// alternate and leaves the other's slots empty: a flat-panel room keeps
// exactly the three slots it always staffed.
func TestTheClassroomTemplateIsAFlatPanelOrAProjectionRoom(t *testing.T) {
	tm, err := template.Shipped().GetKind("classroom", template.KindStandard)
	if err != nil {
		t.Fatal(err)
	}
	st := tm.Standard
	if len(st.Choices) != 1 || st.Choices[0].Name != "presentation" || len(st.Choices[0].Alternates) != 2 ||
		st.Choices[0].Alternates[0].Name != "flat-panel" || st.Choices[0].Alternates[1].Name != "projection" {
		t.Fatalf("the classroom's choices are %+v, want presentation: flat-panel (the default) or projection", st.Choices)
	}
	staff := func(slots ...string) []string {
		t.Helper()
		sys := &template.System{Standard: "classroom", Slots: map[string]template.SlotFill{}}
		for _, s := range slots {
			sys.Slots[s] = template.SlotFill{Product: "any"}
		}
		got, err := template.StaffedSlots(st, sys)
		if err != nil {
			t.Fatalf("staffing %v: %v", slots, err)
		}
		var names []string
		for _, r := range got {
			names = append(names, r.Name)
		}
		slices.Sort(names)
		return names
	}
	if got := staff("class-display", "instructor-mic", "touch-control"); !slices.Equal(got, []string{"class-display", "instructor-mic", "touch-control"}) {
		t.Errorf("a flat-panel classroom staffs %v, want its three slots", got)
	}
	projection := []string{"control-system", "instructor-mic", "podium-mic", "projection", "speakers", "touch-control", "amplifier", "video-switcher"}
	want := slices.Clone(projection)
	slices.Sort(want)
	if got := staff(projection...); !slices.Equal(got, want) {
		t.Errorf("a projection classroom staffs %v, want %v", got, want)
	}
	sys := &template.System{Standard: "classroom", Slots: map[string]template.SlotFill{
		"class-display": {Product: "any"}, "projection": {Product: "any"}, "instructor-mic": {Product: "any"}, "touch-control": {Product: "any"}}}
	if _, err := template.StaffedSlots(st, sys); err == nil {
		t.Error("a classroom staffing a flat panel and a projector at once is accepted, want the choice answered once")
	}
	accepts := map[string]string{"projection": "projector", "podium-mic": "gooseneck-mic", "speakers": "speaker",
		"amplifier": "amplifier", "video-switcher": "presentation-switcher", "control-system": "control-processor"}
	for _, r := range st.Slots {
		if want, ok := accepts[r.Name]; ok && (!slices.Equal(r.AcceptedTypes, []string{want}) || r.Choice != "presentation" || r.Alternate != "projection") {
			t.Errorf("slot %s accepts %v on %s/%s, want %s on presentation/projection", r.Name, r.AcceptedTypes, r.Choice, r.Alternate, want)
		}
	}
}

// A university runs its classrooms in tiers by seats (#3052, the architect's
// refinement, after common published university AV standards): a small
// classroom is a flat panel and touch control with the display's own audio
// and no voice lift; a medium classroom is the projection room. Each is a
// variant of the classroom, staffing one of its alternates with no choice
// left open.
func TestTheClassroomTiersAreVariantsOfTheClassroom(t *testing.T) {
	cat := template.Shipped()
	for name, want := range map[string][]string{
		"small-classroom":  {"class-display", "touch-control"},
		"medium-classroom": {"amplifier", "control-system", "instructor-mic", "podium-mic", "projection", "speakers", "touch-control", "video-switcher"},
	} {
		tm, err := cat.GetKind(name, template.KindStandard)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		st := tm.Standard
		if st.Parent != "classroom" || len(st.Choices) != 0 {
			t.Errorf("%s hangs off %q with choices %v, want a variant of classroom with none", name, st.Parent, st.Choices)
		}
		var got []string
		for _, r := range st.Slots {
			got = append(got, r.Name)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s declares slots %v, want %v", name, got, want)
		}
	}
}
