package storage_test

import (
	"errors"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Who makes and who ends a relationship (#3889): the service's side makes it,
// with read of what it links to, and either side ends it. manages and
// schedules are the same.
func TestTheServicesSideMakesARelationshipAndEitherSideEndsIt(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		spec storage.RelationshipSpec
		down string
	}{
		"manages a component": {manage("ucc-cloud", "D-1", "codec-a"), "codec-a"},
		"manages a system":    {manageRoom("D-1", "room-a"), "room-a"},
		"schedules a system":  {schedule("ucc-cloud", "D-1", "room-a"), "room-a"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := managedFixture(t, "codec-a")
			system := c.spec.DownstreamKind == "system"
			service, down := scope.Set{SelfIDs: []string{f.managedBy}}, scope.Set{SelfIDs: []string{f.rooms[c.down]}}
			// by is a caller with read and update of the service and of the
			// downstream as asked.
			by := func(readUp, readDown, updateUp, updateDown bool) storage.RelationshipScopes {
				var sc storage.RelationshipScopes
				add := func(set *scope.Set, from scope.Set) { set.SelfIDs = append(set.SelfIDs, from.SelfIDs...) }
				if readUp {
					add(&sc.ComponentRead, service)
				}
				if updateUp {
					add(&sc.ComponentUpdate, service)
				}
				read, update := &sc.ComponentRead, &sc.ComponentUpdate
				if system {
					read, update = &sc.SystemRead, &sc.SystemUpdate
				}
				if readDown {
					add(read, down)
				}
				if updateDown {
					add(update, down)
				}
				return sc
			}
			create := func(sc storage.RelationshipScopes) (*storage.Relationship, error) {
				return f.gw.CreateRelationship(f.ctx, f.actor, c.spec, sc)
			}
			refusedBy := func(when string, sc storage.RelationshipScopes, end string, notFound bool) {
				t.Helper()
				_, err := create(sc)
				var e *storage.RelationshipEndError
				if !errors.As(err, &e) || e.End != end {
					t.Errorf("%s: %v, want the %s end's refusal", when, err, end)
					return
				}
				if gone := errors.Is(e.Err, storage.ErrComponentNotFound) || errors.Is(e.Err, storage.ErrSystemNotFound); gone != notFound {
					t.Errorf("%s: %v, not found = %v, want %v", when, err, gone, notFound)
				}
			}
			refusedBy("update of the downstream, read of both", by(true, true, false, true), "upstream", false)
			refusedBy("update of the downstream alone", by(false, true, false, true), "upstream", true)
			refusedBy("update of the service, no read of the downstream", by(true, false, true, false), "downstream", true)
			refusedBy("read of both", by(true, true, false, false), "upstream", false)

			rel, err := create(by(true, true, true, false))
			if err != nil {
				t.Fatalf("update of the service and read of the downstream: %v", err)
			}
			end := func(sc storage.RelationshipScopes) error { return f.gw.EndRelationship(f.ctx, f.actor, rel.ID, sc) }
			if err := end(by(true, true, false, false)); !errors.Is(err, storage.ErrRelationshipForbidden) {
				t.Errorf("ending with read of both = %v, want ErrRelationshipForbidden", err)
			}
			if err := end(by(true, false, false, false)); !errors.Is(err, storage.ErrRelationshipNotFound) {
				t.Errorf("ending with read of the service alone = %v, want ErrRelationshipNotFound", err)
			}
			// The downstream's side ends it, though it cannot see the service.
			if err := end(by(false, true, false, true)); err != nil {
				t.Errorf("ending with update of the downstream alone: %v", err)
			}
			if rel, err = create(by(true, true, true, false)); err != nil {
				t.Fatal(err)
			}
			if err := end(by(true, false, true, false)); err != nil {
				t.Errorf("ending with update of the service alone: %v", err)
			}
			// Removing it for good still takes update of both.
			if err := f.gw.PurgeRelationship(f.ctx, f.actor, rel.ID, by(true, true, true, false)); err == nil {
				t.Error("purging with update of the service alone went through")
			}
			if err := f.gw.PurgeRelationship(f.ctx, f.actor, rel.ID, by(true, true, true, true)); err != nil {
				t.Errorf("purging with update of both: %v", err)
			}
		})
	}
}
