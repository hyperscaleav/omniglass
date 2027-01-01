package storage

import (
	"testing"

	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/rules"
)

// A when that reads lists alone is checked once for all the alarms under one
// cause, and one that cannot be checked marks its alarm, which then keeps what
// it has (#4578).
func TestAWhenOverListsAloneIsCheckedOnceForACause(t *testing.T) {
	t.Parallel()
	none := rules.CorrelationEnvSpec{Property: func(string) (string, bool) { return "", false }}
	when, err := rules.CompileCorrelation(none, `none(related_event.component.downstream.power, .answers)`)
	if err != nil {
		t.Fatal(err)
	}
	run := newWhenRun()
	run.lists = &listWorld{looked: map[string]bool{"pdu": true}, made: map[listKey]*rules.CorrelationAround{}, cache: rules.NeighborCache{}}
	rule := correlate.Rule{ID: "r", Name: "upstream-down"}
	run.bind(&rule, when)
	for _, id := range []string{"tv-1", "tv-2", "tv-3"} {
		if !rule.When(correlate.Alarm{ID: id, Component: id}, correlate.Alarm{Component: "pdu"}, correlate.Edge{Dependent: id, Upstream: "pdu"}) {
			t.Errorf("%s: the when did not hold", id)
		}
	}
	if got := len(run.answered); got != 1 {
		t.Errorf("%d checks were made for three alarms under one cause, want 1", got)
	}
	run.left = 0
	run.answered = nil
	if rule.When(correlate.Alarm{ID: "tv-4", Component: "tv-4"}, correlate.Alarm{Component: "pdu"}, correlate.Edge{Dependent: "tv-4", Upstream: "pdu"}) || !run.isUnasked("tv-4") {
		t.Error("with no time left: want it not to hold, and the alarm marked as not checked")
	}
}
