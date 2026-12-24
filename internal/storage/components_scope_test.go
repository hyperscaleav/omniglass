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

// TestComponentScopeCRUD covers the component tier on the generic scoped-CRUD
// helpers: subtree scope, the 3-way split, occupancy, the system/location
// belongs-to + located-at FK resolution, FK faults, and audit.
func TestComponentScopeCRUD(t *testing.T) {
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

	// A location and a system for the component to bind to. campus is the
	// official type allowed at root; the type is incidental here, only the
	// name (rm-1) is asserted below. rm-2 is a second placement, so the
	// same-name-different-bucket case below has somewhere legal to land.
	if _, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: "rm-1", LocationType: "campus"}, all, all); err != nil {
		t.Fatalf("seed location: %v", err)
	}
	if _, err := gw.CreateLocation(ctx, "", storage.LocationSpec{Name: "rm-2", LocationType: "campus"}, all, all); err != nil {
		t.Fatalf("seed location: %v", err)
	}
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "sys-1"}, all, all, all); err != nil {
		t.Fatalf("seed system: %v", err)
	}

	// disp (root, bound to sys-1 @ rm-1) > sub; plus cam (root).
	disp := mustCreateComponent(t, gw, storage.ComponentSpec{Name: "disp", SystemName: strptr("sys-1"), LocationName: strptr("rm-1")}, all)
	mustCreateComponent(t, gw, storage.ComponentSpec{Name: "sub", ParentName: strptr("disp")}, all)
	mustCreateComponent(t, gw, storage.ComponentSpec{Name: "cam"}, all)

	// Naming a system at create makes a membership, and that membership is the
	// component's primary because it is its first.
	if disp.PrimarySystem == nil || *disp.PrimarySystem != "sys-1" || disp.SystemCount != 1 {
		t.Errorf("disp primary system = %v, count %d; want sys-1 and 1", disp.PrimarySystem, disp.SystemCount)
	}
	if disp.LocationID == nil {
		t.Errorf("disp located-at not set: %+v", disp)
	}

	readDisp := scope.Set{IDs: []string{disp.ID}}
	got, err := gw.ListComponents(ctx, readDisp)
	if err != nil || len(got) != 2 {
		t.Fatalf("disp-scope list = %d, err %v, want 2", len(got), err)
	}
	if _, err := gw.GetComponent(ctx, "cam", readDisp); !errors.Is(err, storage.ErrComponentNotFound) {
		t.Errorf("get cam under disp-scope = %v, want ErrComponentNotFound", err)
	}
	if _, err := gw.UpdateComponent(ctx, "", "sub", storage.ComponentPatch{Label: strptr("S")}, readDisp, scope.Set{}); !errors.Is(err, storage.ErrComponentForbidden) {
		t.Errorf("update in-read not-action = %v, want ErrComponentForbidden", err)
	}
	if err := gw.DeleteComponent(ctx, "", "disp", all, all, storage.Edits{Components: all, Systems: all}); !errors.Is(err, storage.ErrComponentOccupied) {
		t.Errorf("delete occupied disp = %v, want ErrComponentOccupied", err)
	}
	if err := gw.DeleteComponent(ctx, "", "sub", all, all, storage.Edits{Components: all, Systems: all}); err != nil {
		t.Errorf("delete leaf sub = %v, want ok", err)
	}

	// FK faults.
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "y", SystemName: strptr("nope")}, all, all, all, all, all); !errors.Is(err, storage.ErrSystemNotFound) {
		t.Errorf("unknown system = %v, want ErrSystemNotFound", err)
	}
	// A duplicate name in the SAME placement bucket still collides: disp was
	// created unparented at rm-1 (component_location_name_key), and this one
	// names the same location, so it lands in the identical bucket (#627
	// scopes name uniqueness to placement, it does not remove uniqueness
	// within one).
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "disp", LocationName: strptr("rm-1")}, all, all, all, all, all); !errors.Is(err, storage.ErrComponentExistsInLocation) {
		t.Errorf("dup name in same location = %v, want ErrComponentExistsInLocation", err)
	}
	// The same name in a DIFFERENT placement bucket is legal: two rooms may
	// each hold their own "disp", because the unique index is keyed on
	// (location_id, name), not name alone.
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "disp", LocationName: strptr("rm-2")}, all, all, all, all, all); err != nil {
		t.Errorf("dup name in different location = %v, want ok", err)
	}

	// Audit: 4 create + 1 delete = 5 component rows.
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("audit connect: %v", err)
	}
	defer conn.Close(ctx)
	var n int
	if err := conn.QueryRow(ctx, `select count(*) from audit_log where resource = 'component'`).Scan(&n); err != nil {
		t.Fatalf("count audit: %v", err)
	}
	if n != 5 {
		t.Errorf("component audit rows = %d, want 5", n)
	}
}

func mustCreateComponent(t *testing.T, gw storage.Gateway, spec storage.ComponentSpec, sc scope.Set) *storage.Component {
	t.Helper()
	c, err := gw.CreateComponent(context.Background(), "", spec, sc, sc, all, all, all)
	if err != nil {
		t.Fatalf("create component %s: %v", spec.Name, err)
	}
	return c
}

// TestComponentDeleteRefusedWhileItOwnsEndpoints pins #138: a childless
// component that still owns an endpoint is occupied, the same refusal as one
// with child components, so the endpoint (and the tasks derived from it) is
// never orphaned by a delete that would otherwise SET NULL its component. The
// refusal leaves the endpoint attached; a component with neither children nor
// endpoints still deletes.
func TestComponentDeleteRefusedWhileItOwnsEndpoints(t *testing.T) {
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

	mustCreateComponent(t, gw, storage.ComponentSpec{Name: "owner"}, all)
	mustCreateComponent(t, gw, storage.ComponentSpec{Name: "bare"}, all)
	ep, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: "tcp", Component: strptr("owner"), Params: []byte(`{"target":"127.0.0.1:1"}`)}, all)
	if err != nil {
		t.Fatalf("create endpoint: %v", err)
	}

	err = gw.DeleteComponent(ctx, "", "owner", all, all, storage.Edits{Components: all, Systems: all})
	if !errors.Is(err, storage.ErrComponentHasEndpoints) {
		t.Fatalf("delete component with an endpoint = %v, want ErrComponentHasEndpoints", err)
	}
	var occ *storage.ComponentHasEndpointsError
	if !errors.As(err, &occ) || occ.Count != 1 {
		t.Errorf("refusal = %#v, want a ComponentHasEndpointsError counting 1 endpoint", err)
	}
	got, err := gw.GetEndpoint(ctx, ep.ID, all)
	if err != nil {
		t.Fatalf("get endpoint after refused delete: %v", err)
	}
	if got.Component == nil || *got.Component != "owner" {
		t.Errorf("endpoint component after refused delete = %v, want owner", got.Component)
	}

	// Delete the endpoint first, as the refusal says, and the component goes.
	if err := gw.DeleteEndpoint(ctx, "", ep.ID, all, all); err != nil {
		t.Fatalf("delete endpoint: %v", err)
	}
	if err := gw.DeleteComponent(ctx, "", "owner", all, all, storage.Edits{Components: all, Systems: all}); err != nil {
		t.Errorf("delete component once its endpoint is gone = %v, want ok", err)
	}
	if err := gw.DeleteComponent(ctx, "", "bare", all, all, storage.Edits{Components: all, Systems: all}); err != nil {
		t.Errorf("delete component with no children and no endpoints = %v, want ok", err)
	}
}
