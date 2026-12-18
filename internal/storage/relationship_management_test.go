package storage_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Management relationships (#3633, Epic #3624): one component manages another
// on a record it lists or on one of its ports.

func manage(upstream, value, downstream string) storage.RelationshipSpec {
	return storage.RelationshipSpec{Type: "management", Upstream: upstream, DownstreamKind: "component", Downstream: downstream,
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
	// A refusal names a component by its label, so a test that looks for a
	// name gives each the label it is called by.
	if _, err := f.conn.Exec(f.ctx, `update component set label = name`); err != nil {
		t.Fatal(err)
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

// A management relationship is made on a record or on a port, lists beside
// observations, and each record or port has one live subject. The same record
// may be observed too: one service, two jobs.
func TestAManagementRelationshipIsOnARecordOrAPort(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "codec-a", "codec-b", "processor")
	rec, err := f.gw.CreateRelationship(f.ctx, f.actor, manage("ucc-cloud", "D-1", "codec-a"), allRelScopes())
	if err != nil {
		t.Fatal(err)
	}
	if rec.Type != "management" || rec.UpstreamName != "ucc-cloud" || rec.UpstreamInstance != "D-1" || rec.Key != "ucc-room-id" || rec.Value != "D-1" ||
		rec.DownstreamKind != "component" || rec.DownstreamName != "codec-a" || rec.By != "hand" {
		t.Fatalf("on a record = %+v", rec)
	}
	port, err := f.gw.CreateRelationship(f.ctx, f.actor, storage.RelationshipSpec{Type: "management", Upstream: "processor", UpstreamInstance: "com-1",
		DownstreamKind: "component", Downstream: "codec-b"}, allRelScopes())
	if err != nil {
		t.Fatal(err)
	}
	if port.UpstreamInstance != "com-1" || port.Key != "" || port.Value != "" {
		t.Fatalf("on a port = %+v", port)
	}
	if _, err := f.gw.CreateRelationship(f.ctx, f.actor, manage("ucc-cloud", "D-1", "codec-b"), allRelScopes()); !errors.Is(err, storage.ErrRelationshipManaged) {
		t.Errorf("a second subject for one record = %v, want ErrRelationshipManaged", err)
	}
	if _, err := f.gw.CreateRelationship(f.ctx, f.actor, storage.RelationshipSpec{Type: "management", Upstream: "processor", UpstreamInstance: "com-1",
		DownstreamKind: "component", Downstream: "codec-a"}, allRelScopes()); !errors.Is(err, storage.ErrRelationshipManaged) {
		t.Errorf("a second subject for one port = %v, want ErrRelationshipManaged", err)
	}
	if _, err := f.gw.CreateRelationship(f.ctx, f.actor, observe("D-1", "room-a"), allRelScopes()); err != nil {
		t.Errorf("observing a managed record: %v", err)
	}
	list, err := f.gw.ListRelationships(f.ctx, storage.RelationshipFilter{}, allRelScopes())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range list.Relationships {
		got = append(got, r.Type+":"+r.UpstreamName+":"+r.UpstreamInstance+":"+r.DownstreamName)
	}
	if !slices.Equal(got, []string{"management:ucc-cloud:D-1:codec-a", "management:processor:com-1:codec-b", "observation:ucc-cloud:D-1:room-a"}) {
		t.Errorf("the fleet list = %v", got)
	}
	for name, c := range map[string]struct {
		f    storage.RelationshipFilter
		want int
	}{
		"of one type":              {storage.RelationshipFilter{Type: "management"}, 2},
		"on one component":         {storage.RelationshipFilter{DownstreamKind: "component", Downstream: "codec-a"}, 1},
		"from one upstream":        {storage.RelationshipFilter{UpstreamKind: "component", Upstream: "ucc-cloud"}, 2},
		"management of a system":   {storage.RelationshipFilter{Type: "management", DownstreamKind: "system", Downstream: "room-a"}, 0},
		"observation of component": {storage.RelationshipFilter{Type: "observation", DownstreamKind: "component", Downstream: "codec-a"}, 0},
	} {
		for who, sc := range map[string]storage.RelationshipScopes{"everyone": allRelScopes(),
			"a narrow reader": {ComponentRead: scope.Set{IDs: []string{f.observedBy, f.rooms["codec-a"], f.rooms["codec-b"], f.rooms["processor"]}}, SystemRead: scope.Set{IDs: []string{f.rooms["room-a"]}}}} {
			l, err := f.gw.ListRelationships(f.ctx, c.f, sc)
			if err != nil || len(l.Relationships) != c.want || l.Hidden != 0 {
				t.Errorf("the list %s to %s = %+v, %v; want %d", name, who, l, err, c.want)
			}
		}
	}
	l, err := f.gw.ListRelationships(f.ctx, storage.RelationshipFilter{Type: "management"}, storage.RelationshipScopes{ComponentRead: scope.Set{IDs: []string{f.rooms["codec-a"]}}})
	if err != nil || len(l.Relationships) != 0 || l.Hidden != 1 {
		t.Errorf("the list to a reader of codec-a alone = %+v, %v; want its manager counted and not named", l, err)
	}
}

// What a management relationship refuses, each with its own reason: a system
// downstream, an instance that is neither a record nor a port, a component
// managing itself, and a loop of managers, however long. Ending one link opens
// the loop again.
func TestAManagementRelationshipRefusesSystemsAndLoops(t *testing.T) {
	t.Parallel()
	f := managedFixture(t, "a", "b", "c")
	sys := manage("ucc-cloud", "D-1", "room-a")
	sys.DownstreamKind = "system"
	for name, c := range map[string]struct {
		spec storage.RelationshipSpec
		want error
	}{
		"a system":               {sys, storage.ErrRelationshipManagesComponents},
		"no record and no port":  {storage.RelationshipSpec{Type: "management", Upstream: "a", DownstreamKind: "component", Downstream: "b"}, storage.ErrRelationshipManagementInstance},
		"a value with no key":    {storage.RelationshipSpec{Type: "management", Upstream: "a", Value: "D-1", DownstreamKind: "component", Downstream: "b"}, storage.ErrRelationshipManagementInstance},
		"an unregistered key":    {storage.RelationshipSpec{Type: "management", Upstream: "a", Key: "no-such", Value: "D-1", DownstreamKind: "component", Downstream: "b"}, storage.ErrRecordKeyUnregistered},
		"itself":                 {manage("a", "D-1", "a"), storage.ErrRelationshipCycle},
		"an instance off record": {storage.RelationshipSpec{Type: "management", Upstream: "a", Key: "ucc-room-id", Value: "D-1", UpstreamInstance: "D-2", DownstreamKind: "component", Downstream: "b"}, storage.ErrRelationshipManagementInstance},
	} {
		if _, err := f.gw.CreateRelationship(f.ctx, f.actor, c.spec, allRelScopes()); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", name, err, c.want)
		}
	}
	if n := f.count(t, `select count(*) from management_relationship`); n != 0 {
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

// Deleting either end of a management relationship removes it, and its
// history keeps both names. A seed writes no audit row; a person's create,
// end and purge write one each; a purge takes the history too.
func TestAManagementRelationshipGoesWithEitherEndAndKeepsHistory(t *testing.T) {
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
	if got := f.relHistory(t, purged.ID); !slices.Equal(got, []string{"management:created:ucc-cloud:codec-b", "management:ended:ucc-cloud:codec-b"}) {
		t.Errorf("history after the end = %v", got)
	}
	if err := f.gw.PurgeRelationship(f.ctx, f.actor, purged.ID, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	if got := f.relHistory(t, purged.ID); len(got) != 0 || audits(purged.ID) != 3 {
		t.Errorf("after the purge: history %v and %d audit rows, want none and three", got, audits(purged.ID))
	}
	for _, c := range []struct{ name, id, rel string }{{"codec-a", byDown.ID, "ucc-cloud:codec-a"}, {"processor", byUp.ID, "processor:codec-b"}} {
		if err := f.gw.DeleteComponent(f.ctx, f.actor, c.name, all, all); err != nil {
			t.Fatalf("delete %s: %v", c.name, err)
		}
		if got := f.relHistory(t, c.id); !slices.Equal(got, []string{"management:created:" + c.rel, "management:deleted:" + c.rel}) {
			t.Errorf("history after deleting %s = %v", c.name, got)
		}
	}
	if n := f.count(t, `select count(*) from management_relationship`); n != 0 {
		t.Errorf("%d rows outlived an end", n)
	}
}
