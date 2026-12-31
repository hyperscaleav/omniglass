package storage_test

import (
	"errors"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/accesspath"
)

// relFixture is a seeded gateway with a service (ucc-cloud), its
// pushing endpoint-less self, and two systems (room-a, room-b).
type relFixture struct {
	writerFixture
	managedBy string
	rooms     map[string]string
}

func newRelFixture(t *testing.T) relFixture {
	t.Helper()
	f := newWriterFixture(t)
	all := scope.Set{All: true}
	c, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "ucc-cloud"}, all, all, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	rf := relFixture{writerFixture: f, managedBy: c.ID, rooms: map[string]string{}}
	for _, name := range []string{"room-a", "room-b"} {
		s, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: name}, all, all, all)
		if err != nil {
			t.Fatalf("create system %s: %v", name, err)
		}
		rf.rooms[name] = s.ID
	}
	return rf
}

func allRelScopes() storage.RelationshipScopes {
	all := scope.Set{All: true}
	return storage.RelationshipScopes{ComponentRead: all, ComponentUpdate: all, SystemRead: all, SystemUpdate: all, ComponentCommand: all}
}

func manageRoom(value, system string) storage.RelationshipSpec {
	return storage.RelationshipSpec{Type: "manages", UpstreamKind: "component", Upstream: "ucc-cloud",
		DownstreamKind: "system", Downstream: system, Key: "ucc-room-id", Value: value}
}

// The relationship_type table holds exactly the shipped catalog, and each
// type's own table matches its catalog row: its columns (every table's, the
// end pairs its kinds allow, its extra columns), and each end's foreign keys
// removing the row with the end (#3632).
func TestTheRelationshipTablesMatchTheirCatalogRows(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newWriterFixture(t)
	got, err := f.gw.ListRelationshipTypes(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := relationship.Catalog()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("relationship_type rows\n got %+v\nwant %+v", got, want)
	}
	// A type the code no longer ships is deleted on the next boot.
	if _, err := f.conn.Exec(f.ctx, `insert into relationship_type (name, upstream_verb, downstream_verb, upstream_kinds, downstream_kinds,
		upstream_permission, on_delete_upstream, on_delete_downstream, freshness)
		values ('retired', 'a', 'b', '{component}', '{component}', 'read', 'removed', 'removed', 'none')`); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.ReconcileRelationshipTypes(f.ctx, relationship.Catalog()); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, `select count(*) from relationship_type where name = 'retired'`); n != 0 {
		t.Fatal("a type dropped from the catalog survived the reconcile")
	}

	for _, ty := range want {
		cols := []string{"id", ty.InstanceColumn("upstream"), ty.InstanceColumn("downstream"), "by", "created_at", "ended_at"}
		var ends []string
		for _, k := range ty.UpstreamKinds {
			ends = append(ends, ty.EndColumn("upstream", k))
		}
		for _, k := range ty.DownstreamKinds {
			ends = append(ends, ty.EndColumn("downstream", k))
		}
		cols = append(cols, ends...)
		for _, c := range ty.ExtraColumns {
			cols = append(cols, relationship.ExtraColumns[c].Name)
		}
		if ty.QuorumAllowed {
			cols = append(cols, "quorum_group")
		}
		if ty.Name == relationship.TypeConnection {
			// A connection keeps two facts of its kind, for the reads that walk it.
			cols = append(cols, "medium", "reached_through")
		}
		sort.Strings(cols)
		rows, err := f.conn.Query(f.ctx, `select column_name from information_schema.columns
			where table_schema = 'public' and table_name = $1 order by column_name`, ty.Table())
		if err != nil {
			t.Fatal(err)
		}
		var have []string
		for rows.Next() {
			var c string
			if err := rows.Scan(&c); err != nil {
				t.Fatal(err)
			}
			have = append(have, c)
		}
		rows.Close()
		if !slices.Equal(have, cols) {
			t.Errorf("%s columns\n got %v\nwant %v", ty.Table(), have, cols)
		}
		for _, col := range ends {
			end := "upstream"
			for _, k := range ty.DownstreamKinds {
				if col == ty.EndColumn("downstream", k) {
					end = "downstream"
				}
			}
			rule := ty.OnDelete.Upstream
			if end == "downstream" {
				rule = ty.OnDelete.Downstream
			}
			var action string
			if err := f.conn.QueryRow(f.ctx, `select c.confdeltype::text from pg_constraint c
				join pg_attribute a on a.attrelid = c.conrelid and a.attnum = c.conkey[1]
				where c.contype = 'f' and c.conrelid = $1::regclass and a.attname = $2`, "public."+ty.Table(), col).Scan(&action); err != nil {
				t.Fatalf("%s.%s foreign key: %v", ty.Table(), col, err)
			}
			// removed and refused_while_filling both remove the row with its
			// end; the refusal is a check before the delete (phase 4's fills).
			wantAction := "c"
			if rule == relationship.OnDeleteRefused {
				wantAction = "r"
			}
			if action != wantAction {
				t.Errorf("%s.%s deletes with %q, want %q for on_delete %s", ty.Table(), col, action, wantAction, rule)
			}
		}
	}
}

