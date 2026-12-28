package storage_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/servicehours"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// scheduleRig is a seeded gateway with a small place tree, a few systems and
// components, and three schedules (#4172):
//
//	campus
//	  bldg
//	    room-b
//	other (a second root)
//
//	sys-room    in bldg
//	  sys-nested   inside sys-room, no place of its own
//	sys-own     in bldg   [sys-hours]
//	  sys-nested-own  inside sys-own   [nested-hours]
//	sys-unplaced      no place
//	  sys-unplaced-child
//	sys-other   in other
//	sys-both    in room-b, inside sys-own (its own place, then the outer system's schedule)
type scheduleRig struct {
	gw   *storage.PG
	conn *pgx.Conn
	ctx  context.Context
	ids  map[string]string // place and system names to ids
}

func scheduleTime(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func newScheduleRig(t *testing.T) *scheduleRig {
	t.Helper()
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	r := &scheduleRig{gw: gw, conn: conn, ctx: ctx, ids: map[string]string{}}
	for _, l := range []struct{ name, typ, parent string }{
		{"campus", "campus", ""}, {"bldg", "building", "campus"}, {"room-b", "room", "bldg"}, {"other", "campus", ""},
	} {
		spec := storage.LocationSpec{Name: l.name, LocationType: l.typ}
		if l.parent != "" {
			spec.ParentName = strptr(l.parent)
		}
		loc, err := gw.CreateLocation(ctx, "", spec, all, all)
		if err != nil {
			t.Fatalf("create location %s: %v", l.name, err)
		}
		r.ids[l.name] = loc.ID
	}
	for _, s := range []struct{ name, parent, loc string }{
		{"sys-room", "", "bldg"}, {"sys-nested", "sys-room", ""},
		{"sys-own", "", "bldg"}, {"sys-nested-own", "sys-own", ""},
		{"sys-unplaced", "", ""}, {"sys-unplaced-child", "sys-unplaced", ""},
		{"sys-other", "", "other"}, {"sys-both", "sys-own", "room-b"},
	} {
		spec := storage.SystemSpec{Name: s.name}
		if s.parent != "" {
			spec.ParentName = strptr(s.parent)
		}
		if s.loc != "" {
			spec.LocationName = strptr(s.loc)
		}
		sys, err := gw.CreateSystem(ctx, "", spec, all, all, all)
		if err != nil {
			t.Fatalf("create system %s: %v", s.name, err)
		}
		r.ids[s.name] = sys.ID
	}
	for _, c := range []struct{ name, sys, loc string }{
		{"comp-primary", "sys-own", "bldg"}, {"comp-place", "", "bldg"}, {"comp-none", "", ""}, {"comp-nested", "sys-nested", ""},
		{"comp-away", "sys-other", "room-b"}, {"comp-in-unplaced", "sys-unplaced", "bldg"},
	} {
		spec := storage.ComponentSpec{Name: c.name}
		if c.sys != "" {
			spec.SystemName = strptr(c.sys)
		}
		if c.loc != "" {
			spec.LocationName = strptr(c.loc)
		}
		comp, err := gw.CreateComponent(ctx, "", spec, all, all, all, all, all)
		if err != nil {
			t.Fatalf("create component %s: %v", c.name, err)
		}
		r.ids[c.name] = comp.ID
	}
	return r
}

func (r *scheduleRig) schedule(t *testing.T, name, zone string) {
	t.Helper()
	_, err := r.gw.CreateServiceSchedule(r.ctx, "", storage.ServiceSchedule{Name: name, Label: name,
		Definition: servicehours.Definition{TimeZone: zone, Weekly: servicehours.Week{Monday: []servicehours.Span{{From: "09:00", To: "17:00"}}}}}, all)
	if err != nil {
		t.Fatalf("create schedule %s: %v", name, err)
	}
}

func (r *scheduleRig) assign(t *testing.T, kind, owner, schedule string) {
	t.Helper()
	if _, err := r.gw.SetServiceScheduleAssignment(r.ctx, "", kind, owner, schedule, all, all, true); err != nil {
		t.Fatalf("assign %s to %s %s: %v", schedule, kind, owner, err)
	}
}

func (r *scheduleRig) resolve(t *testing.T, kind, name string) *storage.ResolvedServiceSchedule {
	t.Helper()
	res, err := r.gw.ResolveServiceSchedule(r.ctx, kind, r.ids[name], all)
	if err != nil {
		t.Fatalf("resolve %s %s: %v", kind, name, err)
	}
	return res
}

func TestServiceScheduleSeedAndPlatformStart(t *testing.T) {
	t.Parallel()
	r := newScheduleRig(t)
	got, err := r.gw.GetServiceSchedule(r.ctx, storage.ServiceScheduleAlways)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Official || got.Label != "Always" || got.Definition.TimeZone != "UTC" {
		t.Errorf("always = %+v, want official, labelled Always, in UTC", got)
	}
	s, err := servicehours.Compile(got.Definition)
	if err != nil {
		t.Fatal(err)
	}
	if !s.IsOpen(scheduleTime(t, "2026-12-25T03:33:00Z")) {
		t.Error("always must be open at any instant")
	}
	pa, err := r.gw.GetPlatformServiceSchedule(r.ctx)
	if err != nil || pa.ServiceSchedule.Name != "always" {
		t.Fatalf("the platform starts on always, got %+v, %v", pa, err)
	}
	// A second boot leaves an operator's platform choice alone.
	r.schedule(t, "hq-hours", "America/Denver")
	r.assign(t, "platform", "", "hq-hours")
	if err := seed.Run(r.ctx, r.gw); err != nil {
		t.Fatalf("reseed: %v", err)
	}
	if pa, _ = r.gw.GetPlatformServiceSchedule(r.ctx); pa.ServiceSchedule.Name != "hq-hours" {
		t.Errorf("a boot replaced the operator's platform schedule with %q", pa.ServiceSchedule.Name)
	}
}

func TestServiceScheduleCatalog(t *testing.T) {
	t.Parallel()
	r := newScheduleRig(t)
	r.schedule(t, "campus-hours", "America/Denver")
	// Create: duplicate name, bad zone, bad name, no all-scope grant.
	def := servicehours.Definition{TimeZone: "America/Denver"}
	if _, err := r.gw.CreateServiceSchedule(r.ctx, "", storage.ServiceSchedule{Name: "campus-hours", Definition: def}, all); !errors.Is(err, storage.ErrServiceScheduleExists) {
		t.Errorf("duplicate name = %v, want ErrServiceScheduleExists", err)
	}
	if _, err := r.gw.CreateServiceSchedule(r.ctx, "", storage.ServiceSchedule{Name: "bad-zone", Definition: servicehours.Definition{TimeZone: "Mars/Olympus"}}, all); !errors.Is(err, storage.ErrServiceScheduleInvalid) {
		t.Errorf("bad zone = %v, want ErrServiceScheduleInvalid", err)
	}
	if _, err := r.gw.CreateServiceSchedule(r.ctx, "", storage.ServiceSchedule{Name: "Bad Name", Definition: def}, all); !errors.Is(err, storage.ErrServiceScheduleInvalid) {
		t.Errorf("bad name = %v, want ErrServiceScheduleInvalid", err)
	}
	if _, err := r.gw.CreateServiceSchedule(r.ctx, "", storage.ServiceSchedule{Name: "scoped", Definition: def}, scope.Set{IDs: []string{r.ids["campus"]}}); !errors.Is(err, storage.ErrServiceScheduleForbidden) {
		t.Errorf("scoped create = %v, want ErrServiceScheduleForbidden", err)
	}
	// Update: hours and zone change, the name can change, and the row round-trips.
	week := servicehours.Week{Tuesday: []servicehours.Span{{From: "08:00", To: "12:00"}}}
	dates := []servicehours.DateHours{{Date: "2026-12-25"}}
	zone := "Asia/Tokyo"
	up, err := r.gw.UpdateServiceSchedule(r.ctx, "", "campus-hours", storage.ServiceSchedulePatch{TimeZone: &zone, Weekly: &week, Dates: &dates, Name: strptr("campus-hours-2")}, all)
	if err != nil {
		t.Fatal(err)
	}
	if up.Name != "campus-hours-2" || up.Definition.TimeZone != "Asia/Tokyo" || len(up.Definition.Weekly.Tuesday) != 1 || len(up.Definition.Dates) != 1 || len(up.Definition.Weekly.Monday) != 0 {
		t.Errorf("updated = %+v", up)
	}
	bad := "Nowhere/Land"
	if _, err := r.gw.UpdateServiceSchedule(r.ctx, "", "campus-hours-2", storage.ServiceSchedulePatch{TimeZone: &bad}, all); !errors.Is(err, storage.ErrServiceScheduleInvalid) {
		t.Errorf("update to a bad zone = %v, want ErrServiceScheduleInvalid", err)
	}
	if _, err := r.gw.UpdateServiceSchedule(r.ctx, "", "campus-hours-2", storage.ServiceSchedulePatch{Label: strptr("x")}, scope.Set{}); !errors.Is(err, storage.ErrServiceScheduleForbidden) {
		t.Errorf("update without all scope = %v, want ErrServiceScheduleForbidden", err)
	}
	// The built-in is read-only, and read by uuid as well as name.
	if _, err := r.gw.UpdateServiceSchedule(r.ctx, "", "always", storage.ServiceSchedulePatch{Label: strptr("x")}, all); !errors.Is(err, storage.ErrServiceScheduleOfficial) {
		t.Errorf("update official = %v, want ErrServiceScheduleOfficial", err)
	}
	if err := r.gw.DeleteServiceSchedule(r.ctx, "", "always", all); !errors.Is(err, storage.ErrServiceScheduleOfficial) {
		t.Errorf("delete official = %v, want ErrServiceScheduleOfficial", err)
	}
	byName, _ := r.gw.GetServiceSchedule(r.ctx, "campus-hours-2")
	if byID, err := r.gw.GetServiceSchedule(r.ctx, byName.ID); err != nil || byID.Name != "campus-hours-2" {
		t.Errorf("get by uuid = %+v, %v", byID, err)
	}
	if _, err := r.gw.GetServiceSchedule(r.ctx, "nope"); !errors.Is(err, storage.ErrServiceScheduleNotFound) {
		t.Errorf("get missing = %v, want ErrServiceScheduleNotFound", err)
	}
	// In use: assigned to a place, it cannot be deleted; unassigned, it can.
	r.assign(t, "location", "campus", "campus-hours-2")
	if err := r.gw.DeleteServiceSchedule(r.ctx, "", "campus-hours-2", all); !errors.Is(err, storage.ErrServiceScheduleInUse) {
		t.Errorf("delete in use = %v, want ErrServiceScheduleInUse", err)
	}
	if err := r.gw.DeleteServiceScheduleAssignment(r.ctx, "", "location", "campus", all, all); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.DeleteServiceSchedule(r.ctx, "", "campus-hours-2", all); err != nil {
		t.Errorf("delete unused = %v", err)
	}
	list, err := r.gw.ListServiceSchedules(r.ctx)
	if err != nil || len(list) != 1 || list[0].Name != "always" {
		t.Errorf("list = %v, %v, want only always left", list, err)
	}
	// Every write left its audit row.
	for _, verb := range []string{"create", "update", "delete"} {
		var n int
		if err := r.conn.QueryRow(r.ctx, `select count(*) from audit_log where resource = 'service_schedule' and verb = $1`, verb).Scan(&n); err != nil || n == 0 {
			t.Errorf("no audit row for %s (%d, %v)", verb, n, err)
		}
	}
}

func TestServiceScheduleClosestAssignmentWins(t *testing.T) {
	t.Parallel()
	r := newScheduleRig(t)
	for _, n := range []string{"campus-hours", "bldg-hours", "sys-hours", "nested-hours", "room-hours"} {
		r.schedule(t, n, "America/Denver")
	}
	r.assign(t, "location", "campus", "campus-hours")
	r.assign(t, "location", "room-b", "room-hours")
	r.assign(t, "system", "sys-own", "sys-hours")
	r.assign(t, "system", "sys-nested-own", "nested-hours")

	cases := []struct {
		name, kind, place string
		want, source      string // schedule name, and the source's kind and name ("platform" has none)
	}{
		// A location takes its own, else the nearest above it.
		{"a location with its own", "location", "room-b", "room-hours", "location room-b"},
		{"a location inherits from its parent", "location", "bldg", "campus-hours", "location campus"},
		{"the assigned location itself", "location", "campus", "campus-hours", "location campus"},
		{"a root with no assignment falls to the platform", "location", "other", "always", "platform"},
		// A system takes its own, else the systems around it, else its place chain.
		{"a system with its own beats its place", "system", "sys-own", "sys-hours", "system sys-own"},
		{"a system inherits from its place", "system", "sys-room", "campus-hours", "location campus"},
		{"a system inside another inherits from the outer system's place", "system", "sys-nested", "campus-hours", "location campus"},
		{"a nested system with its own beats the outer system", "system", "sys-nested-own", "nested-hours", "system sys-nested-own"},
		{"a system with its own place and an outer system with a schedule takes the outer system first", "system", "sys-both", "sys-hours", "system sys-own"},
		{"a system placed in a root with no assignment", "system", "sys-other", "always", "platform"},
		{"a system with no place is on the platform", "system", "sys-unplaced", "always", "platform"},
		{"a system inside a placeless system is on the platform", "system", "sys-unplaced-child", "always", "platform"},
		// A component follows its primary system, else its place.
		{"a component follows its primary system", "component", "comp-primary", "sys-hours", "system sys-own"},
		{"a component follows its place without one", "component", "comp-place", "campus-hours", "location campus"},
		{"a component with neither is on the platform", "component", "comp-none", "always", "platform"},
		{"a component follows its primary system's outer place", "component", "comp-nested", "campus-hours", "location campus"},
		// Its own location counts only when it has no primary system.
		{"a component placed away from its system follows the system", "component", "comp-away", "always", "platform"},
		{"a component in a system with no location follows the system, not its own location", "component", "comp-in-unplaced", "always", "platform"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := r.resolve(t, c.kind, c.place)
			src := res.Source()
			got := src.OwnerKind
			if src.OwnerName != "" {
				got += " " + src.OwnerName
			}
			if res.Schedule.Name != c.want || got != c.source {
				t.Errorf("%s %s = %s from %s, want %s from %s", c.kind, c.place, res.Schedule.Name, got, c.want, c.source)
			}
		})
	}

	// The candidates list every assignment that reaches a place, nearest first,
	// and only the first is the winner.
	res := r.resolve(t, "system", "sys-nested-own")
	var got []string
	for i, c := range res.Candidates {
		got = append(got, c.OwnerKind+":"+c.ServiceSchedule.Name)
		if c.Winner != (i == 0) {
			t.Errorf("candidate %d winner = %v", i, c.Winner)
		}
	}
	want := []string{"system:nested-hours", "system:sys-hours", "location:campus-hours", "platform:always"}
	if len(got) != len(want) {
		t.Fatalf("candidates = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("candidates = %v, want %v", got, want)
			break
		}
	}

	// Removing the nearest assignment hands the place to the next one up.
	if err := r.gw.DeleteServiceScheduleAssignment(r.ctx, "", "system", "sys-own", all, all); err != nil {
		t.Fatal(err)
	}
	if res := r.resolve(t, "system", "sys-own"); res.Schedule.Name != "campus-hours" {
		t.Errorf("after removing sys-own's, it is on %q, want campus-hours", res.Schedule.Name)
	}
	if err := r.gw.DeleteServiceScheduleAssignment(r.ctx, "", "system", "sys-own", all, all); !errors.Is(err, storage.ErrServiceScheduleAssignmentNotFound) {
		t.Errorf("remove again = %v, want ErrServiceScheduleAssignmentNotFound", err)
	}
	// Reassigning an owner changes the one row.
	r.assign(t, "location", "campus", "room-hours")
	if res := r.resolve(t, "location", "bldg"); res.Schedule.Name != "room-hours" {
		t.Errorf("after reassigning campus, bldg is on %q, want room-hours", res.Schedule.Name)
	}
	var n int
	if err := r.conn.QueryRow(r.ctx, `select count(*) from service_schedule_assignment where owner_kind = 'location' and location_id = $1`, r.ids["campus"]).Scan(&n); err != nil || n != 1 {
		t.Errorf("campus holds %d assignments (%v), want exactly one", n, err)
	}
}

