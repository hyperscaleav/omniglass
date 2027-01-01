package storage_test

import (
	"context"
	"errors"
	"testing"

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
