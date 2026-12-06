package storage_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The single-box rules for the faults a microphone, a capture appliance, a
// document camera and a lectern computer suffer inside themselves (#3220)
// evaluate what each reports of itself, raise on the fault and clear when it
// lifts: a battery nearly flat, a disk nearly full, a recorder failed, a lamp
// burnt out, an agent no longer beating. Each is that one box's truth wherever
// it sits (ADR-3175).
func TestTheComponentFaultRulesRaiseAndClearOnTheBoxsOwnReadings(t *testing.T) {
	t.Parallel()
	r := newProjectorRig(t)
	count := func(rule string) int {
		t.Helper()
		as, err := r.gw.ListAlarms(r.ctx, "projector-1", storage.AlarmFilter{})
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, a := range as {
			if a.RaisedByRule != nil && *a.RaisedByRule == rule {
				if a.RaisedByRuleKind != "component_event_rule" {
					t.Fatalf("%s's alarm is raised by kind %q, want the catalog component_event_rule", rule, a.RaisedByRuleKind)
				}
				n++
			}
		}
		return n
	}
	metric := func(key string, v float64) {
		t.Helper()
		if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.ids["projector-1"],
			Key: key, Value: v, Source: "test", TS: time.Now()}}); err != nil {
			t.Fatal(err)
		}
	}
	property := func(key, v string) func() {
		return func() { r.land("component", "projector-1", key, v) }
	}
	for _, tc := range []struct {
		rule                  string
		healthy, fault, clear func()
		what                  string
	}{
		// A pack at 78% raises nothing, at 6% raises, and clears once its
		// dock has it past a fifth again, so a pack hovering at the line does
		// not flap.
		{"battery-low", func() { metric("battery-charge", 0.78) }, func() { metric("battery-charge", 0.06) },
			func() { metric("battery-charge", 0.25) }, "a pack's battery"},
		{"storage-full", func() { metric("storage-utilization", 0.32) }, func() { metric("storage-utilization", 0.986) },
			func() { metric("storage-utilization", 0.4) }, "a disk"},
		{"recorder-failed", property("recording-state", "recording"), property("recording-state", "failed"),
			property("recording-state", "idle"), "a recorder"},
		{"lamp-out", property("lamp-state", "on"), property("lamp-state", "failed"), property("lamp-state", "on"), "a stage lamp"},
		{"agent-stale", func() { metric("heartbeat-age", 12) }, func() { metric("heartbeat-age", 1812) },
			func() { metric("heartbeat-age", 3) }, "an agent's heartbeat"},
	} {
		tc.healthy()
		if n := count(tc.rule); n != 0 {
			t.Errorf("%s healthy raised %s (%d)", tc.what, tc.rule, n)
		}
		tc.fault()
		if n := count(tc.rule); n != 1 {
			t.Errorf("%s faulted did not raise %s (%d)", tc.what, tc.rule, n)
		}
		tc.clear()
		if n := count(tc.rule); n != 0 {
			t.Errorf("%s restored did not clear %s (%d)", tc.what, tc.rule, n)
		}
	}
}

// A pack on its way back up from flat holds its alarm until it is past a
// fifth: 15% is still low enough to die in a lecture.
func TestABatteryLowHoldsUntilThePackIsPastAFifth(t *testing.T) {
	t.Parallel()
	r := newProjectorRig(t)
	open := func() bool {
		t.Helper()
		as, err := r.gw.ListAlarms(r.ctx, "projector-1", storage.AlarmFilter{})
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range as {
			if a.RaisedByRule != nil && *a.RaisedByRule == "battery-low" {
				return true
			}
		}
		return false
	}
	for _, step := range []struct {
		charge float64
		open   bool
	}{{0.06, true}, {0.15, true}, {0.2, false}} {
		if err := r.gw.InsertMetricSamples(r.ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: r.ids["projector-1"],
			Key: "battery-charge", Value: step.charge, Source: "test", TS: time.Now()}}); err != nil {
			t.Fatal(err)
		}
		if got := open(); got != step.open {
			t.Errorf("at %v charge battery-low open = %v, want %v", step.charge, got, step.open)
		}
	}
}
