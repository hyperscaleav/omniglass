package api_test

import (
	"sort"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/rbac"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The guest role is viewer's reads and nothing else (#3226), checked over the
// whole permission catalog: every permission a route enforces, as the
// generated spec publishes it (the primary, platform and conditional stamps).
// For each one, guest holds it exactly when it is a read (the action token is
// `read`) that viewer holds. So a write added to viewer, or to guest, fails
// here naming it, and so does a read viewer gains that guest does not: the
// role cannot drift from its definition as routes and roles grow, because the
// catalog is generated from the routes, not listed by hand.
func TestGuestHoldsEveryReadAViewerHoldsAndNoWrite(t *testing.T) {
	t.Parallel()
	var rr []rbac.Role
	found := false
	for _, r := range seed.SeededRoles() {
		rr = append(rr, rbac.Role{ID: r.ID, Permissions: r.Permissions, Inherits: r.Inherits})
		if r.ID == rbac.GuestRole {
			found = true
			if len(r.Inherits) != 0 {
				t.Errorf("guest inherits %v; it must inherit nothing, so a write added to a parent never reaches it", r.Inherits)
			}
		}
	}
	if !found {
		t.Fatalf("roles.yaml seeds no %q role", rbac.GuestRole)
	}
	idx := rbac.NewRoleIndex(rr)
	guest := idx.Flatten([]string{rbac.GuestRole})
	viewer := idx.Flatten([]string{"viewer"})

	catalog := map[string]bool{}
	for _, op := range operations(t, storage.UnimplementedGateway{}) {
		for _, p := range []string{op.perm, op.platformPerm, op.condPerm} {
			if p != "" {
				catalog[p] = true
			}
		}
	}
	if len(catalog) < 50 {
		t.Fatalf("the permission catalog holds %d permissions; the spec did not parse as expected", len(catalog))
	}
	perms := make([]string, 0, len(catalog))
	for p := range catalog {
		perms = append(perms, p)
	}
	sort.Strings(perms)
	reads := 0
	for _, p := range perms {
		tokens := strings.Split(p, ":")
		want := tokens[1] == "read" && viewer.Allows(tokens...)
		if want {
			reads++
		}
		if got := guest.Allows(tokens...); got != want {
			if want {
				t.Errorf("guest does not hold %s, a read viewer holds: add it to the guest role in internal/seed/roles.yaml", p)
			} else {
				t.Errorf("guest holds %s, which is not one of viewer's reads: guest writes nothing", p)
			}
		}
	}
	if reads == 0 {
		t.Fatal("no permission in the catalog is a read viewer holds; the check proves nothing")
	}
}