func TestServiceScheduleFollowsAMovedSystemAndAPlatformChange(t *testing.T) {
	t.Parallel()
	r := newScheduleRig(t)
	r.schedule(t, "campus-hours", "America/Denver")
	r.schedule(t, "all-night", "UTC")
	r.assign(t, "location", "campus", "campus-hours")
	if got := r.resolve(t, "system", "sys-other").Schedule.Name; got != "always" {
		t.Fatalf("before the move sys-other is on %q, want always", got)
	}
	if _, err := r.gw.MoveSystem(r.ctx, "", "sys-other", storage.SystemMove{LocationName: strptr("bldg")}, all, all, all); err != nil {
		t.Fatal(err)
	}
	if got := r.resolve(t, "system", "sys-other").Schedule.Name; got != "campus-hours" {
		t.Errorf("after the move sys-other is on %q, want campus-hours", got)
	}
	// Changing the platform's moves every place that has nothing nearer.
	r.assign(t, "platform", "", "all-night")
	if got := r.resolve(t, "location", "other").Schedule.Name; got != "all-night" {
		t.Errorf("after the platform change, other is on %q, want all-night", got)
	}
	if got := r.resolve(t, "location", "bldg").Schedule.Name; got != "campus-hours" {
		t.Errorf("a platform change moved bldg to %q, want campus-hours", got)
	}
}

