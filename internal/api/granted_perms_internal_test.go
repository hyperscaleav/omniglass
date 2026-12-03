package api

import (
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/rbac"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// grantedPerms measures the exact row a grant names: by name the row the name
// reaches, by uuid that row whatever its name reaches, its inherited roles
// resolved by name; and a ref naming no row is not found, never the empty set.
func TestGrantedPermsMeasuresTheExactRow(t *testing.T) {
	t.Parallel()
	const (
		ownerID    = "00000000-0000-4000-8000-000000000001"
		viewerID   = "00000000-0000-4000-8000-000000000002"
		wideID     = "00000000-0000-4000-8000-000000000003"
		narrowID   = "00000000-0000-4000-8000-000000000004"
		operatorID = "00000000-0000-4000-8000-000000000005"
	)
	roles := []storage.Role{
		{ID: ownerID, Namespace: storage.NamespaceBuiltin, Name: "owner", Permissions: []string{">"}},
		{ID: viewerID, Namespace: storage.NamespaceBuiltin, Name: "viewer", Permissions: []string{"*:read"}},
		{ID: operatorID, Namespace: storage.NamespaceBuiltin, Name: "operator", Permissions: []string{"component:update"}, Inherits: []string{"viewer"}},
		{ID: wideID, Namespace: storage.NamespaceLocal, Name: "duty-lead", Permissions: []string{">"}},
		{ID: narrowID, Namespace: storage.NamespaceBuiltin, Name: "duty-lead", Permissions: []string{"component:read"}},
	}
	idx := rbac.NewRoleIndex(nil)
	for _, r := range storage.RolesInEffect(roles) {
		idx[r.Name] = rbac.Role{ID: r.Name, Permissions: r.Permissions, Inherits: r.Inherits}
	}

	cases := []struct {
		ref   string
		found bool
		want  []string
	}{
		{ref: "owner", found: true, want: []string{">"}},
		{ref: ownerID, found: true, want: []string{">"}},
		{ref: viewerID, found: true, want: []string{"*:read"}},
		{ref: operatorID, found: true, want: []string{"*:read", "component:update"}},
		{ref: wideID, found: true, want: []string{">"}},
		{ref: narrowID, found: true, want: []string{"component:read"}},
		{ref: "duty-lead"},
		{ref: "no-such-role"},
		{ref: "00000000-0000-4000-8000-0000000000ff"},
	}
	for _, tc := range cases {
		perms, found := grantedPerms(idx, roles, tc.ref)
		if found != tc.found {
			t.Fatalf("grantedPerms(%q) found = %v, want %v", tc.ref, found, tc.found)
		}
		if !found {
			continue
		}
		got := perms.Strings()
		slices.Sort(got)
		if !slices.Equal(got, tc.want) {
			t.Errorf("grantedPerms(%q) = %v, want %v", tc.ref, got, tc.want)
		}
	}
}
