package storage

import (
	"slices"
	"testing"
)

// A value vouches for a link when one of its typists could make the link by
// hand, or when everyone who set up an endpoint it was read through could
// (#3889). vouchers writes that as entries that must each hold, any one person
// of an entry being enough.
func TestVouchers(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name             string
		typists, steered []string
		want             [][]string
	}{
		{"typed by nobody known", nil, nil, [][]string{nil}},
		{"typed", []string{"a", "b"}, nil, [][]string{{"a", "b"}}},
		{"read through one person's endpoint", nil, []string{"s"}, [][]string{{"s"}}},
		{"read through two people's endpoints", nil, []string{"s", "u"}, [][]string{{"s"}, {"u"}}},
		{"typed, and read through endpoints", []string{"a"}, []string{"s", "u"}, [][]string{{"a", "s"}, {"a", "u"}}},
	} {
		got := vouchers(c.typists, c.steered)
		if !slices.EqualFunc(got, c.want, slices.Equal[[]string]) {
			t.Errorf("%s: vouchers = %q, want %q", c.name, got, c.want)
		}
	}
	// Each entry is its own slice: filling one changes no other.
	typists := make([]string, 1, 4)
	typists[0] = "a"
	got := vouchers(typists, []string{"s", "u"})
	if got[0][1] != "s" || got[1][1] != "u" {
		t.Errorf("the entries share their storage: %q", got)
	}
}