func TestServiceScheduleAssignmentsDieWithTheirOwner(t *testing.T) {
	t.Parallel()
	r := newScheduleRig(t)
	r.schedule(t, "room-hours", "America/Denver")
	if _, err := r.gw.CreateLocation(r.ctx, "", storage.LocationSpec{Name: "spare", LocationType: "campus"}, all, all); err != nil {
		t.Fatal(err)
	}
	r.assign(t, "location", "spare", "room-hours")
	r.assign(t, "system", "sys-unplaced-child", "room-hours")
	if err := r.gw.DeleteLocation(r.ctx, "", "spare", all, all); err != nil {
		t.Fatal(err)
	}
	if err := r.gw.DeleteSystem(r.ctx, "", "sys-unplaced-child", all, all); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := r.conn.QueryRow(r.ctx, `select count(*) from service_schedule_assignment where owner_kind <> 'platform'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d assignments outlived their owners (%v)", n, err)
	}
	if err := r.gw.DeleteServiceSchedule(r.ctx, "", "room-hours", all); err != nil {
		t.Errorf("a schedule only dead owners held cannot be deleted: %v", err)
	}
}

func TestServiceScheduleAssignmentScope(t *testing.T) {
	t.Parallel()
	r := newScheduleRig(t)
	r.schedule(t, "campus-hours", "America/Denver")
	r.assign(t, "location", "campus", "campus-hours")
	inBldg := scope.Set{IDs: []string{r.ids["bldg"]}}

	// A viewer scoped to bldg cannot see, or assign, a schedule outside it.
	if _, err := r.gw.SetServiceScheduleAssignment(r.ctx, "", "location", "other", "campus-hours", inBldg, inBldg, false); !errors.Is(err, storage.ErrLocationNotFound) {
		t.Errorf("assign outside read scope = %v, want ErrLocationNotFound", err)
	}
	if _, err := r.gw.SetServiceScheduleAssignment(r.ctx, "", "location", "campus", "campus-hours", inBldg, inBldg, false); !errors.Is(err, storage.ErrLocationNotFound) {
		t.Errorf("assign to a parent above its scope = %v, want ErrLocationNotFound", err)
	}
	if err := r.gw.DeleteServiceScheduleAssignment(r.ctx, "", "location", "campus", inBldg, inBldg); !errors.Is(err, storage.ErrLocationNotFound) {
		t.Errorf("remove outside read scope = %v, want ErrLocationNotFound", err)
	}
	// Readable but not writable is a refusal that names the row, not a 404.
	if _, err := r.gw.SetServiceScheduleAssignment(r.ctx, "", "location", "room-b", "campus-hours", inBldg, scope.Set{}, false); !errors.Is(err, storage.ErrLocationForbidden) {
		t.Errorf("assign readable but not writable = %v, want ErrLocationForbidden", err)
	}
	if _, err := r.gw.SetServiceScheduleAssignment(r.ctx, "", "system", "sys-other", "campus-hours", inBldg, inBldg, false); !errors.Is(err, storage.ErrSystemNotFound) {
		t.Errorf("assign a system outside scope = %v, want ErrSystemNotFound", err)
	}
	// Inside its scope it works, and a schedule that does not exist is its own refusal.
	if _, err := r.gw.SetServiceScheduleAssignment(r.ctx, "", "location", "room-b", "campus-hours", inBldg, inBldg, false); err != nil {
		t.Errorf("assign inside scope = %v", err)
	}
	if _, err := r.gw.SetServiceScheduleAssignment(r.ctx, "", "location", "room-b", "no-such", inBldg, inBldg, false); !errors.Is(err, storage.ErrServiceScheduleNotFound) {
		t.Errorf("assign a missing schedule = %v, want ErrServiceScheduleNotFound", err)
	}
	// The platform needs platform:update, whatever the scope.
	if _, err := r.gw.SetServiceScheduleAssignment(r.ctx, "", "platform", "", "campus-hours", all, all, false); !errors.Is(err, storage.ErrServiceScheduleAssignmentForbidden) {
		t.Errorf("platform without platform:update = %v, want ErrServiceScheduleAssignmentForbidden", err)
	}
	// Reading: a place outside the read scope is not found.
	if _, err := r.gw.ResolveServiceSchedule(r.ctx, "location", r.ids["other"], inBldg); !errors.Is(err, storage.ErrLocationNotFound) {
		t.Errorf("resolve outside scope = %v, want ErrLocationNotFound", err)
	}
	if _, err := r.gw.ResolveServiceSchedule(r.ctx, "system", r.ids["sys-other"], inBldg); !errors.Is(err, storage.ErrSystemNotFound) {
		t.Errorf("resolve a system outside scope = %v, want ErrSystemNotFound", err)
	}
	// Inside, the answer is the inherited one, and it names where it came from;
	// the API hides the name of a place the reader cannot open.
	res, err := r.gw.ResolveServiceSchedule(r.ctx, "location", r.ids["bldg"], inBldg)
	if err != nil || res.Schedule.Name != "campus-hours" || res.Source().OwnerName != "campus" {
		t.Errorf("resolve inside scope = %+v, %v", res, err)
	}
	// Writes leave an audit row.
	var n int
	if err := r.conn.QueryRow(r.ctx, `select count(*) from audit_log where resource = 'service_schedule_assignment' and verb in ('create', 'update')`).Scan(&n); err != nil || n == 0 {
		t.Errorf("no audit row for the assignments (%d, %v)", n, err)
	}
}

// An assignment that resolves a schedule while someone deletes it must end as
// "no such schedule" (the 422 an unknown name already gets), never a raw
// foreign-key error that reads as a server fault.
func TestServiceScheduleAssignedWhileDeleted(t *testing.T) {
	t.Parallel()
	r := newScheduleRig(t)
	r.schedule(t, "gone", "UTC")
	tx, err := r.conn.Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(r.ctx, `delete from service_schedule where name = 'gone'`); err != nil {
		t.Fatal(err)
	}
	res := make(chan error, 1)
	go func() {
		_, err := r.gw.SetServiceScheduleAssignment(r.ctx, "", "location", "other", "gone", all, all, true)
		res <- err
	}()
	time.Sleep(500 * time.Millisecond)
	if err := tx.Commit(r.ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-res; !errors.Is(err, storage.ErrServiceScheduleNotFound) {
		t.Fatalf("assigning a schedule deleted at the same moment = %v, want ErrServiceScheduleNotFound", err)
	}
}
