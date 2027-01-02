package storage_test

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

func TestRenameSystem(t *testing.T) {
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

	// A system with a child, so we can prove the UUID FK survives the rename.
	root, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "av-root"}, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "av-child", MemberOf: strptr("av-root"), MemberOfWrite: everything}, all, all, all); err != nil {
		t.Fatal(err)
	}

	// Rename the parent.
	newName := "av-root-renamed"
	up, err := gw.RenameSystem(ctx, "", "av-root", newName, all, all, false)
	if err != nil {
		t.Fatalf("rename: %v", err)
	}
	if up.Name != newName {
		t.Fatalf("name = %q, want %q", up.Name, newName)
	}
	if up.ID != root.ID {
		t.Fatalf("rename changed id: got %q, want %q (a rename moves the name, never the identity)", up.ID, root.ID)
	}

	// Reachable afterwards by the NEW name and by its uuid, not by the old one.
	if got, err := gw.GetSystem(ctx, newName, all); err != nil || got.ID != root.ID {
		t.Fatalf("get by new name = %v, %v; want the same row", got, err)
	}
	if got, err := gw.GetSystem(ctx, root.ID, all); err != nil || got.Name != newName {
		t.Fatalf("get by uuid = %v, %v; want the row under its new name", got, err)
	}
	if _, err := gw.GetSystem(ctx, "av-root", all); !errors.Is(err, storage.ErrSystemNotFound) {
		t.Fatalf("get by old name = %v, want ErrSystemNotFound", err)
	}

	// The membership holds ids, so the inner system is still in the renamed one.
	if n := memberCount(t, dsn, up.ID); n != 1 {
		t.Fatalf("systems in the renamed one = %d, want 1", n)
	}

	// The old name is free; a create can reuse it.
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "av-root"}, all, all, all); err != nil {
		t.Fatalf("old name should be free after rename: %v", err)
	}

	// Renaming onto a taken name -> ErrSystemExists (the API's 409). av-child
	// is at no location, as av-sibling is, so the two share a name space.
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "av-sibling"}, all, all, all); err != nil {
		t.Fatalf("sibling for dup-rename case: %v", err)
	}
	if _, err := gw.RenameSystem(ctx, "", "av-child", "av-sibling", all, all, false); !errors.Is(err, storage.ErrSystemExistsUnplaced) {
		t.Fatalf("dup rename err = %v, want ErrSystemExistsUnplaced", err)
	}

	// Bad slug -> ErrInvalidEntityName (before touching the DB).
	if _, err := gw.RenameSystem(ctx, "", "av-child", "Bad Name", all, all, false); !errors.Is(err, storage.ErrInvalidEntityName) {
		t.Fatalf("bad-format rename err = %v, want ErrInvalidEntityName", err)
	}

	// A uuid-shaped name is its own refusal: it satisfies the slug rule completely,
	// and admitting it would make a name indistinguishable from an id.
	if _, err := gw.RenameSystem(ctx, "", "av-child", "019f8754-461f-7b82-b5f2-fc4bbe1c3765", all, all, false); !errors.Is(err, storage.ErrEntityNameIsUUID) {
		t.Fatalf("uuid-shaped rename err = %v, want ErrEntityNameIsUUID", err)
	}

	// A missing entity is the ordinary not-found, so the API answers 404.
	if _, err := gw.RenameSystem(ctx, "", "no-such-system", "whatever", all, all, false); !errors.Is(err, storage.ErrSystemNotFound) {
		t.Fatalf("rename of a missing system = %v, want ErrSystemNotFound", err)
	}

	// Create-tightening: the shared validator gates create too, not just rename.
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "Bad Name"}, all, all, all); !errors.Is(err, storage.ErrInvalidEntityName) {
		t.Fatalf("bad-format create err = %v, want ErrInvalidEntityName", err)
	}

	// SystemNameTaken checks the unplaced/root bucket here: av-root has
	// neither a parent nor a location.
	if taken, err := gw.SystemNameTaken(ctx, newName, nil, nil, scope.Set{All: true}, scope.Set{All: true}); err != nil || !taken {
		t.Fatalf("SystemNameTaken(%q) = %v,%v want true,nil", newName, taken, err)
	}
	if taken, err := gw.SystemNameTaken(ctx, "nope-not-here", nil, nil, scope.Set{All: true}, scope.Set{All: true}); err != nil || taken {
		t.Fatalf("SystemNameTaken(free) = %v,%v want false,nil", taken, err)
	}

	assertOneRenameAudit(t, ctx, gw, "system", root.ID)
}

// memberCount is how many systems are directly in one.
func memberCount(t *testing.T, dsn, outerID string) int {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(context.Background())
	var n int
	if err := conn.QueryRow(context.Background(), `select count(*) from membership_relationship
		where downstream_system_id = $1::uuid and upstream_system_id is not null`, outerID).Scan(&n); err != nil {
		t.Fatalf("count members: %v", err)
	}
	return n
}
