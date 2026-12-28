package storage_test

import (
	"context"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A system inside another, with no location of its own, reaches the outer one's
// location only through the outer one (#4061). In no slot it moves nothing
// above it (#3645), so while the outer system is healthy the location is too.
func TestANestedSystemReachesALocationOnlyThroughTheOuterOne(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newHealthFixture(t)
	f.mustLocation(t, ctx, "north", "campus", nil)
	f.mustLocation(t, ctx, "hall", "building", ptrStr("north"))
	ids := map[string]string{}
	for _, spec := range []storage.SystemSpec{
		{Name: "auditorium", LocationName: ptrStr("hall")},
		{Name: "recording", ParentName: ptrStr("auditorium")},
	} {
		s, err := f.gw.CreateSystem(ctx, "", spec, f.all, f.all, f.all)
		if err != nil {
			t.Fatalf("create system %s: %v", spec.Name, err)
		}
		ids[spec.Name] = s.ID
	}
	down := func(system string) {
		t.Helper()
		if _, _, err := f.gw.ExportRaiseSystemAlarm(ctx, ids[system], storage.SystemAlarmSpec{Severity: "high", Message: system + " is down", DedupKey: "down"}); err != nil {
			t.Fatalf("take %s down: %v", system, err)
		}
	}
	reads := func(after, want string) {
		t.Helper()
		for _, l := range []string{"hall", "north"} {
			rep, err := f.gw.LocationHealth(ctx, l, storage.HealthRange{}, f.all, f.all)
			if err != nil {
				t.Fatalf("health of %s: %v", l, err)
			}
			if rep.Verdict != want {
				t.Errorf("after %s: %s reads %s live, want %s", after, l, rep.Verdict, want)
			}
			if _, got := f.recorded(t, ctx, "location", l); got != want && (got != "" || want != "healthy") {
				t.Errorf("after %s: %s is recorded %q, want %s", after, l, got, want)
			}
		}
	}
	down("recording")
	reads("the inner system went down", "healthy")
	down("auditorium")
	reads("the outer system went down", "outage")
}