// The committed relationship view is the one the catalog implies: a
// catalog change that moves it fails here until a new migration writes it.
func TestTheRelationshipViewMatchesTheCatalog(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newWriterFixture(t)
	if _, err := f.conn.Exec(f.ctx, `create temp view relationship_implied as `+relationship.ViewSelect(relationship.Catalog())); err != nil {
		t.Fatalf("the implied view does not compile: %v", err)
	}
	var committed, implied string
	if err := f.conn.QueryRow(f.ctx, `select pg_get_viewdef('public.relationship'::regclass, true), pg_get_viewdef('relationship_implied'::regclass, true)`).
		Scan(&committed, &implied); err != nil {
		t.Fatal(err)
	}
	if committed != implied {
		t.Fatalf("the relationship view is not what the catalog implies; write a new migration with relationship.ViewSelect\ncommitted:\n%s\nimplied:\n%s", committed, implied)
	}
}

// A record the UCC platform reports lands on the system its observation
// relationship names (#3632): resolved by the ingest's one read, admitted by
// the fan-out fence, readable on the system, folded by the system's calc
// rule, and stamped as last reported. Before the relationship the same
// write is refused; ending it stops the next one.
func TestARecordLandsOnItsSystemThroughAManagesRelationship(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	r := newSystemFoldRig(t)
	managedBy := r.ids["m4"]
	write := func(ts ...time.Time) error {
		var ws []storage.MetricSampleWrite
		for i, at := range ts {
			ws = append(ws, storage.MetricSampleWrite{OwnerKind: "system", OwnerID: r.ids["sys-1"], Key: "participant-count",
				Value: float64(2 * (i + 1)), Source: "m4/http", TS: at})
		}
		return r.gw.InsertMetricSamples(r.ctx, storage.FanoutWriter(managedBy), ws)
	}
	now := time.Now()
	if err := write(now.Add(-3 * time.Hour)); err == nil {
		t.Fatal("a record with no route landed on the system")
	}
	if _, err := r.conn.Exec(r.ctx, `insert into unmatched_record (upstream_component_id, key_id, value, heard_count, first_heard_at, last_heard_at)
		values ($1, (select id from property_type where name = 'ucc-room-id'), 'R-415A', 3, now(), now())`, managedBy); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.Exec(r.ctx, `update component set label = 'Meeting Platform' where id = $1`, managedBy); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.Exec(r.ctx, `update system set label = 'Boardroom' where id = $1`, r.ids["sys-1"]); err != nil {
		t.Fatal(err)
	}
	rel, err := r.gw.CreateRelationship(r.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "m4",
		DownstreamKind: "system", Downstream: "sys-1", Key: "ucc-room-id", Value: "R-415A", By: relationship.BySeed}, allRelScopes())
	if err != nil {
		t.Fatalf("manage sys-1 on record R-415A: %v", err)
	}
	if rel.UpstreamInstance != "R-415A" || rel.DownstreamName != "sys-1" || rel.UpstreamName != "m4" || rel.By != "seed" ||
		rel.UpstreamLabel != "Meeting Platform" || rel.DownstreamLabel != "Boardroom" {
		t.Fatalf("relationship = %+v", rel)
	}
	if n := count(t, r.conn, `select count(*) from unmatched_record where value = 'R-415A'`); n != 0 {
		t.Fatal("the new relationship left its record unmatched")
	}
	res, err := r.gw.ResolveRecordOwners(r.ctx, map[string][]storage.IdentityKey{managedBy: {{Key: "ucc-room-id", Value: "R-415A"}}})
	if err != nil {
		t.Fatal(err)
	}
	if o := res[managedBy].Owners[storage.IdentityKey{Key: "ucc-room-id", Value: "R-415A"}]; o.Kind != "system" || o.ID != r.ids["sys-1"] || o.RelationshipID != rel.ID {
		t.Fatalf("resolved owner = %+v, want sys-1 through %s", o, rel.ID)
	}
	l, err := r.gw.ListSystemRelationships(r.ctx, "sys-1", allRelScopes())
	if err != nil || len(l.Relationships) != 1 || l.Relationships[0].LastReportedAt == nil {
		t.Fatalf("sys-1's relationships after a batch named the record: %+v, %v; want it stamped as last reported", l, err)
	}
	if err := write(now.Add(-3*time.Hour), now.Add(-2*time.Hour), now.Add(-time.Hour)); err != nil {
		t.Fatalf("a record routed through its relationship: %v", err)
	}
	var landed int
	if err := r.conn.QueryRow(r.ctx, `select count(*) from `+storagetest.MetricRows+` metric
		where system_id = $1 and provenance = 'observed' and source = 'm4/http' and upstream_component_id = $2`, r.ids["sys-1"], managedBy).Scan(&landed); err != nil {
		t.Fatal(err)
	}
	if landed != 3 {
		t.Fatalf("the routed record landed %d rows on sys-1, want its three, with the observer in source", landed)
	}
	if _, err := r.createAt(storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "sys-people", OwnerKind: rules.OwnerSystem,
		Inputs: []rules.CalcInput{{Alias: "p", Key: "participant-count", WindowExpr: "last_6h", Fold: "avg"}},
		Reduce: rules.CalcReduce{Expr: "p"}, OutputKey: "availability"}, storage.CalcRulePoint{System: "sys-1"}); err != nil {
		t.Fatal(err)
	}
	r.drain()
	if v, ok, missing, _, _ := r.systemFoldState("sys-people", "sys-1"); !ok || v != 4 {
		t.Fatalf("the system's fold of the observed record %v (ok %v, missing %s), want avg(2, 4, 6) = 4", v, ok, missing)
	}

	if err := r.gw.EndRelationship(r.ctx, "", rel.ID, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if err := write(now); err == nil {
		t.Fatal("a record landed through an ended relationship")
	}
}

