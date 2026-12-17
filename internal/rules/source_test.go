package rules

import "testing"

// A criterion binds the sample's source, its observer (ADR-2877): the
// endpoint whose task collected it, a push sender's name, an observing component's
// `<component>/<endpoint>`. With a plain value at the empty instance (#2885),
// a rule naming the endpoint it watches names it as the source, on every
// lane and data type.
func TestCriteriaBindTheSource(t *testing.T) {
	for _, tc := range []struct {
		lane     Lane
		dataType string
		value    any
	}{
		{LaneMetric, "", 7.0},
		{LaneProperty, "string", "down"},
		{LaneProperty, "bool", true},
	} {
		j, err := Compile(tc.lane, tc.dataType, Criteria{Expr: `source == "http" && instance == ""`}, nil)
		if err != nil {
			t.Fatalf("%s/%s: compile: %v", tc.lane, tc.dataType, err)
		}
		for source, want := range map[string]Action{"http": Fire, "snmp": Clear} {
			got, err := j.Decide(Sample{Value: tc.value, Source: source})
			if err != nil || got != want {
				t.Errorf("%s/%s from %s: %v (%v), want %v", tc.lane, tc.dataType, source, got, err, want)
			}
		}
	}
}
