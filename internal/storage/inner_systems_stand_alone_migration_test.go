package storage_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/schedule"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/jackc/pgx/v5"
)

const innerSystemsVersion = "20261231230525"

// dropSystemParentVersion is the upgrade that drops a system's parent
// (#4588). Rolling it back brings the column back.
const dropSystemParentVersion = "20270102015748"

// runMigrationUp runs one migration's up statements again, by hand.
func runMigrationUp(t *testing.T, conn *pgx.Conn, version string) {
	t.Helper()
	files, err := fs.Glob(db.FS, "migrations/"+version+"_*.sql")
	if err != nil || len(files) != 1 {
		t.Fatalf("migration %s: %v %v", version, files, err)
	}
	raw, err := db.FS.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- migrate:down")
	mustExec(t, conn, up)
}

// innerFleet is a fleet as it stands before the upgrade (#4569): systems three
// deep, some with values of their own, one in another building, and one with no
// location anywhere above it. Each system holds one component.
//
//	outer (n1)                  lost (no location)
//	  mid                         lost-inner
//	    deep
//	  away (s1)
type innerFleet struct {
	*healthFixture
	systems []string
}

func newInnerFleet(t *testing.T) *innerFleet {
	t.Helper()
	f := &innerFleet{healthFixture: newHealthFixture(t), systems: []string{"outer", "mid", "deep", "away", "lost", "lost-inner"}}
	ctx := context.Background()
	f.mustLocation(t, ctx, "west", "campus", nil)
	f.mustLocation(t, ctx, "north", "building", ptrStr("west"))
	f.mustLocation(t, ctx, "n1", "room", ptrStr("north"))
	f.mustLocation(t, ctx, "south", "building", ptrStr("west"))
	f.mustLocation(t, ctx, "s1", "room", ptrStr("south"))

	for _, s := range []struct {
		name, parent, location string
	}{
		{"outer", "", "n1"}, {"mid", "outer", ""}, {"deep", "mid", ""}, {"away", "outer", "s1"},
		{"lost", "", ""}, {"lost-inner", "lost", ""},
	} {
		spec := storage.SystemSpec{Name: s.name}
		if s.parent != "" {
			spec.MemberOf, spec.MemberOfWrite = &s.parent, everything
		}
		if s.location != "" {
			spec.LocationName = &s.location
		}
		if _, err := f.gw.CreateSystem(ctx, "", spec, f.all, f.all, f.all); err != nil {
			t.Fatalf("create system %s: %v", s.name, err)
		}
		comp := "in-" + s.name
		if _, err := f.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: comp, ProductName: &f.bar.Name, SystemName: &s.name}, f.all, f.all, f.all, f.all, f.all); err != nil {
			t.Fatalf("create component %s: %v", comp, err)
		}
	}
	// Before the upgrade a system made inside another stored no location.
	mustExec(t, f.conn, `update system set location_id = null where name = any($1)`, []string{"mid", "deep", "lost-inner"})

	for _, key := range []string{"team", "tier", "zone", "site"} {
		if _, err := f.gw.CreateTag(ctx, "", storage.TagSpec{Name: key, AppliesTo: []string{"system", "location"}, Propagates: true}, f.all); err != nil {
			t.Fatalf("create tag %s: %v", key, err)
		}
	}
	if _, err := f.gw.CreateTag(ctx, "", storage.TagSpec{Name: "asset", AppliesTo: []string{"system"}}, f.all); err != nil {
		t.Fatalf("create tag asset: %v", err)
	}
	tagged := func(kind, owner, key, value string) {
		t.Helper()
		var name *string
		if owner != "" {
			name = &owner
		}
		if _, err := f.gw.SetTagBinding(ctx, "", key, kind, name, value, f.all, f.all); err != nil {
			t.Fatalf("tag %s %s: %s=%s: %v", kind, owner, key, value, err)
		}
	}
	tagged("system", "outer", "team", "outer")
	tagged("system", "outer", "tier", "gold")
	tagged("system", "outer", "asset", "outer-only")
	tagged("system", "mid", "team", "mid")
	tagged("system", "lost", "team", "lost")
	tagged("location", "n1", "zone", "north-zone")
	tagged("location", "n1", "tier", "location-tier")
	tagged("location", "west", "site", "west")

	variable := func(kind, owner, name, value string) {
		t.Helper()
		spec := storage.VariableSpec{Name: name, ValueType: "string", OwnerKind: kind, Value: json.RawMessage(`"` + value + `"`), OwnerRead: f.all}
		if owner != "" {
			spec.OwnerName = &owner
		}
		if _, err := f.gw.CreateVariable(ctx, "", spec, f.all); err != nil {
			t.Fatalf("variable %s %s: %s=%s: %v", kind, owner, name, value, err)
		}
	}
	variable("system", "outer", "volume", "outer")
	variable("system", "outer", "mode", "outer")
	variable("system", "mid", "mode", "mid")
	variable("system", "lost", "volume", "lost")
	variable("platform", "", "language", "platform")
	variable("location", "n1", "language", "location")
	variable("location", "n1", "wall", "location")

	for _, h := range []struct{ kind, owner, schedule string }{
		{"system", "outer", "hours-outer"}, {"system", "deep", "hours-deep"},
		{"system", "lost", "hours-lost"}, {"location", "s1", "hours-s1"},
	} {
		if _, err := f.gw.CreateSchedule(ctx, "", storage.Schedule{Name: h.schedule, Label: h.schedule, Definition: schedule.Always()}, f.all); err != nil {
			t.Fatalf("create schedule %s: %v", h.schedule, err)
		}
		if _, err := f.gw.SetServiceHours(ctx, "", h.kind, h.owner, h.schedule, f.all, f.all, true); err != nil {
			t.Fatalf("service hours on %s %s: %v", h.kind, h.owner, err)
		}
	}
	return f
}

