package storage_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/migrate"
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
		{Name: "recording", MemberOf: ptrStr("auditorium"), MemberOfWrite: everything},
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
	_, err = r.f.gw.CreateSystem(r.ctx, "", storage.SystemSpec{Name: "wing", LocationName: &to}, all, all, all)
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
	_, err = gw.MoveSystem(r.ctx, "", "outer", storage.SystemMove{LocationName: &to}, all, all, all)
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

// A location counts a system placed there, unless a system around it, its
// parent or one it is a member of, is at that location too (#4061). The live
// read and the recorded one agree, and every act that changes which systems
// are around which works the location out again.
func TestALocationCountsAnInnerSystemOnlyWhenTheOuterOneIsElsewhere(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newHealthFixture(t)
	f.mustLocation(t, ctx, "north", "campus", nil)
	f.mustLocation(t, ctx, "hall", "building", ptrStr("north"))
	f.mustLocation(t, ctx, "annex", "building", ptrStr("north"))
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	make_ := func(name, location string) string {
		t.Helper()
		var at *string
		if location != "" {
			at = &location
		}
		s, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{Name: name, LocationName: at}, f.all, f.all, f.all)
		must(err)
		return s.ID
	}
	move := func(name string, m storage.SystemMove) {
		t.Helper()
		_, err := f.gw.MoveSystem(ctx, "", name, m, f.all, f.all, f.all)
		must(err)
	}
	make_("auditorium", "hall")
	recording := make_("recording", "hall")
	_, _, err := f.gw.ExportRaiseSystemAlarm(ctx, recording, storage.SystemAlarmSpec{Severity: "high", Message: "down", DedupKey: "down"})
	must(err)
	reads := func(after, location, want string) {
		t.Helper()
		rep, err := f.gw.LocationHealth(ctx, location, storage.HealthRange{}, f.all, f.all)
		must(err)
		if rep.Verdict != want {
			t.Errorf("%s: %s reads %s live, want %s", after, location, rep.Verdict, want)
		}
		if _, got := f.recorded(t, ctx, "location", location); got != want && (got != "" || want != "healthy") {
			t.Errorf("%s: %s is recorded %q, want %s", after, location, got, want)
		}
	}
	reads("on its own", "hall", "outage")

	must(f.gw.AddMemberSystem(ctx, "", "auditorium", "recording", f.all, f.all))
	reads("added to a system at its location", "hall", "healthy")
	reads("added to a system at its location", "north", "healthy")
	must(f.gw.RemoveMemberSystem(ctx, "", "auditorium", "recording", f.all, f.all))
	reads("taken out again", "hall", "outage")

	member := func(outer, inner string) {
		t.Helper()
		must(f.gw.AddMemberSystem(ctx, "", outer, inner, f.all, f.all))
	}
	member("auditorium", "recording")
	reads("added again at its location", "hall", "healthy")
	move("auditorium", storage.SystemMove{LocationName: ptrStr("annex")})
	reads("the outer system moved away", "hall", "outage")
	reads("the outer system moved away", "annex", "healthy")
	move("recording", storage.SystemMove{LocationName: ptrStr("annex")})
	reads("the inner one followed", "hall", "healthy")
	reads("the inner one followed", "annex", "healthy")
	must(f.gw.RemoveMemberSystem(ctx, "", "auditorium", "recording", f.all, f.all))
	reads("in no system again", "annex", "outage")

	// A system at no location is nowhere, so one inside it is still counted
	// where it is.
	make_("wing", "annex")
	make_("stage", "")
	member("wing", "stage")
	member("stage", "recording")
	reads("added to a system at no location", "annex", "outage")
	member("wing", "recording")
	reads("added to one at its location too", "annex", "healthy")
	move("wing", storage.SystemMove{LocationName: ptrStr("hall")})
	reads("that one moved away", "annex", "outage")
	move("wing", storage.SystemMove{LocationName: ptrStr("annex")})
	reads("and came back", "annex", "healthy")
	must(f.gw.RemoveMemberSystem(ctx, "", "wing", "recording", f.all, f.all))

	// A member in a slot, released: it counts on its own again.
	must(f.gw.RemoveMemberSystem(ctx, "", "stage", "recording", f.all, f.all))
	reads("taken out", "annex", "outage")
	_, err = f.gw.SetSystemSlot(ctx, "", "system", "wing", storage.SystemSlotSpec{Name: "recorder", Holds: "systems", Quorum: new(0)})
	must(err)
	must(f.gw.AssignChildSystem(ctx, "", "wing", "recorder", "recording", f.all, f.all))
	f.settle(t, ctx)
	reads("filling a slot the outer one does not need", "annex", "healthy")
	// A slot it needs: the fault takes the outer one down, and the location
	// reads what the outer one reads.
	_, err = f.gw.SetSystemSlot(ctx, "", "system", "wing", storage.SystemSlotSpec{Name: "recorder", Holds: "systems", Quorum: new(1)})
	must(err)
	f.settle(t, ctx)
	reads("filling a slot the outer one needs", "annex", "outage")
	_, err = f.gw.SetSystemSlot(ctx, "", "system", "wing", storage.SystemSlotSpec{Name: "recorder", Holds: "systems", Quorum: new(0)})
	must(err)
	f.settle(t, ctx)
	reads("and no longer needs", "annex", "healthy")
	must(f.gw.UnassignChildSystem(ctx, "", "wing", "recorder", "recording", f.all, f.all))
	reads("giving the slot up", "annex", "outage")
}

