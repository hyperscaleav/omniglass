package storage_test

import (
	"context"
	"errors"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/jackc/pgx/v5"
)

// TestSystemScopeCRUD mirrors the location scope test for the system tier: the
// shared scoped-tree primitive must give systems the same subtree scoping, the
// three-way 404/403 split, occupancy, FK faults, and in-tx audit. It also
// exercises located-at (system.location_id) resolution.
func TestSystemScopeCRUD(t *testing.T) {
	t.Parallel()
	dsn := storagetest.NewDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}

	// A location to place a system at (exercises location_id resolution). hq2
	// is a second placement, so the same-name-different-bucket case below has
	// somewhere legal to land.
	if _, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: "hq", LocationType: "campus"}, all, all); err != nil {
		t.Fatalf("seed location: %v", err)
	}
	if _, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: "hq2", LocationType: "campus"}, all, all); err != nil {
		t.Fatalf("seed location: %v", err)
	}

	// Build: av holds av-sub, which holds av-leaf; plus lab. av is located at
	// hq, and the two inside take that location.
	av := mustCreateSystem(t, gw, storage.SystemSpec{Name: "av", LocationName: strptr("hq")}, all)
	mustCreateSystem(t, gw, storage.SystemSpec{Name: "av-sub", MemberOf: strptr("av"), MemberOfWrite: everything}, all)
	mustCreateSystem(t, gw, storage.SystemSpec{Name: "av-leaf", MemberOf: strptr("av-sub"), MemberOfWrite: everything}, all)
	mustCreateSystem(t, gw, storage.SystemSpec{Name: "lab"}, all)

	if av.LocationID == nil {
		t.Error("av located-at not set")
	}

	// All scope sees the four, and the boot seed's platform system (#1625).
	if got, err := gw.ListSystems(ctx, all); err != nil || len(got) != 5 {
		t.Fatalf("list all = %d, err %v, want 5", len(got), err)
	}

	// A role on av reads av alone: a system inside another is reached by its
	// own roles and locations (ADR-4588).
	readAV := scope.Set{IDs: []string{av.ID}}
	got, err := gw.ListSystems(ctx, readAV)
	if err != nil || len(got) != 1 {
		t.Fatalf("av-scope list = %d, err %v, want 1", len(got), err)
	}

	// Non-disclosing 404 outside read scope, a system inside av included.
	for _, name := range []string{"lab", "av-sub"} {
		if _, err := gw.GetSystem(ctx, name, readAV); !errors.Is(err, storage.ErrSystemNotFound) {
			t.Errorf("get %s under av-scope = %v, want ErrSystemNotFound", name, err)
		}
	}

	// Three-way split: readable, no action scope = 403.
	if _, err := gw.UpdateSystem(ctx, "", "av", storage.SystemPatch{Label: strptr("Sub")}, readAV, scope.Set{}); !errors.Is(err, storage.ErrSystemForbidden) {
		t.Errorf("update in-read not-action = %v, want ErrSystemForbidden", err)
	}
	// Out of read scope = 404.
	if _, err := gw.UpdateSystem(ctx, "", "lab", storage.SystemPatch{Label: strptr("X")}, readAV, readAV); !errors.Is(err, storage.ErrSystemNotFound) {
		t.Errorf("update out-of-read = %v, want ErrSystemNotFound", err)
	}
	// Fully scoped update succeeds.
	if up, err := gw.UpdateSystem(ctx, "", "av-sub", storage.SystemPatch{Label: strptr("Subsystem A")}, all, all); err != nil || up.Label != "Subsystem A" {
		t.Fatalf("scoped update = %+v, err %v", up, err)
	}

	// A system with others inside it deletes, and so does one inside another.
	if err := gw.DeleteSystem(ctx, "", "av-leaf", all, all); err != nil {
		t.Errorf("delete av-leaf = %v, want ok", err)
	}

	// Faults.
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "weird", StandardID: strptr("galaxy")}, all, all, all); !errors.Is(err, storage.ErrUnknownStandard) {
		t.Errorf("unknown standard = %v, want ErrUnknownStandard", err)
	}
	// A duplicate name in the SAME placement bucket still collides: av was
	// created unparented at hq (system_location_name_key), and this one names
	// the same location, so it lands in the identical bucket (#627 scopes name
	// uniqueness to placement, it does not remove uniqueness within one).
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "av", LocationName: strptr("hq")}, all, all, all); !errors.Is(err, storage.ErrSystemExistsInLocation) {
		t.Errorf("dup name in same location = %v, want ErrSystemExistsInLocation", err)
	}
	// The same name in a DIFFERENT placement bucket is legal: two locations
	// may each hold their own "av", because the unique index is keyed on
	// (location_id, name), not name alone.
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "av", LocationName: strptr("hq2")}, all, all, all); err != nil {
		t.Errorf("dup name in different location = %v, want ok", err)
	}
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "bad-loc", LocationName: strptr("nope")}, all, all, all); !errors.Is(err, storage.ErrLocationNotFound) {
		t.Errorf("unknown location = %v, want ErrLocationNotFound", err)
	}
	// Create under an out-of-scope parent: forbidden when the caller can read
	// it, the not-found of an absent parent when it cannot (#1964).
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "x", MemberOf: strptr("lab"), MemberOfWrite: readAV}, all, all, all); !errors.Is(err, storage.ErrOuterSystemForbidden) {
		t.Errorf("create under readable out-of-scope parent = %v, want ErrOuterSystemForbidden", err)
	}
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "x", MemberOf: strptr("lab"), MemberOfWrite: readAV}, readAV, all, all); !errors.Is(err, storage.ErrOuterSystemNotFound) {
		t.Errorf("create under unreadable parent = %v, want ErrOuterSystemNotFound", err)
	}

	if err := gw.DeleteSystem(ctx, "", av.ID, all, all); err != nil {
		t.Errorf("delete av with av-sub inside it = %v, want ok", err)
	}
	if _, err := gw.GetSystem(ctx, "av-sub", all); err != nil {
		t.Errorf("av-sub after av was deleted = %v, want it still there", err)
	}

	// Audit rows for systems: 5 create + 1 update + 2 delete = 8.
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("audit connect: %v", err)
	}
	defer conn.Close(ctx)
	var n int
	// The boot seed's platform system (#1625) writes its own create row; the
	// count is the operator's acts.
	if err := conn.QueryRow(ctx, `select count(*) from audit_log where resource = 'system' and resource_id::text not in (select id::text from system where name = 'platform')`).Scan(&n); err != nil {
		t.Fatalf("count audit: %v", err)
	}
	if n != 8 {
		t.Errorf("system audit rows = %d, want 8", n)
	}
}

func mustCreateSystem(t *testing.T, gw storage.Gateway, spec storage.SystemSpec, sc scope.Set) *storage.System {
	t.Helper()
	s, err := gw.CreateSystem(context.Background(), "", spec, sc, sc, all)
	if err != nil {
		t.Fatalf("create system %s: %v", spec.Name, err)
	}
	return s
}
