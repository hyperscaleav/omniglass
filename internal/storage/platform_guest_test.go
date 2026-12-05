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

// The platform guest (#3226, ruled 2026-12-05) is one person every install
// holds: seeded once, granted the guest role over the whole fleet, with no
// password, so it never signs in with one. It is not anyone's data: a fresh
// install that holds only it is still unbootstrapped and still empty. Guest
// sign-in is off until an admin turns the auth setting on.
func TestThePlatformGuest(t *testing.T) {
	t.Parallel()
	dsn := storagetest.NewDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	for _, r := range []storage.Role{{Name: "owner", Official: true, Permissions: []string{">"}}, {Name: rbac.GuestRole, Official: true, Permissions: []string{"*:read"}}} {
		if err := gw.UpsertRole(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := gw.PlatformGuest(ctx); !errors.Is(err, storage.ErrGuestUnavailable) {
		t.Fatalf("an install with no guest seeded: %v, want ErrGuestUnavailable", err)
	}
	for range 2 {
		if err := gw.EnsurePlatformGuest(ctx); err != nil {
			t.Fatalf("ensure the guest: %v", err)
		}
	}
	g, err := gw.PlatformGuest(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var roles []string
	for _, gr := range g.Grants {
		roles = append(roles, gr.Role)
		if gr.ScopeKind != "all" {
			t.Errorf("the guest's grant is scoped %s, want all", gr.ScopeKind)
		}
	}
	if g.Person == nil || g.Person.Username != "guest" || !g.Person.PlatformGuest || len(roles) != 1 || !rbac.GuestOnly(roles) {
		t.Fatalf("the platform guest = %+v roles %v, want the person guest, marked, one guest grant", g.Person, roles)
	}
	if has, err := gw.AnyPerson(ctx); err != nil || has {
		t.Fatalf("an install holding only the guest: AnyPerson %v %v, want false (still unbootstrapped)", has, err)
	}
	if st, err := gw.LabState(ctx); err != nil || st.HoldsData {
		t.Fatalf("an install holding only the guest: HoldsData %v %v, want false", st.HoldsData, err)
	}
	if on, err := gw.GuestEnabled(ctx); err != nil || on {
		t.Fatalf("guest sign-in by default: %v %v, want off", on, err)
	}
	if _, err := gw.MergePatchSettingBinding(ctx, "", "platform", "auth", map[string]any{"guest_enabled": true}); err != nil {
		t.Fatal(err)
	}
	if on, err := gw.GuestEnabled(ctx); err != nil || !on {
		t.Fatalf("guest sign-in turned on: %v %v, want on", on, err)
	}

	// No password signs the guest in, and wrong guesses lock nothing: even a
	// password an admin set on it is refused, since the guest signs in only
	// through guest sign-in.
	pw, _ := auth.HashPassword("anything-at-all")
	if ok, err := gw.SetPassword(ctx, "guest", pw); err != nil || !ok {
		t.Fatal(err)
	}
	for i := 0; i < 7; i++ {
		if _, err := gw.AuthenticatePassword(ctx, "guest", "wrong"); !errors.Is(err, storage.ErrBadCredentials) {
			t.Fatalf("wrong password %d as the guest: %v, want ErrBadCredentials", i+1, err)
		}
	}
	if _, err := gw.AuthenticatePassword(ctx, "guest", "anything-at-all"); !errors.Is(err, storage.ErrBadCredentials) {
		t.Fatalf("the guest's own password: %v, want ErrBadCredentials: the guest never signs in with a password", err)
	}
}

// A person named guest an install already has is its own: the seed leaves it
// alone and marks none, so guest sign-in has no guest to start a session for.
func TestThePlatformGuestLeavesAnInstallsOwnGuestAlone(t *testing.T) {
	t.Parallel()
	dsn := storagetest.NewDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	if err := gw.UpsertRole(ctx, storage.Role{Name: rbac.GuestRole, Official: true, Permissions: []string{"*:read"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreatePerson(ctx, "", storage.PersonSpec{Username: "guest"}, scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	if err := gw.EnsurePlatformGuest(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.PlatformGuest(ctx); !errors.Is(err, storage.ErrGuestUnavailable) {
		t.Fatalf("an install with its own guest: %v, want ErrGuestUnavailable", err)
	}
}
