package api_test

import (
	"net/http"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/rbac"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// platform:read is the permission for every platform read (#3281): the
// Platform health page's read and the capacity routes. It is a sensitive
// resource, so the viewer floor's *:read never reaches it; only admin
// (platform:*) and owner (>) hold it.
func TestPlatformReadIsInTheCatalogAndHeldByAdminAndOwnerOnly(t *testing.T) {
	t.Parallel()
	catalog := map[string]bool{}
	for _, op := range operations(t, storage.UnimplementedGateway{}) {
		if op.perm != "" {
			catalog[op.perm] = true
		}
	}
	if !catalog["platform:read"] {
		t.Fatal("platform:read is not in the permission catalog: no route is gated by it")
	}
	var rr []rbac.Role
	for _, r := range seed.SeededRoles() {
		rr = append(rr, rbac.Role{ID: r.ID, Permissions: r.Permissions, Inherits: r.Inherits})
	}
	idx := rbac.NewRoleIndex(rr)
	for role, want := range map[string]bool{"owner": true, "admin": true, "operator": false, "deploy": false, "viewer": false, "guest": false} {
		if got := idx.Flatten([]string{role}).Allows("platform", "read"); got != want {
			t.Errorf("role %s holds platform:read = %v, want %v", role, got, want)
		}
	}
}

// TestPlatformReadsRefuseAnOutpostReaderAndServeAnAdmin: each platform read
// is a 403 to a holder of outpost:read (the old gate) without platform:read,
// and a 200 to an admin.
func TestPlatformReadsRefuseAnOutpostReaderAndServeAnAdmin(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	r := newPlatformViewRig(t)
	viewer := setupAllViewer(t, r.ctx, r.dsn, "platform-read-viewer")
	outpostReader := userWithGrants(t, r.ctx, r.dsn, "platform-read-outpost", []grant{{role: "outpost-only", scopeKind: "all"}})
	admin := userWithGrants(t, r.ctx, r.dsn, "platform-read-admin", []grant{{role: "admin", scopeKind: "all"}})
	routes := []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/views/platform", nil},
		{http.MethodGet, "/platform/capacity", nil},
		{http.MethodPost, "/platform/capacity:size", map[string]any{}},
	}
	for _, rt := range routes {
		for _, tok := range []string{viewer, outpostReader} {
			r.c.do(tok, rt.method, rt.path, rt.body, http.StatusForbidden)
		}
		r.c.do(admin, rt.method, rt.path, rt.body, http.StatusOK)
	}
}
