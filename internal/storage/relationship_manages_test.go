package storage_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Manages relationships between components, and schedules relationships
// (#3633, Epic #3624): one component manages another on a record it lists,
// and a booking service schedules a system on a record it reports.

func manage(upstream, value, downstream string) storage.RelationshipSpec {
	return storage.RelationshipSpec{Type: "manages", Upstream: upstream, DownstreamKind: "component", Downstream: downstream,
		Key: "ucc-room-id", Value: value}
}

func schedulesRel(upstream, value, system string) storage.RelationshipSpec {
	return storage.RelationshipSpec{Type: "schedules", Upstream: upstream, DownstreamKind: "system", Downstream: system,
		Key: "ucc-room-id", Value: value}
}

// managedFixture adds components to the relationship fixture by name.
func managedFixture(t *testing.T, names ...string) relFixture {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newRelFixture(t)
	all := scope.Set{All: true}
	for _, n := range names {
		c, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: n}, all, all, all, all, all)
		if err != nil {
			t.Fatal(err)
		}
		f.rooms[n] = c.ID
	}
	return f
}

func (f relFixture) relHistory(t *testing.T, id string) []string {
	t.Helper()
	rows, err := f.conn.Query(f.ctx, `select relationship_type || ':' || change || ':' || upstream_name || ':' || downstream_name from relationship_history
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

// A manages relationship to a component is made on a record, lists beside the
// others, and each record of an upstream has one live subject, whatever type
// places it: one record is one row.
func TestAManagesRelationshipToAComponentIsOnARecord(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "codec-a", "codec-b", "processor")
	rec, err := f.gw.CreateRelationship(f.ctx, f.actor, manage("ucc-cloud", "D-1", "codec-a"), allRelScopes())
	if err != nil {
		t.Fatal(err)
	}
	if rec.Type != "manages" || rec.UpstreamName != "ucc-cloud" || rec.UpstreamInstance != "D-1" || rec.Key != "ucc-room-id" || rec.Value != "D-1" ||
		rec.DownstreamKind != "component" || rec.DownstreamName != "codec-a" || rec.By != "hand" {
		t.Fatalf("on a record = %+v", rec)
	}
	if _, err := f.gw.CreateRelationship(f.ctx, f.actor, manage("processor", "bus-7", "codec-b"), allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateRelationship(f.ctx, f.actor, manage("ucc-cloud", "D-1", "codec-b"), allRelScopes()); !errors.Is(err, storage.ErrRelationshipRecordTaken) {
		t.Errorf("a second subject for one record = %v, want ErrRelationshipRecordTaken", err)
	}
	if _, err := f.gw.CreateRelationship(f.ctx, f.actor, manageRoom("D-1", "room-a"), allRelScopes()); !errors.Is(err, storage.ErrRelationshipRecordTaken) {
		t.Errorf("the same record to a system = %v, want ErrRelationshipRecordTaken", err)
	}
	if _, err := f.gw.CreateRelationship(f.ctx, f.actor, schedulesRel("ucc-cloud", "D-1", "room-a"), allRelScopes()); !errors.Is(err, storage.ErrRelationshipRecordTaken) {
		t.Errorf("the same record scheduled = %v, want ErrRelationshipRecordTaken", err)
	}
	if _, err := f.gw.CreateRelationship(f.ctx, f.actor, manageRoom("R-1", "room-a"), allRelScopes()); err != nil {
		t.Fatal(err)
	}
	list, err := f.gw.ListRelationships(f.ctx, storage.RelationshipFilter{}, allRelScopes())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range list.Relationships {
		got = append(got, r.Type+":"+r.UpstreamName+":"+r.UpstreamInstance+":"+r.DownstreamName)
	}
	// The outpost's membership in the platform system is a relationship too
	// (#3636), listed only when the list names an end.
	if !slices.Equal(got, []string{"manages:ucc-cloud:D-1:codec-a", "manages:processor:bus-7:codec-b", "manages:ucc-cloud:R-1:room-a"}) {
		t.Errorf("the fleet list = %v", got)
	}
	for name, c := range map[string]struct {
		f    storage.RelationshipFilter
		want int
	}{
		"of one type":        {storage.RelationshipFilter{Type: "manages"}, 3},
		"on one component":   {storage.RelationshipFilter{DownstreamKind: "component", Downstream: "codec-a"}, 1},
		"from one upstream":  {storage.RelationshipFilter{UpstreamKind: "component", Upstream: "ucc-cloud"}, 2},
		"a system managed":   {storage.RelationshipFilter{Type: "manages", DownstreamKind: "system", Downstream: "room-a"}, 1},
		"a system scheduled": {storage.RelationshipFilter{Type: "schedules", DownstreamKind: "system", Downstream: "room-a"}, 0},
	} {
		for who, sc := range map[string]storage.RelationshipScopes{"everyone": allRelScopes(),
			"a narrow reader": {ComponentRead: scope.Set{IDs: []string{f.managedBy, f.rooms["codec-a"], f.rooms["codec-b"], f.rooms["processor"]}}, SystemRead: scope.Set{IDs: []string{f.rooms["room-a"]}}}} {
			l, err := f.gw.ListRelationships(f.ctx, c.f, sc)
			if err != nil || len(l.Relationships) != c.want {
				t.Errorf("the list %s to %s = %+v, %v; want %d", name, who, l, err, c.want)
			}
		}
	}
}

// A managing component's list shows every link of it, and an end its reader
// cannot open has no id (ADR-4472).
func TestAManagingComponentsListNamesWhatItsReaderCannotOpen(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "codec-a", "codec-b")
	for _, spec := range []storage.RelationshipSpec{manage("ucc-cloud", "D-1", "codec-a"), manage("ucc-cloud", "D-2", "codec-b"), manageRoom("R-1", "room-a")} {
		if _, err := f.gw.CreateRelationship(f.ctx, f.actor, spec, allRelScopes()); err != nil {
			t.Fatal(err)
		}
	}
	reader := storage.RelationshipScopes{ComponentRead: scope.Set{IDs: []string{f.managedBy, f.rooms["codec-a"]}}}
	l, err := f.gw.ListComponentRelationships(f.ctx, "ucc-cloud", "", reader)
	if err != nil {
		t.Fatal(err)
	}
	var got, open []string
	for _, r := range l.Relationships {
		got = append(got, r.DownstreamName)
		if r.DownstreamID != "" {
			open = append(open, r.DownstreamName)
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"codec-a", "codec-b", "room-a"}) || !slices.Equal(open, []string{"codec-a"}) {
		t.Errorf("the platform's list to a reader of codec-a names %v and opens %v", got, open)
	}
	l, err = f.gw.ListRelationships(f.ctx, storage.RelationshipFilter{Type: "manages"}, storage.RelationshipScopes{ComponentRead: scope.Set{IDs: []string{f.rooms["codec-a"]}}})
	if err != nil || len(l.Relationships) != 1 || l.Relationships[0].UpstreamID != "" || l.Relationships[0].UpstreamName != "ucc-cloud" {
		t.Errorf("the list to a reader of codec-a alone = %+v, %v; want its managing component by name", l, err)
	}
}

// What a manages relationship refuses, each with its own reason: no record, an
// instance off the record, a component managing itself, and a loop of
// managing components, however long. Ending one link opens the loop again.
func TestAManagesRelationshipRefusesLoops(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "a", "b", "c")
	for name, c := range map[string]struct {
		spec storage.RelationshipSpec
		want error
	}{
		"no record":              {storage.RelationshipSpec{Type: "manages", Upstream: "a", DownstreamKind: "component", Downstream: "b"}, storage.ErrRelationshipRecord},
		"a value with no key":    {storage.RelationshipSpec{Type: "manages", Upstream: "a", Value: "D-1", DownstreamKind: "component", Downstream: "b"}, storage.ErrRelationshipRecord},
		"an unregistered key":    {storage.RelationshipSpec{Type: "manages", Upstream: "a", Key: "no-such", Value: "D-1", DownstreamKind: "component", Downstream: "b"}, storage.ErrRecordKeyUnregistered},
		"itself":                 {manage("a", "D-1", "a"), storage.ErrRelationshipItself},
		"an instance off record": {storage.RelationshipSpec{Type: "manages", Upstream: "a", Key: "ucc-room-id", Value: "D-1", UpstreamInstance: "D-2", DownstreamKind: "component", Downstream: "b"}, storage.ErrRelationshipInstance},
		"a component scheduled":  {storage.RelationshipSpec{Type: "schedules", Upstream: "a", Key: "ucc-room-id", Value: "D-1", DownstreamKind: "component", Downstream: "b"}, storage.ErrRelationshipEndKind},
	} {
		if _, err := f.gw.CreateRelationship(f.ctx, f.actor, c.spec, allRelScopes()); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", name, err, c.want)
		}
	}
	if n := f.count(t, `select count(*) from manages_relationship`); n != 0 {
		t.Fatalf("a refused create left %d rows", n)
	}
	if _, err := f.gw.CreateRelationship(f.ctx, f.actor, manage("a", "1", "b"), allRelScopes()); err != nil {
		t.Fatal(err)
	}
	bc, err := f.gw.CreateRelationship(f.ctx, f.actor, manage("b", "1", "c"), allRelScopes())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateRelationship(f.ctx, f.actor, manage("c", "1", "a"), allRelScopes()); !errors.Is(err, storage.ErrRelationshipCycle) {
		t.Fatalf("a manages b manages c manages a = %v, want ErrRelationshipCycle", err)
	}
	if err := f.gw.EndRelationship(f.ctx, f.actor, bc.ID, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateRelationship(f.ctx, f.actor, manage("c", "1", "a"), allRelScopes()); err != nil {
		t.Fatalf("the loop's middle link has ended: %v", err)
	}
}

// A schedules relationship is made, read, ended and purged as a manages one
// is, from a booking service to a system on one record, and keeps its own
// history. It keeps no presence: it reads unknown while it is live.
func TestASchedulesRelationshipPlacesARecordOnARoom(t *testing.T) {
	t.Parallel()
	f := managedFixture(t)
	r, err := f.gw.CreateRelationship(f.ctx, f.actor, schedulesRel("ucc-cloud", "CAL-415A", "room-a"), allRelScopes())
	if err != nil {
		t.Fatal(err)
	}
	if r.Type != "schedules" || r.UpstreamName != "ucc-cloud" || r.UpstreamInstance != "CAL-415A" || r.DownstreamKind != "system" ||
		r.DownstreamName != "room-a" || r.Presence != "unknown" || r.LastReportedAt != nil {
		t.Fatalf("scheduled = %+v", r)
	}
	l, err := f.gw.ListSystemRelationships(f.ctx, "room-a", allRelScopes())
	if err != nil || len(l.Relationships) != 1 || l.Relationships[0].ID != r.ID {
		t.Fatalf("room-a's list = %+v, %v", l, err)
	}
	if err := f.gw.EndRelationship(f.ctx, f.actor, r.ID, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if got := f.relHistory(t, r.ID); !slices.Equal(got, []string{"schedules:created:ucc-cloud:room-a", "schedules:ended:ucc-cloud:room-a"}) {
		t.Errorf("history = %v", got)
	}
	if err := f.gw.PurgeRelationship(f.ctx, f.actor, r.ID, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, `select count(*) from schedules_relationship`); n != 0 {
		t.Errorf("%d rows outlived a purge", n)
	}
}

// Deleting either end of a manages relationship between components removes it, and its
// history keeps both names. A seed writes no audit row; a person's create,
// end and purge write one each; a purge takes the history too.
func TestAManagesRelationshipGoesWithEitherEndAndKeepsHistory(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "codec-a", "codec-b", "processor")
	all := scope.Set{All: true}
	audits := func(id string) int {
		return f.count(t, `select count(*) from audit_log where resource = 'relationship' and resource_id = $1`, id)
	}
	seeded := manage("ucc-cloud", "D-1", "codec-a")
	seeded.By = relationship.BySeed
	byDown, err := f.gw.CreateRelationship(f.ctx, "", seeded, allRelScopes())
	if err != nil {
		t.Fatal(err)
	}
	if n := audits(byDown.ID); n != 0 {
		t.Errorf("a seeded relationship wrote %d audit rows, want none", n)
	}
	byUp, err := f.gw.CreateRelationship(f.ctx, f.actor, manage("processor", "D-1", "codec-b"), allRelScopes())
	if err != nil {
		t.Fatal(err)
	}
	purged, err := f.gw.CreateRelationship(f.ctx, f.actor, manage("ucc-cloud", "D-2", "codec-b"), allRelScopes())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.gw.PurgeRelationship(f.ctx, f.actor, purged.ID, allRelScopes()); !errors.Is(err, storage.ErrRelationshipNotEnded) {
		t.Fatalf("purging a live one = %v", err)
	}
	if err := f.gw.EndRelationship(f.ctx, f.actor, purged.ID, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if got := f.relHistory(t, purged.ID); !slices.Equal(got, []string{"manages:created:ucc-cloud:codec-b", "manages:ended:ucc-cloud:codec-b"}) {
		t.Errorf("history after the end = %v", got)
	}
	if err := f.gw.PurgeRelationship(f.ctx, f.actor, purged.ID, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if got := f.relHistory(t, purged.ID); len(got) != 0 || audits(purged.ID) != 3 {
		t.Errorf("after the purge: history %v and %d audit rows, want none and three", got, audits(purged.ID))
	}
	for _, c := range []struct{ name, id, rel string }{{"codec-a", byDown.ID, "ucc-cloud:codec-a"}, {"processor", byUp.ID, "processor:codec-b"}} {
		if err := f.gw.DeleteComponent(f.ctx, f.actor, c.name, all, all, storage.Edits{Components: all, Systems: all}); err != nil {
			t.Fatalf("delete %s: %v", c.name, err)
		}
		if got := f.relHistory(t, c.id); !slices.Equal(got, []string{"manages:created:" + c.rel, "manages:deleted:" + c.rel}) {
			t.Errorf("history after deleting %s = %v", c.name, got)
		}
	}
	if n := f.count(t, `select count(*) from manages_relationship`); n != 0 {
		t.Errorf("%d rows outlived an end", n)
	}
}
