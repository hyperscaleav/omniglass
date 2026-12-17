package match_test

import (
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/match"
)

// A line is read once at save and once by the matching pass: both see the
// same keys on each side and the same equals to look candidates up by.
func TestALineSaysWhatItCompares(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		line, kind         string
		record, candidate  []string
		lookupRec, lookupC string
		members            bool
	}{
		{`record["serial-number"] == component["serial-number"]`, "component",
			[]string{"serial-number"}, []string{"serial-number"}, "serial-number", "serial-number", false},
		{`system["ucc-room-id"] == record["ucc-room-id"]`, "system",
			[]string{"ucc-room-id"}, []string{"ucc-room-id"}, "ucc-room-id", "ucc-room-id", false},
		{`any(members, #["ucc-room-id"] == record["room"])`, "system",
			[]string{"room"}, []string{"ucc-room-id"}, "room", "ucc-room-id", true},
		{`lower(record["manufacturer"]) == lower(component["manufacturer"]) && record["mac-address"] == component["mac-address"]`, "component",
			[]string{"mac-address", "manufacturer"}, []string{"mac-address", "manufacturer"}, "mac-address", "mac-address", false},
	} {
		l, err := match.Compile(tc.line, tc.kind)
		if err != nil {
			t.Errorf("%s: %v", tc.line, err)
			continue
		}
		if got := strings.Join(l.RecordKeys, ","); got != strings.Join(tc.record, ",") {
			t.Errorf("%s reads %s of the record, want %v", tc.line, got, tc.record)
		}
		if got := strings.Join(l.CandidateKeys, ","); got != strings.Join(tc.candidate, ",") {
			t.Errorf("%s reads %s of the candidate, want %v", tc.line, got, tc.candidate)
		}
		if l.Lookup != (match.Equal{Record: tc.lookupRec, Candidate: tc.lookupC}) || l.Members != tc.members {
			t.Errorf("%s looks up by %+v members=%v", tc.line, l.Lookup, l.Members)
		}
	}
}

// A line that could only be answered by comparing every record with every
// component, or that compares names, is refused in words a driver author can
// act on.
func TestALineThatIsNoLookupIsRefused(t *testing.T) {
	t.Parallel()
	const component, system = "component", "system"
	for _, tc := range []struct{ line, kind, want string }{
		{``, component, "is empty"},
		{`record["serial-number"] != component["serial-number"]`, component, `needs one "equals"`},
		{`record["serial-number"] == "X"`, component, `needs one "equals"`},
		{`component["serial-number"] == component["mac-address"]`, component, `needs one "equals"`},
		{`record["a"] == component["a"] || record["b"] == component["b"]`, component, `needs one "equals"`},
		{`not (record["a"] == component["a"])`, component, `needs one "equals"`},
		{`lower(record["a"]) == lower(component["a"])`, component, `needs one "equals"`},
		{`any(members, record["a"] == record["b"])`, system, `needs one "equals"`},
		{`all(members, #["a"] == record["a"])`, system, `needs one "equals"`},
		{`record["display-name"] == component["display-name"]`, component, "never matched by name"},
		{`record["serial-number"] == component["serial-number"] && record["hostname"] == component["hostname"]`, component, "never matched by name"},
		{`record["a"] == component.name`, component, "never matched by name"},
		{`record["a"] == component["b-label"]`, component, "never matched by name"},
		{`record["a"] == system["a"]`, component, "unknown name system"},
		{`any(members, #["a"] == record["a"])`, component, "unknown name members"},
		{`record["a"] == component["a"]`, system, "unknown name component"},
		{`record[component["a"]] == component["a"]`, component, "in quotes"},
		{`record["a"] ==`, component, "unexpected token"},
		{`record["a"]`, component, "expected bool"},
		{`record["a"] == component["a"]`, "location", "component or system"},
	} {
		_, err := match.Compile(tc.line, tc.kind)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.line, err, tc.want)
		}
	}
}

// The whole line is evaluated on a candidate the lookup found. A field either
// side does not have is no match, so two blank values never agree.
func TestALineHoldsOnlyWhenEveryFieldIsThere(t *testing.T) {
	t.Parallel()
	line := func(s, kind string) *match.Line {
		l, err := match.Compile(s, kind)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	two := line(`record["mac"] == component["mac"] && record["make"] == component["make"]`, "component")
	members := line(`any(members, #["room"] == record["room"])`, "system")
	for name, tc := range map[string]struct {
		l    *match.Line
		rec  map[string]string
		c    match.Candidate
		want bool
	}{
		"both agree":       {two, map[string]string{"mac": "1", "make": "x"}, match.Candidate{Own: map[string]string{"mac": "1", "make": "x"}}, true},
		"one differs":      {two, map[string]string{"mac": "1", "make": "x"}, match.Candidate{Own: map[string]string{"mac": "1", "make": "y"}}, false},
		"both blank":       {two, map[string]string{"mac": "1"}, match.Candidate{Own: map[string]string{"mac": "1"}}, false},
		"a member agrees":  {members, map[string]string{"room": "R1"}, match.Candidate{Members: []map[string]string{{}, {"room": "R1"}}}, true},
		"no member agrees": {members, map[string]string{"room": "R1"}, match.Candidate{Members: []map[string]string{{"room": "R2"}}}, false},
		"blank room":       {members, map[string]string{"room": ""}, match.Candidate{Members: []map[string]string{{"room": ""}}}, false},
	} {
		got, err := tc.l.Holds(tc.rec, tc.c)
		if err != nil || got != tc.want {
			t.Errorf("%s: %v %v, want %v", name, got, err, tc.want)
		}
	}
}
