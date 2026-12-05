package storage_test

import (
	"context"
	"errors"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/rbac"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A guest-only person is never locked out (#3226): its password is published
// on a public lab's sign-in page, so a lock protects nothing and would let one
// stranger, five wrong guesses at a time, keep every visitor out. Give the
// same person one grant of another role and the brute-force policy holds
// again.
func TestAGuestOnlyLoginIsNeverLockedOut(t *testing.T) {
	t.Parallel()
	dsn := storagetest.NewDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	for _, r := range []storage.Role{{Name: "owner", Official: true, Permissions: []string{">"}}, {Name: rbac.GuestRole, Official: true, Permissions: []string{"*:read"}}, {Name: "viewer", Official: true, Permissions: []string{"*:read"}}} {
		if err := gw.UpsertRole(ctx, r); err != nil {
			t.Fatalf("seed %s: %v", r.Name, err)
		}
	}
	zeros := make([]byte, 32)
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: zeros, Prefix: "root0000"}); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	root, _ := gw.AuthenticateBearer(ctx, zeros)
	all := scope.Set{All: true}
	pwHash, _ := auth.HashPassword("guest")
	guest, err := gw.CreatePerson(ctx, root.ID, storage.PersonSpec{Username: "guest", PasswordHash: pwHash}, all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateGrant(ctx, root.ID, guest.ID, storage.GrantSpec{Role: rbac.GuestRole, ScopeKind: "all"}, all); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 12; i++ {
		if _, err := gw.AuthenticatePassword(ctx, "guest", "wrong-guess"); !errors.Is(err, storage.ErrBadCredentials) {
			t.Fatalf("wrong attempt %d as the guest: %v, want ErrBadCredentials and never a lock", i+1, err)
		}
	}
	if _, err := gw.AuthenticatePassword(ctx, "guest", "guest"); err != nil {
		t.Fatalf("the guest after a run of wrong guesses: %v, want signed in", err)
	}

	if _, err := gw.CreateGrant(ctx, root.ID, guest.ID, storage.GrantSpec{Role: "viewer", ScopeKind: "all"}, all); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		_, _ = gw.AuthenticatePassword(ctx, "guest", "wrong-guess")
	}
	if _, err := gw.AuthenticatePassword(ctx, "guest", "guest"); !errors.Is(err, storage.ErrAccountLocked) {
		t.Fatalf("a guest who is also a viewer, after five wrong guesses: %v, want ErrAccountLocked", err)
	}
}
