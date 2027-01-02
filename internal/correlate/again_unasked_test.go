package correlate_test

import (
	"testing"

	"github.com/hyperscaleav/omniglass/internal/correlate"
)

// An alarm whose rules could not be checked is not one no rule fits: it keeps
// the root it has.
func TestAnAlarmWhoseRulesCouldNotBeCheckedKeepsItsRoot(t *testing.T) {
	pdu, tv := outage("pdu", "pdu", 0), outage("tv", "tv", 0)
	tv.Root, tv.Cause = pdu.ID, correlate.Cause{Alarm: pdu.ID, Rule: "r-upstream-down"}
	r := correlate.Round{Alarms: []correlate.Alarm{pdu, tv}, Raised: []string{tv.ID}, Edges: []correlate.Edge{{Dependent: "tv", Upstream: "pdu", Protocol: "ac_power"}}}
	if to, ok := correlate.Again(r)[tv.ID]; !ok || to.Root != "" {
		t.Errorf("with no rule that fits: %+v %v, want it released", to, ok)
	}
	r.Unasked = func(id string) bool { return id == tv.ID }
	if to, ok := correlate.Again(r)[tv.ID]; ok {
		t.Errorf("with its rules not checked: %+v, want no change", to)
	}
}
