package storage_test

import (
	"context"
	"errors"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// TestDryRunRefusesAsTheWriteAndLeavesNothing (#3433): a write under
// WithDryRun refuses exactly what the write refuses, scope included, and an
// allowed one answers as the write would and leaves no row behind. The
// admission check leans on this to put scope ahead of the plan limit.
func TestDryRunRefusesAsTheWriteAndLeavesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	hq, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: "hq", LocationType: "campus"}, all, all)
	if err != nil {
		t.Fatal(err)
	}
	atHQ := scope.Set{LocationIDs: []string{hq.ID}}
	dry := storage.WithDryRun(ctx)
	if !storage.IsDryRun(dry) || storage.IsDryRun(ctx) {
		t.Fatal("IsDryRun does not report the mark")
	}

	// A root with no location needs an all scope: refused the same way dry or not.
	_, real := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "rootless"}, all, atHQ, all)
	_, dryErr := gw.CreateSystem(dry, "", storage.SystemSpec{Name: "rootless"}, all, atHQ, all)
	if !errors.Is(real, storage.ErrSystemRootForbidden) || !errors.Is(dryErr, storage.ErrSystemRootForbidden) {
		t.Fatalf("refusals: real %v, dry %v, want both ErrSystemRootForbidden", real, dryErr)
	}

	// Allowed: the dry run answers with the system and leaves nothing.
	hqName := "hq"
	s, err := gw.CreateSystem(dry, "", storage.SystemSpec{Name: "room-1", LocationName: &hqName}, all, atHQ, all)
	if err != nil || s == nil || s.Name != "room-1" {
		t.Fatalf("dry create = %+v, %v", s, err)
	}
	if _, err := gw.GetSystem(ctx, "room-1", all); !errors.Is(err, storage.ErrSystemNotFound) {
		t.Fatalf("after a dry create, get = %v, want not found", err)
	}
	made, err := gw.BatchCreateSystems(dry, "", []storage.SystemSpec{{Name: "room-2", LocationName: &hqName}}, all, atHQ, all, false)
	if err != nil || len(made) != 1 {
		t.Fatalf("dry batch create = %v, %v", made, err)
	}
	if _, err := gw.GetSystem(ctx, "room-2", all); !errors.Is(err, storage.ErrSystemNotFound) {
		t.Fatalf("after a dry batch create, get = %v, want not found", err)
	}

	// An update: refused for scope dry as for real, and a dry one changes nothing.
	mustCreateSystem(t, gw, storage.SystemSpec{Name: "room-3", LocationName: &hqName}, all)
	label := "renamed"
	_, real = gw.UpdateSystem(ctx, "", "room-3", storage.SystemPatch{Label: &label}, all, scope.Set{})
	_, dryErr = gw.UpdateSystem(dry, "", "room-3", storage.SystemPatch{Label: &label}, all, scope.Set{})
	if real == nil || !errors.Is(dryErr, real) {
		t.Fatalf("update refusals: real %v, dry %v, want the same", real, dryErr)
	}
	if _, err := gw.UpdateSystem(dry, "", "room-3", storage.SystemPatch{Label: &label}, all, all); err != nil {
		t.Fatal(err)
	}
	if got, err := gw.GetSystem(ctx, "room-3", all); err != nil || got.Label == label {
		t.Fatalf("after a dry update, label = %q, %v; want it unchanged", got.Label, err)
	}
}
