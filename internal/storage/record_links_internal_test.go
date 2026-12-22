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

// A record's instance names its key and its value, and reads back to both;
// a part names its record; an instance that is no record's reads as none
// (#3820).
func TestRecordInstanceReadsBack(t *testing.T) {
	t.Parallel()
	const key = "00000000-0000-0000-0000-00000000000a"
	for _, tc := range []struct {
		instance, key, value string
		ok                   bool
	}{
		{RecordInstance(key, "7", ""), key, "7", true},
		{RecordInstance(key, "zr-1", "cam-2"), key, "zr-1", true},
		{RecordInstance(key, "a:b", ""), key, "a:b", true},
		{"7", "", "", false},
		{"port-9", "", "", false},
		{"not-a-uuid:7", "", "", false},
		{key + ":", "", "", false},
		{"", "", "", false},
	} {
		k, v, ok := ParseRecordInstance(tc.instance)
		if k != tc.key || v != tc.value || ok != tc.ok {
			t.Errorf("ParseRecordInstance(%q) = %q, %q, %v; want %q, %q, %v", tc.instance, k, v, ok, tc.key, tc.value, tc.ok)
		}
	}
	// Two keys that share a value are two records.
	if a, b := RecordInstance(key, "7", ""), RecordInstance("00000000-0000-0000-0000-00000000000b", "7", ""); a == b {
		t.Errorf("two keys sharing the value 7 both keep under %q", a)
	}
}
