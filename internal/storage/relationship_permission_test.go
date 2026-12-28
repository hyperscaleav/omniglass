package storage_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Who makes and who ends a relationship (#3889): making one takes edit and
// command rights on both ends, or update on both when it leads to a system, and
// update on either end ends it. manages and schedules are the same.
func TestMakingARelationshipTakesBothSidesAndEitherSideEndsIt(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		spec storage.RelationshipSpec
		down string
	}{
		"manages a component": {manage("ucc-cloud", "D-1", "codec-a"), "codec-a"},
		"manages a system":    {manageRoom("D-1", "room-a"), "room-a"},
		"schedules a system":  {schedulesRel("ucc-cloud", "D-1", "room-a"), "room-a"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := managedFixture(t, "codec-a")
			system := c.spec.DownstreamKind == "system"
			service, down := f.managedBy, f.rooms[c.down]
			// by is a caller with read and update of the service and of the
			// downstream as asked, and command rights on the components among them.
			by := func(readUp, readDown, updateUp, updateDown bool, command ...string) storage.RelationshipScopes {
				var sc storage.RelationshipScopes
				add := func(when bool, set *scope.Set, id string) {
					if when {
						set.SelfIDs = append(set.SelfIDs, id)
					}
				}
				read, update := &sc.ComponentRead, &sc.ComponentUpdate
				if system {
					read, update = &sc.SystemRead, &sc.SystemUpdate
				}
				add(readUp, &sc.ComponentRead, service)
				add(updateUp, &sc.ComponentUpdate, service)
				add(readDown, read, down)
				add(updateDown, update, down)
				sc.ComponentCommand.SelfIDs = command
				return sc
			}
			create := func(sc storage.RelationshipScopes) (*storage.Relationship, error) {
				return f.gw.CreateRelationship(f.ctx, f.actor, c.spec, sc)
			}
			// lacks is a refusal that says exactly what is missing, each as its end
			// and permission.
			lacks := func(when string, sc storage.RelationshipScopes, want ...string) {
				t.Helper()
				_, err := create(sc)
				var e *storage.LinkRightsError
				var got []string
				if errors.As(err, &e) {
					for _, m := range e.Missing {
						got = append(got, m.End+" "+m.Permission)
					}
				}
				if !slices.Equal(got, want) {
					t.Errorf("%s: %v, want %v missing", when, err, want)
				}
			}
			gone := func(when string, sc storage.RelationshipScopes, end string) {
				t.Helper()
				_, err := create(sc)
				var e *storage.RelationshipEndError
				if !errors.As(err, &e) || e.End != end || !(errors.Is(e.Err, storage.ErrComponentNotFound) || errors.Is(e.Err, storage.ErrSystemNotFound)) {
					t.Errorf("%s: %v, want the %s end not found", when, err, end)
				}
			}
			gone("everything on the downstream alone", by(false, true, false, true, down), "upstream")
			gone("everything on the service, no read of the downstream", by(true, false, true, false, service), "downstream")
			full := by(true, true, true, true, service, down)
			if system {
				full = by(true, true, true, true)
				lacks("update of the downstream, read of both", by(true, true, false, true), "upstream component:update")
				lacks("update of the service, read of both", by(true, true, true, false, service), "downstream system:update")
				lacks("read of both", by(true, true, false, false), "upstream component:update", "downstream system:update")
			} else {
				lacks("no update of the service", by(true, true, false, true, service, down), "upstream component:update")
				lacks("no command of the service", by(true, true, true, true, down), "upstream command:issue")
				lacks("no update of the downstream", by(true, true, true, false, service, down), "downstream component:update")
				lacks("no command of the downstream", by(true, true, true, true, service), "downstream command:issue")
				lacks("everything on the service, read of the downstream", by(true, true, true, false, service), "downstream component:update", "downstream command:issue")
			}

			rel, err := create(full)
			if err != nil {
				t.Fatalf("every right on both ends: %v", err)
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
			if rel, err = create(full); err != nil {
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
