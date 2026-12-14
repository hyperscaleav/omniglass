package scenario

import "testing"

// A standard is named on its own or as a variant of its parent (#3391):
// classroom/small is the university's small-classroom, a variant of the
// classroom standard; a variant named in full (auditorium/lecture-hall) and a
// plain name both resolve; a variant of the wrong parent, or a name the
// scenario does not build, is refused.
func TestStandardRefResolvesAVariantByItsParent(t *testing.T) {
	m, cat := university(t)
	for ref, want := range map[string]string{
		"classroom/small":         "small-classroom",
		"classroom/medium":        "medium-classroom",
		"classroom/large":         "large-classroom",
		"auditorium/lecture-hall": "lecture-hall",
		"digital-sign/ds55":       "ds55",
		"lecture-hall":            "lecture-hall",
		"training-room":           "training-room",
	} {
		got, err := m.StandardRef(cat, ref)
		if err != nil || got != want {
			t.Errorf("%s resolves to %q (%v), want %q", ref, got, err, want)
		}
	}
	for _, ref := range []string{"classroom/huge", "auditorium/small", "no-such-standard", "classroom", "/small", "classroom/"} {
		if got, err := m.StandardRef(cat, ref); err == nil {
			t.Errorf("%s resolves to %q, want it refused", ref, got)
		}
	}
}

// Each standard's variant name is its parent and its size: the classroom's
// small variant is classroom/small, a variant not named for its parent keeps
// its own name under it, and a standard with no parent is its name alone.
func TestVariantRefNamesAStandardByItsParent(t *testing.T) {
	_, cat := university(t)
	for name, want := range map[string]string{
		"small-classroom": "classroom/small",
		"large-classroom": "classroom/large",
		"lecture-hall":    "auditorium/lecture-hall",
		"ds55":            "digital-sign/ds55",
		"training-room":   "training-room",
	} {
		if got := VariantRef(cat, name); got != want {
			t.Errorf("%s is named %q, want %q", name, got, want)
		}
	}
}
