package storage_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycount"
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
	// With no location of its own, as one cleared since it was made (#4569).
	mustExec(t, f.conn, `update system set location_id = null where name = 'recording'`)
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

// A system moved to another location, and into a system there, reads its rules
// again and can fire one on a member of it, and it
// changes the health of both locations. It takes its health locks once, in the one order (components, then
// systems, then locations, each by id). Two recomputes in the move would take
// the new location's lock before the old one's, and a second server's raise can
// take them the other way round.
func TestAMoveToAnotherLocationTakesItsHealthLocksInOrder(t *testing.T) {
	t.Parallel()
	r := newVarRig(t)
	all := r.f.all
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// From the location that locks first to the one that locks second: a
	// recompute of the new place before the old one is out of order.
	var from, to, fromID, toID string
	must(r.f.conn.QueryRow(r.ctx, `select a.name, b.name, a.id::text, b.id::text from location a, location b
		where a.name in ('west', 'east') and b.name in ('west', 'east') and a.id::text < b.id::text`).Scan(&from, &to, &fromID, &toID))
	outer, err := r.f.gw.CreateSystem(r.ctx, "", storage.SystemSpec{Name: "outer", LocationName: &from}, all, all, all)
	must(err)
	// The rule fires on the way: a lower limit stored on the moved system with
	// nothing read again since, which the move's own re-read finds.
	wing, err := r.f.gw.CreateSystem(r.ctx, "", storage.SystemSpec{Name: "wing", LocationName: &to}, all, all, all)
	must(err)
	_, err = r.f.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "m-1", ProductName: &r.p.Name}, all, all, all, all, all)
	must(err)
	mustExec(t, r.f.conn, `insert into endpoint (name, transport, component, params) select 'icmp', 'icmp', id, '{}'::jsonb from component where name = 'm-1'`)
	_, err = r.f.gw.SetSystemSlot(r.ctx, "", "system", "outer", storage.SystemSlotSpec{Name: "screen", AcceptedTypes: []string{"display"}})
	must(err)
	must(r.f.gw.AssignSlot(r.ctx, "", "outer", "screen", "m-1", all, all, all, all))
	r.rtt("m-1", 80)
	r.expectOpen("m-1", 0)
	mustExec(t, r.f.conn, `insert into variable (name, value_type, owner_kind, system_id, value)
		select 'max-rtt', 'float', 'system', id, '50' from system where name = 'outer'`)

	counter := querycount.New()
	gw, err := storage.NewPG(r.ctx, r.f.dsn, storage.WithQueryTracer(counter))
	must(err)
	t.Cleanup(gw.Close)
	_, err = gw.MoveSystem(r.ctx, "", "outer", storage.SystemMove{ParentName: &wing.Name, LocationName: &to}, all, all, all)
	must(err)
	r.expectOpen("m-1", 1)

	var locked []string
	for _, c := range counter.Calls() {
		if !strings.Contains(c.SQL, "pg_advisory_xact_lock") {
			continue
		}
		for _, a := range c.Args {
			keys, _ := a.([]string)
			for _, k := range keys {
				// Asking again for a lock it holds waits on nothing.
				if strings.HasPrefix(k, "health/") && !slices.Contains(locked, k) {
					locked = append(locked, k)
				}
			}
		}
	}
	// By rank, then id: the text of the kinds happens to sort components,
	// locations, systems, so each is given its place.
	place := func(key string) string {
		return strings.NewReplacer("health/component/", "1/", "health/system/", "2/", "health/location/", "3/").Replace(key)
	}
	if !slices.IsSortedFunc(locked, func(a, b string) int { return strings.Compare(place(a), place(b)) }) {
		t.Errorf("the move took its health locks out of order: %v", locked)
	}
	for _, k := range []string{"health/system/" + outer.ID, "health/location/" + fromID, "health/location/" + toID} {
		if !slices.Contains(locked, k) {
			t.Errorf("the move did not take %s: %v", k, locked)
		}
	}
}