// An install that counted an inner system twice records its location as worse
// than it is. The next boot appends the right verdict and rewrites nothing.
func TestTheBootPutsRightALocationThatCountedAnInnerSystem(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newHealthFixture(t)
	f.mustLocation(t, ctx, "hall", "building", nil)
	ids := map[string]string{}
	for _, name := range []string{"auditorium", "recording"} {
		s, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{Name: name, LocationName: ptrStr("hall")}, f.all, f.all, f.all)
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = s.ID
	}
	if _, _, err := f.gw.ExportRaiseSystemAlarm(ctx, ids["recording"], storage.SystemAlarmSpec{Severity: "high", Message: "down", DedupKey: "down"}); err != nil {
		t.Fatal(err)
	}
	before, got := f.recorded(t, ctx, "location", "hall")
	if got != "outage" {
		t.Fatalf("hall = %q, want outage", got)
	}
	// As the old rule left it: nested, and nothing worked out again. The
	// upgrade lists the location for the boot to recount.
	if err := migrate.RollbackBelow(f.dsn, dropSystemParentVersion); err != nil {
		t.Fatalf("bring the parent back: %v", err)
	}
	mustExec(t, f.conn, `update system set parent_id = $1 where id = $2`, ids["auditorium"], ids["recording"])
	if err := migrate.Run(f.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	if n, err := f.gw.HealNestedSystemHealth(ctx); err != nil || n != 1 {
		t.Fatalf("heal = %d, %v, want the one location", n, err)
	}
	if after, got := f.recorded(t, ctx, "location", "hall"); got != "healthy" || after != before+1 {
		t.Errorf("hall = %q with %d entries, want healthy appended to %d", got, after, before)
	}
	if n, err := f.gw.HealNestedSystemHealth(ctx); err != nil || n != 0 {
		t.Errorf("second heal = %d, %v, want none", n, err)
	}
	if n := scalar(t, f.conn, `select count(*)::text from location_health_recount_due`); n != "0" {
		t.Errorf("%s locations are still listed after the boot, want the list spent", n)
	}
}

// Deleting an outer system leaves the inner one to be counted where it is
// (#4061).
func TestDeletingTheOuterSystemCountsTheInnerOne(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newHealthFixture(t)
	f.mustLocation(t, ctx, "hall", "building", nil)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "stage", LocationName: ptrStr("hall")}, f.all, f.all, f.all)
	must(err)
	s, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "recording", LocationName: ptrStr("hall")}, f.all, f.all, f.all)
	must(err)
	must(f.gw.AddMemberSystem(ctx, "", "stage", "recording", f.all, f.all))
	_, _, err = f.gw.ExportRaiseSystemAlarm(ctx, s.ID, storage.SystemAlarmSpec{Severity: "high", Message: "down", DedupKey: "down"})
	must(err)
	if _, got := f.recorded(t, ctx, "location", "hall"); got == "outage" {
		t.Fatalf("hall = %q with the inner system in one there", got)
	}
	must(f.gw.DeleteSystem(ctx, "", "stage", f.all, f.all))
	if _, got := f.recorded(t, ctx, "location", "hall"); got != "outage" {
		t.Errorf("hall = %q after the outer system was deleted, want outage", got)
	}
}
