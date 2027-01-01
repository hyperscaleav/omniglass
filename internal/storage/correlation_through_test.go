package storage_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A rule can move an alarm it never names: it gives the panel a cause, and the
// shipped connected-component-down then follows the panel to the port it is
// plugged into (#3759). The preview says which rule did that, and from what.
func TestAPreviewSaysWhichOtherRuleMovedAnAlarm(t *testing.T) {
	t.Parallel()
	r := panelOnStrip(t)
	r.enable(t, "upstream-power-lost", false)
	open := map[string]*storage.Alarm{}
	for _, n := range []string{"strip-1", "panel-1", "sw-1:ge1"} {
		open[n] = r.failsAs(t, n)
	}
	got, err := r.gw.PreviewCorrelationRule(r.ctx, storage.CorrelationRuleChange{New: &storage.CorrelationRuleSpec{
		Event:        []storage.CorrelationEvent{{SampleKey: "endpoint-reachable"}},
		Related:      []storage.CorrelationRelated{{CorrelationEvent: storage.CorrelationEvent{SampleKey: "endpoint-reachable"}}},
		Relationship: storage.CorrelationRelationship{Side: "upstream", Protocols: []string{"ac_power"}},
		TimeLimit:    10 * time.Minute, Type: storage.CorrelationCausedBy,
	}}, r.all, nil)
	if err != nil {
		t.Fatal(err)
	}
	moves := map[string]storage.CorrelationMove{}
	for _, m := range got.Open.Moves {
		moves[m.AlarmID] = m
	}
	if m, ok := moves[open["panel-1"].ID]; !ok || m.Through != nil {
		t.Errorf("the panel's move = %+v, want one by the rule previewed, naming no other", m)
	}
	m := moves[open["sw-1:ge1"].ID]
	if x := m.Through; x == nil || x.RuleName != "connected-component-down" || x.RuleLabel != "Connected component down" || x.Cause.ComponentName != "panel-1" {
		t.Errorf("the port's move = %+v through %+v, want connected-component-down, caused by panel-1", m, m.Through)
	}
}
