package storage_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// liveOf is one system event rule's live counts as the list reads them.
func liveOf(t *testing.T, f *sysAlarmFixture, name string, visible scope.Set) storage.SystemEventRule {
	t.Helper()
	rs, err := f.gw.ListSystemEventRules(f.ctx, visible)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rs {
		if r.Name == name {
			return r
		}
	}
	t.Fatalf("rule %s not listed", name)
	return storage.SystemEventRule{}
}

// A system event rule's list row carries its live state the way a component
// event rule's does (#3329, one model): its firings, the system alarms it
// holds open and its streaks waiting out a sustain, each counted only on a
// system the caller's system read scope admits.
func TestASystemEventRuleListsItsLiveState(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	f.rule(t, "no-picture", noPictureFire, noPictureClear)
	week := 7 * 24 * time.Hour
	if _, err := createBoundRule(f.ctx, f.gw, "classroom-std", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "slow-no-picture",
		FireCriteria: sp(noPictureFire), ClearCriteria: sp(noPictureClear), FireSustain: &week}); err != nil {
		t.Fatal(err)
	}
	if r := liveOf(t, f, "no-picture", f.all); r.Firing != 0 || r.OpenAlarms != 0 || r.PendingStreaks != 0 {
		t.Fatalf("before any sample: firing %d, open %d, pending %d; want all 0", r.Firing, r.OpenAlarms, r.PendingStreaks)
	}
	f.report(t, f.projectorN, "power-state", "on", "video-input", "hdmi1", "signal-state", "absent")
	f.sweep(t)
	if r := liveOf(t, f, "no-picture", f.all); r.Firing != 1 || r.OpenAlarms != 1 || r.PendingStreaks != 0 {
		t.Fatalf("firing: firing %d, open %d, pending %d; want 1, 1, 0", r.Firing, r.OpenAlarms, r.PendingStreaks)
	}
	if r := liveOf(t, f, "slow-no-picture", f.all); r.Firing != 0 || r.OpenAlarms != 0 || r.PendingStreaks != 1 {
		t.Fatalf("sustaining: firing %d, open %d, pending %d; want 0, 0, 1", r.Firing, r.OpenAlarms, r.PendingStreaks)
	}
	if r := liveOf(t, f, "no-picture", scope.Set{}); r.Firing != 0 || r.OpenAlarms != 0 || r.PendingStreaks != 0 {
		t.Fatalf("no system read: firing %d, open %d, pending %d; want all 0", r.Firing, r.OpenAlarms, r.PendingStreaks)
	}
	got, err := f.gw.GetSystemEventRule(f.ctx, "no-picture")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.gw.CountSystemEventRuleState(f.ctx, got, f.all); err != nil {
		t.Fatal(err)
	}
	if got.Firing != 1 || got.OpenAlarms != 1 {
		t.Fatalf("get: firing %d, open %d; want 1, 1", got.Firing, got.OpenAlarms)
	}
}
