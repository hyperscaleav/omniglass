package storage_test

import (
	"context"
	"testing"
	"time"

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
	f.settle(t, ctx)
	sys, err := f.gw.SystemHealth(ctx, "hq-huddle", storage.HealthRange{}, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	if sys.Verdict != "degraded" {
		t.Fatalf("hq-huddle = %s, want degraded: the cause never moves the value", sys.Verdict)
	}
	impacted(sys, "hq-huddle")
	f.settle(t, ctx)
	loc, err := f.gw.LocationHealth(ctx, "hq-r1", storage.HealthRange{}, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	impacted(loc, "hq-r1")

	// A second bar in the slot, down for its own reason (nothing it depends
	// on is out): mixed reads own, naming bar-2's alarm, the root inside the
	// system, recorded as a transition at the same value. Every alarm on bar-1 is a
	// consequence while its switch is out, so the mix is across components.
	if _, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "bar-2", ProductName: &f.bar.Name}, f.all, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.AssignSlot(ctx, "", "hq-huddle", "table-mic", "bar-2", f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	f.settle(t, ctx)
	sys, err = f.gw.SystemHealth(ctx, "hq-huddle", storage.HealthRange{}, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	if sys.Verdict != "healthy" {
		t.Fatalf("with bar-2 filling the slot hq-huddle = %s, want healthy", sys.Verdict)
	}
	before := len(sys.Transitions)
	own, err := f.gw.RaiseAlarm(ctx, "", "bar-2", storage.AlarmSpec{Severity: "high", Message: "fan failed", DedupKey: "fan"})
	if err != nil {
		t.Fatal(err)
	}
	f.settle(t, ctx)
	sys, err = f.gw.SystemHealth(ctx, "hq-huddle", storage.HealthRange{}, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	// The slot's one alarm names the earliest root inside the system, bar-2's
	// own alarm, not the switch outside it (#3656).
	if sys.Cause != "own" || sys.RootAlarmID != own.ID || len(sys.Transitions) != before+1 {
		t.Errorf("mixed hq-huddle = %s %q root %q with %d transitions (was %d), want own naming %s and one more transition",
			sys.Verdict, sys.Cause, sys.RootAlarmID, len(sys.Transitions), before, own.ID)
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
	// The raise marks bar-1 rather than wait on its health locks while it
	// holds its alarm row; the sweep records the transition.
	if err := f.gw.SweepEventRules(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	f.settle(t, ctx)
	sys, err := f.gw.SystemHealth(ctx, "hq-huddle", storage.HealthRange{}, f.all, f.all)
	if err != nil {
		t.Fatal(err)
	}
	last := sys.Transitions[len(sys.Transitions)-1]
	if last.Cause != "impacted" || last.RootAlarmID != root.ID {
		t.Errorf("hq-huddle's last recorded transition = %+v, want impacted by the switch from the sweep after its raise", last)
	}
}

// An outage raise that roots a dependent's open alarm never waits on that
// dependent's health lock while it holds the alarm's row (#3102): an ingest
// holding the dependent's health lock and waiting on the row would deadlock
// with it. The raise completes while the lock is held elsewhere.
func TestAnOutagesRaiseDoesNotWaitOnADependentsHealthLock(t *testing.T) {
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
	var barID string
	if err := f.conn.QueryRow(ctx, `select id::text from component where name = 'bar-1'`).Scan(&barID); err != nil {
		t.Fatal(err)
	}
	tx, err := f.conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, "health/component/"+barID); err != nil {
		t.Fatal(err)
	}
	wait, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := f.gw.RaiseAlarm(wait, "", "sw-1", storage.AlarmSpec{Severity: "high", Message: "switch down", DedupKey: "down"}); err != nil {
		t.Fatalf("the switch's raise waited on bar-1's health lock: %v", err)
	}
}