// One record has one subject: a second relationship for it is refused while
// the first is live, and ending the first frees the record for another.
func TestARecordHasOneSubject(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newRelFixture(t)
	rel, err := f.gw.CreateRelationship(f.ctx, f.actor, manageRoom("zr-b", "room-b"), allRelScopes())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateRelationship(f.ctx, f.actor, manageRoom("zr-b", "room-a"), allRelScopes()); !errors.Is(err, storage.ErrRelationshipRecordTaken) {
		t.Fatalf("a second subject for one record = %v, want ErrRelationshipRecordTaken", err)
	}
	if err := f.gw.EndRelationship(f.ctx, f.actor, rel.ID, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateRelationship(f.ctx, f.actor, manageRoom("zr-b", "room-a"), allRelScopes()); err != nil {
		t.Fatalf("a new subject once the first relationship ended: %v", err)
	}
}

// A record is its key and its value together (#3632): one service may report
// the same value under two keys, and each is its own record. Two records with
// one value may land on one system, or on two, and neither is a raw unique
// violation; one record still has one subject.
func TestARecordIsItsKeyAndValueTogether(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newRelFixture(t)
	as := func(key, value, system string) storage.RelationshipSpec {
		s := manageRoom(value, system)
		s.Key = key
		return s
	}
	if _, err := f.gw.CreateRelationship(f.ctx, f.actor, as("ucc-room-id", "r-1", "room-a"), allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateRelationship(f.ctx, f.actor, as("sched-room-id", "r-1", "room-a"), allRelScopes()); err != nil {
		t.Fatalf("the same value under a second key, onto the same system: %v", err)
	}
	if _, err := f.gw.CreateRelationship(f.ctx, f.actor, as("ucc-room-id", "r-2", "room-a"), allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateRelationship(f.ctx, f.actor, as("sched-room-id", "r-2", "room-b"), allRelScopes()); err != nil {
		t.Fatalf("the same value under a second key, onto another system: %v", err)
	}
	if _, err := f.gw.CreateRelationship(f.ctx, f.actor, as("sched-room-id", "r-2", "room-a"), allRelScopes()); !errors.Is(err, storage.ErrRelationshipRecordTaken) {
		t.Fatalf("a second subject for the record sched-room-id=r-2 = %v, want ErrRelationshipRecordTaken", err)
	}
	for _, c := range []struct{ key, value, system string }{
		{"ucc-room-id", "r-1", "room-a"}, {"sched-room-id", "r-1", "room-a"}, {"ucc-room-id", "r-2", "room-a"}, {"sched-room-id", "r-2", "room-b"},
	} {
		owner, ok := resolveOwner(t, f, c.key, c.value)
		if !ok || owner != f.rooms[c.system] {
			t.Errorf("%s=%s routes to %q, want %s", c.key, c.value, owner, c.system)
		}
	}
}

// resolveOwner is the system a record of the fixture's service routes to.
func resolveOwner(t *testing.T, f relFixture, key, value string) (string, bool) {
	t.Helper()
	var owner string
	err := f.conn.QueryRow(f.ctx, `select downstream_system_id::text from manages_relationship r
		join property_type pt on pt.id = r.key_id
		where r.upstream_component_id = $1 and pt.name = $2 and r.value = $3 and r.ended_at is null`, f.managedBy, key, value).Scan(&owner)
	return owner, err == nil
}

// A manages relationship is refused, and leaves no row, when it points
// back at its own service, or names a type the catalog does not hold, an
// instance that is not the record, a key no property type registers, or a
// value the table would not hold.
func TestAManagesRelationshipIsRefusedWithItsReason(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newRelFixture(t)
	for name, c := range map[string]struct {
		mut  func(*storage.RelationshipSpec)
		want error
	}{
		"its own service": {func(s *storage.RelationshipSpec) {
			s.DownstreamKind, s.Downstream = "component", f.managedBy
		}, storage.ErrRelationshipItself},
		"a location downstream":      {func(s *storage.RelationshipSpec) { s.DownstreamKind = "location" }, storage.ErrRelationshipEndKind},
		"an empty value":             {func(s *storage.RelationshipSpec) { s.Value = "" }, storage.ErrRelationshipRecord},
		"a value too long":           {func(s *storage.RelationshipSpec) { s.Value = strings.Repeat("x", 257) }, storage.ErrRecordValue},
		"an unknown type":            {func(s *storage.RelationshipSpec) { s.Type = "power" }, storage.ErrRelationshipTypeUnknown},
		"a system upstream":          {func(s *storage.RelationshipSpec) { s.UpstreamKind = "system" }, storage.ErrRelationshipEndKind},
		"an instance not the record": {func(s *storage.RelationshipSpec) { s.UpstreamInstance = "other" }, storage.ErrRelationshipInstance},
		"an unregistered key":        {func(s *storage.RelationshipSpec) { s.Key = "no-such-key" }, storage.ErrRecordKeyUnregistered},
	} {
		s := manageRoom("zr-a", "room-a")
		c.mut(&s)
		if _, err := f.gw.CreateRelationship(f.ctx, f.actor, s, allRelScopes()); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", name, err, c.want)
		}
	}
	if n := f.count(t, `select count(*) from manages_relationship`); n != 0 {
		t.Fatalf("a refused create left %d rows", n)
	}
}

// A service may manage a component as well as a system (#3633): the
// relationship names both ends, its record routes to the component, and it
// lists at both ends. Who can read only one end sees it counted, never named.
func TestAManagesRelationshipMayEndOnAComponent(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newRelFixture(t)
	spec := manageRoom("D-1", "disp-1")
	spec.DownstreamKind = "component"
	rel, err := f.gw.CreateRelationship(f.ctx, f.actor, spec, allRelScopes())
	if err != nil {
		t.Fatalf("observing a component: %v", err)
	}
	if rel.DownstreamKind != "component" || rel.DownstreamName != "disp-1" || rel.UpstreamName != "ucc-cloud" || rel.By != "hand" {
		t.Fatalf("relationship = %+v, want disp-1 managed by ucc-cloud", rel)
	}
	if n := f.count(t, `select count(*) from audit_log where resource = 'relationship' and resource_id = $1 and verb = 'create'
		and new->>'downstream' = 'disp-1' and new->>'downstream_kind' = 'component' and actor_username = 'root'`, rel.ID); n != 1 {
		t.Errorf("%d audit rows name root and disp-1, want one", n)
	}
	key := storage.IdentityKey{Key: "ucc-room-id", Value: "D-1"}
	res, err := f.gw.ResolveRecordOwners(f.ctx, map[string][]storage.IdentityKey{f.managedBy: {key}})
	if err != nil {
		t.Fatal(err)
	}
	if o := res[f.managedBy].Owners[key]; o.Kind != "component" || o.ID != rel.DownstreamID || o.RelationshipID != rel.ID {
		t.Fatalf("the record resolves to %+v, want the component disp-1", o)
	}
	for _, name := range []string{"ucc-cloud", "disp-1"} {
		l, err := f.gw.ListComponentRelationships(f.ctx, name, "", allRelScopes())
		if err != nil || len(l.Relationships) != 1 || l.Relationships[0].ID != rel.ID {
			t.Errorf("%s's relationships = %+v, %v; want the one", name, l, err)
		}
	}
	for name, id := range map[string]string{"ucc-cloud": f.managedBy, "disp-1": rel.DownstreamID} {
		one := storage.RelationshipScopes{ComponentRead: scope.Set{IDs: []string{id}}}
		l, err := f.gw.ListComponentRelationships(f.ctx, name, "", one)
		if err != nil || len(l.Relationships) != 1 {
			t.Fatalf("%s's list to a reader of it alone = %+v, %v; want the one, its other end closed", name, l, err)
		}
		r := l.Relationships[0]
		closed := map[string]string{"ucc-cloud": r.DownstreamID, "disp-1": r.UpstreamID}[name]
		if closed != "" || r.UpstreamHidden == r.DownstreamHidden {
			t.Errorf("%s's list to a reader of it alone = %+v, want the other end with no id", name, r)
		}
		other := map[string]string{"ucc-cloud": "disp-1", "disp-1": "ucc-cloud"}[name]
		if _, err := f.gw.ListComponentRelationships(f.ctx, other, "", one); !errors.Is(err, storage.ErrComponentNotFound) {
			t.Errorf("%s to a reader of %s alone = %v, want not found", other, name, err)
		}
	}
	// Deleting the component takes the relationship, and its history keeps both names.
	if _, err := f.conn.Exec(f.ctx, `delete from endpoint where component = $1`, rel.DownstreamID); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.DeleteComponent(f.ctx, f.actor, "disp-1", scope.Set{All: true}, scope.Set{All: true}, storage.Edits{Components: scope.Set{All: true}, Systems: scope.Set{All: true}}); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, `select count(*) from relationship_history where relationship_id = $1 and change = 'deleted'
		and upstream_name = 'ucc-cloud' and downstream_name = 'disp-1' and downstream_kind = 'component'`, rel.ID); n != 1 {
		t.Errorf("%d deleted history rows name both ends, want one", n)
	}
}

// A viewer who can read the system but not the component managing it sees the
// relationship on the system's list and the fleet list, with the component's
// name and no id (ADR-4472). A row with neither end readable is left out.
func TestAHiddenOtherEndOfASystemsRelationshipIsOnlyItsName(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newRelFixture(t)
	for v, s := range map[string]string{"zr-a": "room-a", "zr-b": "room-b"} {
		if _, err := f.gw.CreateRelationship(f.ctx, f.actor, manageRoom(v, s), allRelScopes()); err != nil {
			t.Fatal(err)
		}
	}
	full, err := f.gw.ListSystemRelationships(f.ctx, "room-a", allRelScopes())
	if err != nil || len(full.Relationships) != 1 {
		t.Fatalf("a full reader's room-a list: %+v, %v", full, err)
	}
	viewer := storage.RelationshipScopes{SystemRead: scope.Set{All: true}}
	l, err := f.gw.ListSystemRelationships(f.ctx, "room-a", viewer)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Relationships) != 1 || l.Relationships[0].UpstreamID != "" || !l.Relationships[0].UpstreamHidden || l.Relationships[0].UpstreamName != "ucc-cloud" {
		t.Fatalf("a viewer who cannot read ucc-cloud sees %+v, want it by name and no id", l)
	}
	fleet, err := f.gw.ListRelationships(f.ctx, storage.RelationshipFilter{}, viewer)
	if err != nil || len(fleet.Relationships) != 2 {
		t.Fatalf("the fleet list to that viewer: %+v, %v; want both rooms' rows", fleet, err)
	}
	roomA := storage.RelationshipScopes{SystemRead: scope.Set{IDs: []string{f.rooms["room-a"]}}, ComponentRead: scope.Set{All: true}}
	fleet, err = f.gw.ListRelationships(f.ctx, storage.RelationshipFilter{}, roomA)
	if err != nil || len(fleet.Relationships) != 2 {
		t.Fatalf("the fleet list to a room-a reader: %+v, %v; want both, their component being readable", fleet, err)
	}
	for _, r := range fleet.Relationships {
		if (r.DownstreamName == "room-b") != (r.DownstreamID == "") {
			t.Errorf("the fleet list says %+v, want room-b alone closed", r)
		}
	}
	if _, err := f.gw.ListSystemRelationships(f.ctx, "room-b", roomA); !errors.Is(err, storage.ErrSystemNotFound) {
		t.Fatalf("room-b's list to a room-a reader = %v, want not found", err)
	}
	filtered, err := f.gw.ListRelationships(f.ctx, storage.RelationshipFilter{Type: "manages", DownstreamKind: "system", Downstream: "room-b"}, allRelScopes())
	if err != nil || len(filtered.Relationships) != 1 || filtered.Relationships[0].Value != "zr-b" {
		t.Fatalf("filtered by downstream room-b: %+v, %v", filtered, err)
	}
}

