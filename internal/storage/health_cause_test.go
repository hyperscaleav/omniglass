package storage_test

import (
	"context"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Health is severity plus a structured cause (#3102, ADR-2895): a component,
// system or location pulled down only by consequences of an upstream outage
// reads impacted by that outage's root alarm, recorded on each transition;
// mixed reads own, still naming the root it sits under. The worst-wins value
// never moves for it, and a change of cause at one value is a transition.
func TestHealthRecordsWhetherItIsImpactedByAnUpstreamOutage(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	if _, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "sw-1"}, f.all, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateComponentDependency(ctx, "", "bar-1", storage.ComponentDependencySpec{Upstream: "sw-1", Kind: "path"}, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	root, err := f.gw.RaiseAlarm(ctx, "", "sw-1", storage.AlarmSpec{Severity: "high", Message: "switch down", DedupKey: "down"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{Severity: "high", Message: "bar unreachable", DedupKey: "unreachable"}); err != nil {
		t.Fatal(err)
	}
	impacted := func(rep *storage.HealthReport, who string) {
		t.Helper()
		if rep.Cause != "impacted" || rep.RootAlarmID != root.ID || rep.RootComponentName != "sw-1" {
			t.Errorf("%s reads %s %q root %q on %q, want impacted by sw-1's %s", who, rep.Verdict, rep.Cause, rep.RootAlarmID, rep.RootComponentName, root.ID)
		}
		last := rep.Transitions[len(rep.Transitions)-1]
		if last.Cause != "impacted" || last.RootAlarmID != root.ID {
			t.Errorf("%s's last recorded transition = %+v, want impacted by %s", who, last, root.ID)
		}
	}
	comp, err := f.gw.ComponentHealthReport(ctx, "bar-1", storage.HealthRange{}, f.all)
	if err != nil {
		t.Fatal(err)
	}
	impacted(comp, "bar-1")
	sys, err := f.gw.SystemHealth(ctx, "hq-huddle", storage.HealthRange{}, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	if sys.Verdict != "degraded" {
		t.Fatalf("hq-huddle = %s, want degraded: the cause never moves the value", sys.Verdict)
	}
	impacted(sys, "hq-huddle")
	loc, err := f.gw.LocationHealth(ctx, "hq-r1", storage.HealthRange{}, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	impacted(loc, "hq-r1")

	// A second bar in the slot, down for its own reason (nothing it depends
	// on is out): mixed reads own, naming the root the slot also sits under,
	// recorded as a transition at the same value. Every alarm on bar-1 is a
	// consequence while its switch is out, so the mix is across components.
	if _, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "bar-2", ProductName: &f.bar.Name}, f.all, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.AssignSlot(ctx, "", "hq-huddle", "table-mic", "bar-2", f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	sys, err = f.gw.SystemHealth(ctx, "hq-huddle", storage.HealthRange{}, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	if sys.Verdict != "healthy" {
		t.Fatalf("with bar-2 filling the slot hq-huddle = %s, want healthy", sys.Verdict)
	}
	before := len(sys.Transitions)
	if _, err := f.gw.RaiseAlarm(ctx, "", "bar-2", storage.AlarmSpec{Severity: "high", Message: "fan failed", DedupKey: "fan"}); err != nil {
		t.Fatal(err)
	}
	sys, err = f.gw.SystemHealth(ctx, "hq-huddle", storage.HealthRange{}, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	if sys.Cause != "own" || sys.RootAlarmID != root.ID || len(sys.Transitions) != before+1 {
		t.Errorf("mixed hq-huddle = %s %q root %q with %d transitions (was %d), want own naming %s and one more transition",
			sys.Verdict, sys.Cause, sys.RootAlarmID, len(sys.Transitions), before, root.ID)
	}
}

// A component already down when its upstream's outage opens reads impacted
// from that moment: the raise that roots its alarm records its cause.
func TestAnOutageRecordsItsDependentsImpactedTheMomentItOpens(t *testing.T) {
	t.Parallel()
	f := newHealthFixture(t)
	ctx := context.Background()
	if _, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "sw-1"}, f.all, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateComponentDependency(ctx, "", "bar-1", storage.ComponentDependencySpec{Upstream: "sw-1", Kind: "path"}, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.RaiseAlarm(ctx, "", "bar-1", storage.AlarmSpec{Severity: "high", Message: "bar unreachable", DedupKey: "unreachable"}); err != nil {
		t.Fatal(err)
	}
	root, err := f.gw.RaiseAlarm(ctx, "", "sw-1", storage.AlarmSpec{Severity: "high", Message: "switch down", DedupKey: "down"})
	if err != nil {
		t.Fatal(err)
	}
	sys, err := f.gw.SystemHealth(ctx, "hq-huddle", storage.HealthRange{}, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	last := sys.Transitions[len(sys.Transitions)-1]
	if last.Cause != "impacted" || last.RootAlarmID != root.ID {
		t.Errorf("hq-huddle's last recorded edge = %+v, want impacted by the switch from its raise", last)
	}
}