// resolved is every value each system and component ends up with, one line each,
// and who can read and be told about each system.
func (f *innerFleet) resolved(t *testing.T, ctx context.Context) map[string]string {
	t.Helper()
	out := map[string]string{}
	hours := func(kind, id string) string {
		got, err := f.gw.ResolveServiceHours(ctx, kind, id, f.all)
		if err != nil {
			return "none"
		}
		return got.Schedule.Name
	}
	tags := func(kind, id string) string {
		got, err := f.gw.EffectiveTags(ctx, kind, []string{id})
		if err != nil {
			t.Fatalf("tags of %s: %v", id, err)
		}
		return fmt.Sprint(got[id])
	}
	placeName := map[string]string{}
	rows, err := f.conn.Query(ctx, `select id::text, name from location`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			t.Fatal(err)
		}
		placeName[id] = name
	}
	rows.Close()
	for _, name := range f.systems {
		sys, comp := f.idOf(t, ctx, "system", name), f.idOf(t, ctx, "component", "in-"+name)
		out[name+" tags"] = tags("system", sys)
		out[name+" hours"] = hours("system", sys)
		out["in-"+name+" tags"] = tags("component", comp)
		out["in-"+name+" hours"] = hours("component", comp)
		vars, err := f.gw.ResolveVariables(ctx, comp, f.all)
		if err != nil {
			t.Fatalf("variables of in-%s: %v", name, err)
		}
		set := map[string]string{}
		for _, v := range vars {
			if v.Winner && (v.Name == "volume" || v.Name == "mode" || v.Name == "language" || v.Name == "wall") {
				set[v.Name] = string(v.Value)
			}
		}
		out["in-"+name+" variables"] = fmt.Sprint(set)
		told, err := f.gw.ToldPlaces(ctx, []string{sys})
		if err != nil {
			t.Fatal(err)
		}
		var at []string
		for _, id := range told[sys] {
			at = append(at, placeName[id])
		}
		out[name+" told at"] = strings.Join(at, " ")
	}
	for _, loc := range []string{"west", "north", "n1", "south", "s1"} {
		list, err := f.gw.ListSystems(ctx, scope.Set{LocationIDs: []string{f.idOf(t, ctx, "location", loc)}})
		if err != nil {
			t.Fatalf("list systems as someone at %s: %v", loc, err)
		}
		var names []string
		for _, s := range list {
			names = append(names, s.Name)
		}
		slices.Sort(names)
		out["read at "+loc] = strings.Join(names, " ")
	}
	// Someone whose role is on an outer system itself.
	for _, root := range []string{"outer", "mid", "lost"} {
		list, err := f.gw.ListSystems(ctx, scope.Set{IDs: []string{f.idOf(t, ctx, "system", root)}})
		if err != nil {
			t.Fatalf("list systems as someone on %s: %v", root, err)
		}
		var names []string
		for _, s := range list {
			names = append(names, s.Name)
		}
		slices.Sort(names)
		out["read by a role on "+root] = strings.Join(names, " ")
	}
	return out
}