// Ending a relationship keeps it in relationship history; purging an ended
// one removes it and every history row of it, leaving an audit row naming
// who purged it. Creating and ending by hand each write one audit row
// naming the person and the relationship; a seed writes none (#3632).
func TestARelationshipEndsIntoHistoryAndPurgesWithIt(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newRelFixture(t)
	audits := func(id string) []string {
		t.Helper()
		rows, err := f.conn.Query(f.ctx, `select verb || ':' || coalesce(actor_username, '') || ':' || coalesce(coalesce(new, old)->>'relationship_type', '')
			from audit_log where resource = 'relationship' and resource_id = $1 order by id`, id)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		return out
	}
	seeded, err := f.gw.CreateRelationship(f.ctx, "", storage.RelationshipSpec{Type: "manages", Upstream: "ucc-cloud",
		DownstreamKind: "system", Downstream: "room-b", Key: "ucc-room-id", Value: "zr-b", By: relationship.BySeed}, allRelScopes())
	if err != nil {
		t.Fatal(err)
	}
	if got := audits(seeded.ID); len(got) != 0 {
		t.Fatalf("a seeded relationship wrote audit rows %v, want none", got)
	}
	rel, err := f.gw.CreateRelationship(f.ctx, f.actor, manageRoom("zr-a", "room-a"), allRelScopes())
	if err != nil {
		t.Fatal(err)
	}
	if got := audits(rel.ID); !slices.Equal(got, []string{"create:root:manages"}) {
		t.Fatalf("audit after a hand create = %v, want one create naming root and the manages", got)
	}
	if err := f.gw.PurgeRelationship(f.ctx, f.actor, rel.ID, allRelScopes()); !errors.Is(err, storage.ErrRelationshipNotEnded) {
		t.Fatalf("purging a live relationship = %v, want ErrRelationshipNotEnded", err)
	}
	if err := f.gw.EndRelationship(f.ctx, f.actor, rel.ID, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.EndRelationship(f.ctx, f.actor, rel.ID, allRelScopes()); !errors.Is(err, storage.ErrRelationshipEnded) {
		t.Fatalf("ending it twice = %v, want ErrRelationshipEnded", err)
	}
	history := func(id string) []string {
		t.Helper()
		rows, err := f.conn.Query(f.ctx, `select change || ':' || upstream_name || ':' || downstream_name from relationship_history
			where relationship_id = $1 order by id`, id)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		return out
	}
	if got := history(rel.ID); !slices.Equal(got, []string{"created:ucc-cloud:room-a", "ended:ucc-cloud:room-a"}) {
		t.Fatalf("history after the end = %v", got)
	}
	if n := f.count(t, `select count(*) from manages_relationship where id = $1 and ended_at is not null`, rel.ID); n != 1 {
		t.Fatal("the ended relationship's row is gone")
	}
	if l, _ := f.gw.ListSystemRelationships(f.ctx, "room-a", allRelScopes()); len(l.Relationships) != 0 {
		t.Fatalf("an ended relationship still lists: %+v", l)
	}
	if err := f.gw.PurgeRelationship(f.ctx, f.actor, rel.ID, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if got := history(rel.ID); len(got) != 0 {
		t.Fatalf("history after the purge = %v, want none", got)
	}
	if got := audits(rel.ID); !slices.Equal(got, []string{"create:root:manages", "end:root:manages", "purge:root:manages"}) {
		t.Fatalf("audit after create, end and purge = %v", got)
	}

	// A cascade is history too: deleting the system removes the seeded
	// relationship, and its history keeps both names.
	if err := f.gw.DeleteSystem(f.ctx, f.actor, "room-b", scope.Set{All: true}, scope.Set{All: true}); err != nil {
		t.Fatalf("delete room-b: %v", err)
	}
	if got := history(seeded.ID); !slices.Equal(got, []string{"created:ucc-cloud:room-b", "deleted:ucc-cloud:room-b"}) {
		t.Fatalf("history of a relationship its system's delete removed = %v", got)
	}
}

// A relationship list puts the caller's read scope in its SQL (#3632): the
// statement returns only rows with an end the caller can read (ADR-4472), so a
// narrowly scoped reader never loads another place's relationships.
func TestRelationshipListsReadOnlyTheCallersScope(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newRelFixture(t)
	for _, room := range []string{"room-a", "room-b"} {
		if _, err := f.gw.CreateRelationship(f.ctx, f.actor, manageRoom("zr-"+room, room), allRelScopes()); err != nil {
			t.Fatal(err)
		}
	}
	all, none := scope.Set{All: true}, scope.Set{}
	roomA := scope.Set{IDs: []string{f.rooms["room-a"]}}
	run := func(sql string, args []any) (n int) {
		rows, err := f.conn.Query(f.ctx, sql, args...)
		if err != nil {
			t.Fatalf("%v\n%s", err, sql)
		}
		defer rows.Close()
		for rows.Next() {
			n++
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for name, c := range map[string]struct {
		sc                 storage.RelationshipScopes
		fleetRows, sysRows int
	}{
		// The unnarrowed fleet list leaves the outpost's membership in the
		// platform system out (#3636).
		"every place":               {storage.RelationshipScopes{ComponentRead: all, SystemRead: all}, 2, 1},
		"one room and its service":  {storage.RelationshipScopes{ComponentRead: all, SystemRead: roomA}, 2, 1},
		"one room, not the service": {storage.RelationshipScopes{ComponentRead: none, SystemRead: roomA}, 1, 1},
		"nowhere":                   {storage.RelationshipScopes{ComponentRead: none, SystemRead: none}, 0, 0},
	} {
		rows, args := storage.ExportRelationshipsSQL("", "", c.sc)
		if got := run(rows, args); got != c.fleetRows {
			t.Errorf("%s: the fleet statement returns %d rows, want %d", name, got, c.fleetRows)
		}
		rows, args = storage.ExportSystemRelationshipsSQL(f.rooms["room-a"], c.sc)
		if got := run(rows, args); got != c.sysRows {
			t.Errorf("%s: room-a's statement returns %d rows, want %d", name, got, c.sysRows)
		}
		list, err := f.gw.ListRelationships(f.ctx, storage.RelationshipFilter{}, c.sc)
		if err != nil {
			t.Fatal(err)
		}
		if len(list.Relationships) != c.fleetRows {
			t.Errorf("%s: the fleet list names %d, want %d", name, len(list.Relationships), c.fleetRows)
		}
	}
}

// A system's relationships, and the fleet list narrowed to one downstream
// system, search the type table's own downstream index rather than scanning
// every row ended or live (#3632). The accesspath instrument asks whether the
// index is reachable at all, not whether the planner prefers it.
func TestRelationshipListsSearchTheDownstreamIndex(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newRelFixture(t)
	for _, sc := range []storage.RelationshipScopes{
		allRelScopes(),
		{ComponentRead: scope.Set{IDs: []string{f.managedBy}}, SystemRead: scope.Set{IDs: []string{f.rooms["room-a"]}}},
	} {
		sysRows, sysArgs := storage.ExportSystemRelationshipsSQL(f.rooms["room-a"], sc)
		fleetRows, fleetArgs := storage.ExportRelationshipsSQL("system", f.rooms["room-a"], sc)
		for name, q := range map[string]struct {
			sql  string
			args []any
		}{
			"a system's rows": {sysRows, sysArgs}, "the fleet's rows by downstream": {fleetRows, fleetArgs},
		} {
			plan, err := accesspath.Explain(f.ctx, f.conn, q.sql, q.args...)
			if err != nil {
				t.Fatalf("explain %s: %v", name, err)
			}
			if ok, why := plan.MustReach("manages_relationship", "manages_relationship_downstream_system_idx"); !ok {
				t.Errorf("%s: %s", name, why)
			}
		}
		// A component is either end, so its list searches both ends' indexes.
		compRows, compArgs := storage.ExportComponentRelationshipsSQL(f.managedBy, sc)
		for name, sql := range map[string]string{"a component's rows": compRows} {
			plan, err := accesspath.Explain(f.ctx, f.conn, sql, compArgs...)
			if err != nil {
				t.Fatalf("explain %s: %v", name, err)
			}
			got := map[string]bool{}
			for _, s := range plan.Scans("manages_relationship") {
				if s.Cond == "" {
					t.Errorf("%s walks rather than searches: %s", name, s)
				}
				got[s.Index] = true
			}
			if !got["manages_relationship_live_record_key"] || !got["manages_relationship_downstream_component_idx"] {
				t.Errorf("%s searches %v, want each end's index", name, got)
			}
		}
	}
}

// A property type that names relationships' records is not deleted from under
// them: the delete is refused with a count, live and ended alike, since an
// ended one's history names the key too, and goes through once they are
// purged.
func TestARecordKeyInUseIsNotDeleted(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newRelFixture(t)
	if _, err := f.gw.CreatePropertyType(f.ctx, "", storage.PropertyTypeSpec{Name: "amp-channel", DataType: "string", Label: "Amp channel"}); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, v := range []string{"1", "2"} {
		spec := manageRoom(v, "room-a")
		spec.Key = "amp-channel"
		r, err := f.gw.CreateRelationship(f.ctx, f.actor, spec, allRelScopes())
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, r.ID)
	}
	refused := func(when string, want int) {
		t.Helper()
		var inUse *storage.RecordKeyInUseError
		if err := f.gw.DeletePropertyType(f.ctx, "", "amp-channel"); !errors.As(err, &inUse) || inUse.Key != "amp-channel" || inUse.Relationships != want {
			t.Fatalf("delete the key %s = %v, want RecordKeyInUseError counting %d", when, err, want)
		}
	}
	refused("of two live relationships", 2)
	for i, id := range ids {
		if err := f.gw.EndRelationship(f.ctx, f.actor, id, allRelScopes()); err != nil {
			t.Fatal(err)
		}
		refused("once some have ended", 2-i)
		if err := f.gw.PurgeRelationship(f.ctx, f.actor, id, allRelScopes()); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.gw.DeletePropertyType(f.ctx, "", "amp-channel"); err != nil {
		t.Fatalf("delete a key no relationship uses: %v", err)
	}
}

// Deleting a component removes every relationship it is the upstream of, ended
// ones too, by a foreign key that looks them up by that column alone. The live
// record index leaves ended rows out, so the lookup has a full index of its
// own (the unindexed-fk-child-under-bulk-delete entry).
func TestDeletingAServiceFindsItsRelationshipsThroughAnIndex(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newRelFixture(t)
	// The cascade finds its rows as this select does.
	plan, err := accesspath.Explain(f.ctx, f.conn, `select id from manages_relationship where upstream_component_id = $1`, f.managedBy)
	if err != nil {
		t.Fatal(err)
	}
	if ok, why := plan.MustReach("manages_relationship", "manages_relationship_upstream_record_idx"); !ok {
		t.Errorf("the foreign key's cascade cannot reach an index: %s", why)
	}
}

// A record has one subject however its key is named (#3633). A release can ship
// a key an operator already registered: the operator's stays the one the name
// reaches. The shipped one is refused by its uuid, since it would be a second
// live relationship on a record that has one, and a relationship already on it
// places nothing.
func TestARecordHasOneSubjectWhenItsKeyIsShadowed(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newRelFixture(t)
	const name = "desk-pod-id"
	var mine, shipped string
	if err := f.conn.QueryRow(f.ctx, `insert into property_type (namespace, name, data_type) values ('local', $1, 'string') returning id::text`, name).Scan(&mine); err != nil {
		t.Fatal(err)
	}
	spec := func(key, value, room string) storage.RelationshipSpec {
		s := manageRoom(value, room)
		s.Key = key
		return s
	}
	if _, err := f.gw.CreateRelationship(f.ctx, f.actor, spec(name, "pod-a", "room-a"), allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if err := f.conn.QueryRow(f.ctx, `insert into property_type (namespace, name, data_type, official) values ('builtin', $1, 'string', true) returning id::text`, name).Scan(&shipped); err != nil {
		t.Fatal(err)
	}
	for what, c := range map[string]struct {
		key, value string
		want       error
	}{
		"the same record by name":              {name, "pod-a", storage.ErrRelationshipRecordTaken},
		"the same record by the key's uuid":    {mine, "pod-a", storage.ErrRelationshipRecordTaken},
		"the same record by the shadowed uuid": {shipped, "pod-a", storage.ErrRecordKeyNotInEffect},
		"another record by the shadowed uuid":  {shipped, "pod-b", storage.ErrRecordKeyNotInEffect},
		"a uuid that is no property type's":    {"019b0000-0000-7000-8000-000000000000", "pod-b", storage.ErrRecordKeyUnregistered},
		"a new record by the key's own uuid":   {mine, "pod-c", nil},
	} {
		if _, err := f.gw.CreateRelationship(f.ctx, f.actor, spec(c.key, c.value, "room-b"), allRelScopes()); !errors.Is(err, c.want) {
			t.Errorf("%s = %v, want %v", what, err, c.want)
		}
	}
	// A binding made on the shipped key before this slice moves as it was.
	var up, down string
	if err := f.conn.QueryRow(f.ctx, `select upstream_component_id::text, downstream_system_id::text from manages_relationship where key_id = $1 and value = 'pod-c'`, mine).Scan(&up, &down); err != nil {
		t.Fatal(err)
	}
	mustExec(t, f.conn, `insert into manages_relationship (upstream_component_id, upstream_instance, downstream_system_id, key_id, value, by)
		values ($1, 'pod-a', $2, $3, 'pod-a', 'hand')`, up, down, shipped)
	k := storage.IdentityKey{Key: name, Value: "pod-a"}
	for range 3 {
		res, err := f.gw.ResolveRecordOwners(f.ctx, map[string][]storage.IdentityKey{f.managedBy: {k}})
		if err != nil || res[f.managedBy] == nil || res[f.managedBy].Owners[k].ID != f.rooms["room-a"] {
			t.Fatalf("the record resolves to %+v (%v), want room-a alone", res, err)
		}
	}
}
