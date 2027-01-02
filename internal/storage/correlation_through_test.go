package storage_test

import (
	"slices"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/scope"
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

// An alarm's recorded direct cause may be on a component its reader may not open,
// under a root they may. The preview moves it by another rule and names the cause
// it would have, never the hidden one.
func TestAPreviewNamesNoDirectCauseItsReaderMayNotOpen(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.enable(t, "upstream-power-lost", false)
	r.wire(t, "a < b "+connection.KindNetworkLink+" p1", "b < c "+connection.KindNetworkLink+" p1",
		"a < d "+connection.KindNetworkLink+" p2", "d < e "+connection.KindPowerCord+" 1")
	open := map[string]*storage.Alarm{}
	for _, n := range []string{"c", "b", "a", "e", "d"} {
		open[n] = r.failsAs(t, n)
	}
	if a := r.alarm(t, "a", open["a"].ID); a.RootAlarmID != open["c"].ID || a.Cause == nil || a.Cause.AlarmID != open["b"].ID {
		t.Fatalf("a = root %s cause %+v, want under c by way of b", a.RootAlarmID, a.Cause)
	}
	var read scope.Set
	for _, n := range []string{"a", "c", "d", "e"} {
		read.IDs = append(read.IDs, r.comps[n])
	}
	got, err := r.gw.PreviewCorrelationRule(r.ctx, storage.CorrelationRuleChange{New: &storage.CorrelationRuleSpec{
		Event:        []storage.CorrelationEvent{{SampleKey: "endpoint-reachable"}},
		Related:      []storage.CorrelationRelated{{CorrelationEvent: storage.CorrelationEvent{SampleKey: "endpoint-reachable"}}},
		Relationship: storage.CorrelationRelationship{Side: "upstream", Protocols: []string{"ac_power"}},
		TimeLimit:    10 * time.Minute, Type: storage.CorrelationCausedBy,
	}}, read, nil)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(got.Open.Moves, func(m storage.CorrelationMove) bool { return m.AlarmID == open["a"].ID })
	if i < 0 {
		t.Fatalf("the preview moves %+v, want a among them", got.Open.Moves)
	}
	if m := got.Open.Moves[i]; m.Through == nil || m.Through.Cause.ComponentName != "d" {
		t.Errorf("a's move = %+v through %+v, want one by another rule, caused by d", m, m.Through)
	}
	for _, m := range got.Open.Moves {
		ends := []*storage.CorrelationEnd{m.From, m.To}
		if m.Through != nil {
			ends = append(ends, &m.Through.Cause)
		}
		for _, e := range ends {
			if e != nil && (e.ComponentName == "b" || e.AlarmID == open["b"].ID) {
				t.Errorf("the move of %s names the hidden component: %+v", m.ComponentName, e)
			}
		}
	}
}
