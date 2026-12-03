package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// roleAddressServer is a seeded server, its DSN and an all-scope admin's
// token, for the grant role-reference tests (#1434).
func roleAddressServer(t *testing.T) (*apiClient, string, string) {
	t.Helper()
	ctx := context.Background()
	dsn := seededDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	_ = bootstrapOwnerTok(t, ctx, gw)
	srv := httptest.NewServer(api.NewHandler(gw))
	t.Cleanup(srv.Close)
	admin := userWithGrants(t, ctx, dsn, "role-admin", []grant{{role: "admin", scopeKind: "all"}})
	return &apiClient{t: t, ctx: ctx, base: srv.URL}, dsn, admin
}

func roleExec(t *testing.T, dsn, sql string, args ...any) string {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)
	var out string
	if err := conn.QueryRow(ctx, sql, args...).Scan(&out); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return out
}

// A role refuses ambiguity rather than shadow (the #318 ruling, ADR-0318): a
// grant naming a bare role that both local and builtin hold is a 409 naming both
// rows, on a user and on a group alike, never a grant of either. Naming the
// row exactly, by its uuid, grants it.
func TestAGrantNamingABareRoleBothNamespacesHoldIsAConflictNamingBoth(t *testing.T) {
	t.Parallel()
	c, dsn, admin := roleAddressServer(t)
	// The shadow arises as it does in the field: the operator's local role
	// first, then a release shipping builtin's own row of that name.
	localID := roleExec(t, dsn, `insert into role (name, namespace, official, permissions) values ('duty-viewer', 'local', false, '{}') returning id::text`)
	ogID := roleExec(t, dsn, `insert into role (name, namespace, official, permissions) values ('duty-viewer', 'builtin', true, '{}') returning id::text`)
	c.do(admin, http.MethodPost, "/users", map[string]string{"username": "dana", "password": "orange-boat-42x"}, http.StatusCreated)
	c.do(admin, http.MethodPost, "/user-groups", map[string]string{"name": "night-shift"}, http.StatusCreated)

	for _, path := range []string{"/users/dana/grants", "/user-groups/night-shift/grants"} {
		status, body := c.send(admin, http.MethodPost, path, map[string]any{"role": "duty-viewer", "scope_kind": "all"})
		if status != http.StatusConflict {
			t.Fatalf("POST %s naming bare duty-viewer = %d %s, want 409", path, status, body)
		}
		for _, want := range []string{"local/duty-viewer", "builtin/duty-viewer", ogID, localID} {
			if !strings.Contains(string(body), want) {
				t.Errorf("POST %s refusal %s does not name %q", path, body, want)
			}
		}
	}
	c.do(admin, http.MethodPost, "/users/dana/grants", map[string]any{"role": ogID, "scope_kind": "all"}, http.StatusCreated)
}

// The escalation guard measures the role a grant names however it is named: a
// role named by its uuid is held to the granter's cover exactly as by its name,
// so an admin cannot grant owner by owner's uuid (#1434 makes the uuid a
// first-class role reference).
func TestAGrantNamingARoleByUUIDIsHeldToTheGrantersCover(t *testing.T) {
	t.Parallel()
	c, dsn, admin := roleAddressServer(t)
	ownerID := roleExec(t, dsn, `select id::text from role where namespace = 'builtin' and name = 'owner'`)
	viewerID := roleExec(t, dsn, `select id::text from role where namespace = 'builtin' and name = 'viewer'`)
	c.do(admin, http.MethodPost, "/users", map[string]string{"username": "erin", "password": "orange-boat-42x"}, http.StatusCreated)
	c.do(admin, http.MethodPost, "/user-groups", map[string]string{"name": "day-shift"}, http.StatusCreated)
	for _, path := range []string{"/users/erin/grants", "/user-groups/day-shift/grants"} {
		c.do(admin, http.MethodPost, path, map[string]any{"role": "owner", "scope_kind": "all"}, http.StatusForbidden)
		c.do(admin, http.MethodPost, path, map[string]any{"role": ownerID, "scope_kind": "all"}, http.StatusForbidden)
		c.do(admin, http.MethodPost, path, map[string]any{"role": viewerID, "scope_kind": "all"}, http.StatusCreated)
	}
}
