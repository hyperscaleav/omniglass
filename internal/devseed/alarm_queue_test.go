package devseed_test

import (
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// stormFloor is the size of an alarm storm the fleet queue is held to (#2333):
// the retired dev fleet's storm scenario raised 150 or more, on one in every
// three components.
const stormFloor = 150

// The fleet alarm queue stays fast and complete at an alarm storm's scale
// (#2333, rebuilt on the one world in #2935): the corporate world at 150 systems
// gets an open alarm on one in every three of its components
// (more than stormFloor), and the first page, a severity filter, the unacked
// and unsnoozed queue and a location subtree each answer inside a budget,
// while paging walks every alarm.
func TestAlarmQueueAtStormScale(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("seeds the world and raises a storm")
	}
	const budget = 2 * time.Second
	ctx, gw, _ := openSeededGateway(t)
	if _, err := devseed.SeedPlan(ctx, gw, "", corporatePlan(t, 150), devseed.PlanOptions{}); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	comps, err := gw.ListComponents(ctx, all)
	if err != nil {
		t.Fatal(err)
	}
	severities := []string{"warning", "average", "high", "disaster"}
	raised := 0
	for i, c := range comps {
		if i%3 != 0 {
			continue
		}
		if _, err := gw.RaiseAlarm(ctx, "", c.Name, storage.AlarmSpec{Severity: severities[raised%len(severities)], Message: "storm alarm"}); err != nil {
			t.Fatalf("raise on %s: %v", c.Name, err)
		}
		raised++
	}
	if raised < stormFloor {
		t.Fatalf("the world has %d components, raising %d alarms; want a storm of at least %d", len(comps), raised, stormFloor)
	}
	timed := func(name string, f storage.AlarmFilter, limit int) ([]storage.Alarm, string) {
		t.Helper()
		start := time.Now()
		got, next, err := gw.ListFleetAlarms(ctx, all, all, f, limit)
		took := time.Since(start)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		t.Logf("%s: %d rows in %s", name, len(got), took)
		if took > budget {
			t.Errorf("%s took %s, over the %s budget", name, took, budget)
		}
		return got, next
	}
	first, next := timed("first page (100)", storage.AlarmFilter{}, 100)
	if len(first) != 100 || next == "" {
		t.Fatalf("first page = %d rows, next %q; want a full page with more behind it", len(first), next)
	}
	if first[0].Severity != "disaster" {
		t.Errorf("the queue opens on %q, want the worst severity first", first[0].Severity)
	}
	top := first[0].Severity
	if narrowed, _ := timed("filtered by severity "+top, storage.AlarmFilter{Severities: []string{top}}, 100); len(narrowed) == 0 {
		t.Fatalf("no alarms at the worst severity %q", top)
	}
	no := false
	timed("unacknowledged and not snoozed", storage.AlarmFilter{Acknowledged: &no, Snoozed: &no}, 100)
	if len(first[0].PlacedBy) > 0 {
		at := first[0].PlacedBy[0].LocationID
		above, err := gw.LocationPaths(ctx, []string{at}, all)
		if err != nil || len(above[at]) == 0 {
			t.Fatalf("locations above the first row: %v (%v)", above, err)
		}
		top := above[at][0].Name
		if rows, _ := timed("location subtree", storage.AlarmFilter{Location: top, LocationRead: all}, 100); len(rows) == 0 {
			t.Errorf("the location subtree %q holds no alarm, though its first row sits in it", top)
		}
	}
	total := 0
	for token := ""; ; {
		page, n, err := gw.ListFleetAlarms(ctx, all, all, storage.AlarmFilter{PageToken: token}, 100)
		if err != nil {
			t.Fatal(err)
		}
		total += len(page)
		if n == "" {
			break
		}
		token = n
	}
	if total < raised {
		t.Errorf("paged the storm to %d alarms, want the %d raised", total, raised)
	}
}
