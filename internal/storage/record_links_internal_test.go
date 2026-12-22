package storage

import "testing"

// One transaction ending record links takes as many as keep their series
// under the limit, counting a series two records share once, and always the
// first (#3820).
func TestLinkedPart(t *testing.T) {
	t.Parallel()
	reach := []linkedSeries{
		{rel: "a", rule: "r1", component: "c1"}, {rel: "a", rule: "r2", component: "c1"},
		{rel: "b", rule: "r1", component: "c2"},
		// c is a second record on c1: its series are a's.
		{rel: "c", rule: "r1", component: "c1"}, {rel: "c", rule: "r2", component: "c1"},
		{rel: "d", rule: "r1", component: "c3"}, {rel: "d", rule: "r2", component: "c3"},
	}
	rels := []string{"a", "b", "c", "d", "e"}
	for _, tc := range []struct {
		name  string
		limit int
		want  int
	}{
		{"no limit takes them all", 0, 5},
		{"the first always, past the limit", 1, 1},
		{"a and b fill three", 3, 3},
		{"c adds nothing, d does not fit in four", 4, 3},
		{"e reaches nothing and fits", 5, 5},
	} {
		if got := linkedPart(rels, reach, tc.limit); got != tc.want {
			t.Errorf("%s: linkedPart(limit %d) = %d, want %d", tc.name, tc.limit, got, tc.want)
		}
	}
}