func (f *innerFleet) stored(t *testing.T, ctx context.Context) string {
	t.Helper()
	return scalar(t, f.conn, `select concat_ws(E'\n',
		(select string_agg(s.name || ' at ' || coalesce(l.name, '-'), ', ' order by s.name) from system s left join location l on l.id = s.location_id where s.name = any(array['outer','mid','deep','away','lost','lost-inner'])),
		(select string_agg(s.name || ' ' || t.name || '=' || b.value, ', ' order by s.name, t.name) from tag_binding b join tag t on t.id = b.tag_id join system s on s.id = b.system_id),
		(select string_agg(s.name || ' ' || v.name || '=' || (v.value #>> '{}'), ', ' order by s.name, v.name) from variable v join system s on s.id = v.system_id),
		(select string_agg(s.name || ' ' || c.name, ', ' order by s.name) from service_hours h join schedule c on c.id = h.schedule_id join system s on s.id = h.system_id))`)
}

// The upgrade writes on each inner system what it took from the systems around
// it, once, so nothing about it changes, and logs every write.
func TestTheUpgradeGivesAnInnerSystemItsOwnValues(t *testing.T) {
	t.Parallel()
	f := newInnerFleet(t)
	ctx := context.Background()
	// The component of an inner system with no location is down.
	if _, err := f.gw.RaiseAlarm(ctx, "", "in-deep", storage.AlarmSpec{Severity: "high", Message: "down"}); err != nil {
		t.Fatal(err)
	}
	if got := f.latestHealth(t, ctx, "location", "n1"); got != "healthy" {
		t.Fatalf("n1 = %s before the upgrade, want healthy", got)
	}
	// Rules read a variable that the inner systems' new location sets.
	mustExec(t, f.conn, `with r as (
			insert into system_calc_rule (name, reduce, output_lane, output_metric_type_id)
			select 'walls', '{}'::jsonb, 'metric', id from metric_type limit 1 returning id
		), b as (
			insert into system_calc_rule_binding (rule_id, system_id) select r.id, s.id from r, system s where s.name in ('mid', 'deep')
		)
		insert into system_calc_rule_variable_read (rule_id, variable_name) select id, 'wall' from r`)
	mustExec(t, f.conn, `delete from system_event_rule_due`)
	mustExec(t, f.conn, `delete from system_calc_rule_pending`)
	// The fleet as it stood, with each system made inside another naming it as
	// its parent.
	if err := migrate.RollbackBelow(f.dsn, dropSystemParentVersion); err != nil {
		t.Fatalf("bring the parent back: %v", err)
	}
	mustExec(t, f.conn, `update system s set parent_id = m.downstream_system_id
		from membership_relationship m where m.upstream_system_id = s.id`)
	mustExec(t, f.conn, `delete from membership_relationship where upstream_system_id is not null`)
	runMigrationUp(t, f.conn, innerSystemsVersion)

	wantStored := strings.Join([]string{
		"away at s1, deep at n1, lost at -, lost-inner at -, mid at n1, outer at n1",
		"away team=outer, away tier=gold, deep team=mid, deep tier=gold, lost team=lost, lost-inner team=lost, mid team=mid, mid tier=gold, outer asset=outer-only, outer team=outer, outer tier=gold",
		"away mode=outer, away volume=outer, deep mode=mid, deep volume=outer, lost volume=lost, lost-inner volume=lost, mid mode=mid, mid volume=outer, outer mode=outer, outer volume=outer",
		"away hours-outer, deep hours-deep, lost hours-lost, lost-inner hours-lost, mid hours-outer, outer hours-outer",
	}, "\n")
	// The health fixture's own system is not part of this.
	if got := f.stored(t, ctx); got != wantStored {
		t.Errorf("after the upgrade the systems hold\n%s\nwant\n%s", got, wantStored)
	}

	// The rules of the systems given a location are marked to run again.
	for _, table := range []string{"system_event_rule_due", "system_calc_rule_pending"} {
		marked := scalar(t, f.conn, `select coalesce(string_agg(distinct s.name, ' ' order by s.name), '')
			from `+table+` d join system s on s.id = d.system_id where s.name = any('{outer,mid,deep,away,lost,lost-inner}')`)
		if marked != "deep mid" {
			t.Errorf("%s marks %q after the upgrade, want the two systems it placed", table, marked)
		}
	}

	// Every write is in the audit log: the system, what, and where from.
	logged := scalar(t, f.conn, `select coalesce(string_agg(concat_ws(' ', s.name, a.new->>'what', nullif(a.new->>'name', ''), a.new->>'value', 'from', a.new->>'from_name'), E'\n'
			order by s.name, a.new->>'what', a.new->>'name'), '')
		from audit_log a join system s on s.id::text = a.resource_id
		where a.resource = 'system' and a.new->>'upgrade' = 'inner-systems-stand-alone'`)
	wantLogged := strings.Join([]string{
		"away service_hours hours-outer from outer",
		"away tag team outer from outer",
		"away tag tier gold from outer",
		"away variable mode outer from outer",
		"away variable volume outer from outer",
		"deep location n1 from outer",
		"deep location_tag site west from west",
		"deep location_tag zone north-zone from n1",
		"deep location_variable language location from n1",
		"deep location_variable wall location from n1",
		"deep tag team mid from mid",
		"deep tag tier gold from outer",
		"deep variable mode mid from mid",
		"deep variable volume outer from outer",
		"lost-inner service_hours hours-lost from lost",
		"lost-inner tag team lost from lost",
		"lost-inner variable volume lost from lost",
		"mid location n1 from outer",
		"mid location_tag site west from west",
		"mid location_tag zone north-zone from n1",
		"mid location_variable language location from n1",
		"mid location_variable wall location from n1",
		"mid service_hours hours-outer from outer",
		"mid tag tier gold from outer",
		"mid variable volume outer from outer",
	}, "\n")
	if logged != wantLogged {
		t.Errorf("the audit log holds\n%s\nwant\n%s", logged, wantLogged)
	}

	// A second run writes nothing.
	stored, entries := f.stored(t, ctx), scalar(t, f.conn, `select count(*)::text from audit_log`)
	runMigrationUp(t, f.conn, innerSystemsVersion)
	if again := f.stored(t, ctx); again != stored {
		t.Errorf("a second run changed the systems to\n%s", again)
	}
	if n := scalar(t, f.conn, `select count(*)::text from audit_log`); n != entries {
		t.Errorf("a second run took the audit log from %s entries to %s", entries, n)
	}

	// Then the parents become memberships (#4588).
	if err := migrate.Run(f.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}

	// What each resolves to. Values that came down from a system are the same as
	// before. An inner system with no location of its own also gets its new
	// location's values now, which it did not before (mid and deep).
	placed := "map[site:west team:%s tier:gold zone:north-zone]"
	want := map[string]string{
		"outer tags": "map[asset:outer-only site:west team:outer tier:gold zone:north-zone]",
		"mid tags":   fmt.Sprintf(placed, "mid"),
		"deep tags":  fmt.Sprintf(placed, "mid"),
		"away tags":  "map[site:west team:outer tier:gold]",
		"lost tags":  "map[team:lost]", "lost-inner tags": "map[team:lost]",

		"outer hours": "hours-outer", "mid hours": "hours-outer", "deep hours": "hours-deep",
		"away hours": "hours-outer", "lost hours": "hours-lost", "lost-inner hours": "hours-lost",
		"in-outer hours": "hours-outer", "in-mid hours": "hours-outer", "in-deep hours": "hours-deep",
		"in-away hours": "hours-outer", "in-lost hours": "hours-lost", "in-lost-inner hours": "hours-lost",

		"in-outer tags": "map[team:outer tier:gold]", "in-mid tags": "map[team:mid tier:gold]",
		"in-deep tags": "map[team:mid tier:gold]", "in-away tags": "map[team:outer tier:gold]",
		"in-lost tags": "map[team:lost]", "in-lost-inner tags": "map[team:lost]",

		"in-outer variables":      `map[language:"platform" mode:"outer" volume:"outer"]`,
		"in-mid variables":        `map[language:"platform" mode:"mid" volume:"outer"]`,
		"in-deep variables":       `map[language:"platform" mode:"mid" volume:"outer"]`,
		"in-away variables":       `map[language:"platform" mode:"outer" volume:"outer"]`,
		"in-lost variables":       `map[language:"platform" volume:"lost"]`,
		"in-lost-inner variables": `map[language:"platform" volume:"lost"]`,

		"outer told at": "n1 north west", "mid told at": "n1 north west", "deep told at": "n1 north west",
		"away told at": "s1 south west", "lost told at": "", "lost-inner told at": "",

		"read at west": "away deep mid outer", "read at north": "deep mid outer", "read at n1": "deep mid outer",
		"read at south": "away", "read at s1": "away",
	}
	got := f.resolved(t, ctx)
	for _, key := range slices.Sorted(maps.Keys(want)) {
		if got[key] != want[key] {
			t.Errorf("%s = %s, want %s", key, got[key], want[key])
		}
	}

	// An inner system reaches its new location through the outer one (#4061),
	// so the upgrade changes no location's health.
	if n, err := f.gw.HealNestedSystemHealth(ctx); err != nil || n != 0 {
		t.Errorf("the boot recompute took %d locations, %v, want none", n, err)
	}
	if got := f.latestHealth(t, ctx, "location", "n1"); got != "healthy" {
		t.Errorf("n1 = %s after the upgrade, want healthy while outer is", got)
	}

	// A later change to an outer system reaches no inner one.
	before := f.resolved(t, ctx)
	outer := "outer"
	if _, err := f.gw.SetTagBinding(ctx, "", "tier", "system", &outer, "silver", f.all, f.all); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.SetServiceHours(ctx, "", "system", outer, "hours-lost", f.all, f.all, true); err != nil {
		t.Fatal(err)
	}
	after := f.resolved(t, ctx)
	for _, name := range []string{"mid", "deep", "away"} {
		for _, key := range []string{name + " tags", name + " hours", "in-" + name + " tags", "in-" + name + " hours", "in-" + name + " variables"} {
			if after[key] != before[key] {
				t.Errorf("after a change to outer, %s went from %s to %s", key, before[key], after[key])
			}
		}
	}
}

