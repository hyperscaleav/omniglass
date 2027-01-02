package storage_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestAMemberSystemNameMeansWhatTheCallerCanSee (#4588): names differ only by
// location. Adding by a name two systems hold is refused, even when one of them
// is in the system already. Removing by name takes the one that is in it, and a
// member the caller cannot see never hides a system they can.
func TestAMemberSystemNameMeansWhatTheCallerCanSee(t *testing.T) {
	t.Parallel()
	gw, _ := planFixture(t)
	ctx, all := context.Background(), scope.Set{All: true}
	id := map[string]string{}
	for _, name := range []string{"a", "b"} {
		l, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: name, LocationType: "building"}, all, all)
		if err != nil {
			t.Fatal(err)
		}
		id[name] = l.ID
	}
	system := func(name, location string) *storage.System {
		s, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: name, LocationName: &location}, all, all, all)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	outer := system("av", "a")
	audioA, audioB := system("audio", "a"), system("audio", "b")
	if err := gw.AddMemberSystem(ctx, "", outer.ID, audioA.ID, everything, everything); err != nil {
		t.Fatal(err)
	}

	var ambiguous *storage.ErrAmbiguousName
	if err := gw.AddMemberSystem(ctx, "", outer.ID, "audio", everything, everything); !errors.As(err, &ambiguous) {
		t.Errorf("adding a name two systems hold = %v, want it refused as ambiguous", err)
	}

	// The member is at a, and this caller reads only av and what is at b.
	atB := scope.Set{IDs: []string{outer.ID}, LocationIDs: []string{id["b"]}}
	if err := gw.AssignChildSystem(ctx, "", outer.ID, "no-such-slot", "audio", atB, atB); errors.Is(err, storage.ErrSystemNotFound) {
		t.Errorf("a hidden member hid the audio the caller can see: %v", err)
	}
	if err := gw.RemoveMemberSystem(ctx, "", outer.ID, "audio", everything, everything); err != nil {
		t.Errorf("removing by name = %v, want the one that is in it", err)
	}
	if left, err := gw.ListMemberSystems(ctx, outer.ID, everything); err != nil || len(left) != 0 {
		t.Errorf("left in av = %v (%v), want none; audio at b is %s", left, err, audioB.ID)
	}
}

// A system deleted while another is being added to it, or while it is being
// added to another, reads as not found. The foreign key is what sees it.
func TestAMemberSystemWriteAgainstADeleteReadsNotFound(t *testing.T) {
	t.Parallel()
	for _, gone := range []string{"outer", "inner"} {
		t.Run(gone, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			f := newHealthFixture(t)
			ids := map[string]string{}
			for _, name := range []string{"outer", "inner"} {
				made, err := f.gw.CreateSystem(ctx, "", storage.SystemSpec{Name: name}, f.all, f.all, f.all)
				if err != nil {
					t.Fatalf("create %s: %v", name, err)
				}
				ids[name] = made.ID
			}
			del, err := f.conn.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = del.Rollback(ctx) }()
			if _, err := del.Exec(ctx, `delete from system where id = $1`, ids[gone]); err != nil {
				t.Fatalf("delete %s: %v", gone, err)
			}
			done := make(chan error, 1)
			go func() { done <- f.gw.AddMemberSystem(ctx, "", ids["outer"], ids["inner"], f.all, f.all) }()
			// Commit once the add waits on the deleted row.
			for waiting := 0; waiting == 0; {
				select {
				case err := <-done:
					t.Fatalf("the add did not wait for the delete: %v", err)
				case <-time.After(10 * time.Millisecond):
				}
				if err := del.QueryRow(ctx, `select count(*) from pg_locks
					where not granted and pg_backend_pid() = any(pg_blocking_pids(pid))`).Scan(&waiting); err != nil {
					t.Fatal(err)
				}
			}
			if err := del.Commit(ctx); err != nil {
				t.Fatalf("commit the delete: %v", err)
			}
			if err := <-done; !errors.Is(err, storage.ErrSystemNotFound) {
				t.Fatalf("add against a delete of the %s system = %v, want ErrSystemNotFound", gone, err)
			}
		})
	}
}