func (f *innerFleet) latestHealth(t *testing.T, ctx context.Context, kind, name string) string {
	t.Helper()
	_, v := f.recorded(t, ctx, kind, name)
	return v
}

// A system the upgrade places can read a new limit from its location, and its
// rules are run again: an alarm the new limit calls for opens after the upgrade
// with nothing else changing (#4569).
func TestTheUpgradeOpensTheAlarmANewLimitCallsFor(t *testing.T) {
	t.Parallel()
	f := newRuleFixture(t)
	all := f.all
	// room-101 as an inner system stood before the upgrade: inside another, with
	// no location of its own.
	if _, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: "wing", LocationName: ptrStr("hq")}, all, all, all); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(f.ctx)
	if err := migrate.RollbackBelow(f.dsn, dropSystemParentVersion); err != nil {
		t.Fatalf("bring the parent back: %v", err)
	}
	mustExec(t, conn, `update system set parent_id = (select id from system where name = 'wing'), location_id = null where name = 'room-101'`)
	for _, v := range []struct{ kind, owner, value string }{{"platform", "", "100"}, {"location", "hq", "50"}} {
		spec := storage.VariableSpec{Name: "max-rtt", ValueType: "float", OwnerKind: v.kind, Value: json.RawMessage(v.value), OwnerRead: all}
		if v.owner != "" {
			spec.OwnerName = &v.owner
		}
		if _, err := f.gw.CreateVariable(f.ctx, "", spec, all); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := createBoundRule(f.ctx, f.gw, "classroom-std", storage.SystemEventRuleSpec{ComponentRead: all, SystemRead: all, Name: "slow-projector",
		FireCriteria: sp(`slot.projection["light-source-hours"] > var["max-rtt"]`), Severity: sp("high"), VariableRead: all}); err != nil {
		t.Fatal(err)
	}
	if err := insertMetrics(f.ctx, f.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: f.projectorN,
		Key: "light-source-hours", Value: 80, TS: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	if n := len(f.open(t)); n != 0 {
		t.Fatalf("%d open alarms under the platform's 100 before the upgrade, want none", n)
	}

	runMigrationUp(t, conn, innerSystemsVersion)
	if err := migrate.Run(f.dsn); err != nil {
		t.Fatalf("migrate forward: %v", err)
	}
	// The upgraded server starts afresh.
	gw, err := storage.NewPG(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	f.gw = gw
	f.sweep(t)
	if n := len(f.open(t)); n != 1 {
		t.Fatalf("%d open alarms under hq's 50 after the upgrade, want one", n)
	}
}
