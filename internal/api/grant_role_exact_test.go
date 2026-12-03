package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// grantGuardServer is a seeded server and an all-scope admin's token, for the
// tests that the escalation guard measures the exact role a grant names.
func grantGuardServer(t *testing.T) (*apiClient, string, string) {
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

// roleRowID runs a single-value query against the test database: a role's
// uuid, read or inserted.
func roleRowID(t *testing.T, dsn, sql string) string {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)
	var out string
	if err := conn.QueryRow(ctx, sql).Scan(&out); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return out
}

// grantRoles reads the role names a user's stored grants carry.
func grantRoles(t *testing.T, body []byte) []string {
	t.Helper()
	var u struct {
		Grants []struct {
			Role string `json:"role"`
		} `json:"grants"`
	}
	if err := json.Unmarshal(body, &u); err != nil {
		t.Fatalf("decode user %s: %v", body, err)
	}
	out := make([]string, 0, len(u.Grants))
	for _, g := range u.Grants {
		out = append(out, g.Role)
	}
	return out
}

// The escalation guard measures the exact role a grant names, however it is
// named: a role named by its uuid is held to the granter's cover exactly as by
// its name, on a user grant and a group grant alike. A role the granter covers
// still grants by either form.
func TestAGrantNamingARoleByUUIDIsHeldToTheGrantersCover(t *testing.T) {
	t.Parallel()
	c, dsn, admin := grantGuardServer(t)
	ownerID := roleRowID(t, dsn, `select id::text from role where namespace = 'builtin' and name = 'owner'`)
	viewerID := roleRowID(t, dsn, `select id::text from role where namespace = 'builtin' and name = 'viewer'`)
	operatorID := roleRowID(t, dsn, `select id::text from role where namespace = 'builtin' and name = 'operator'`)
	c.do(admin, http.MethodPost, "/users", map[string]string{"username": "erin", "password": "orange-boat-42x"}, http.StatusCreated)
	c.do(admin, http.MethodPost, "/user-groups", map[string]string{"name": "day-shift"}, http.StatusCreated)

	for _, path := range []string{"/users/erin/grants", "/user-groups/day-shift/grants"} {
		c.do(admin, http.MethodPost, path, map[string]any{"role": "owner", "scope_kind": "all"}, http.StatusForbidden)
		c.do(admin, http.MethodPost, path, map[string]any{"role": ownerID, "scope_kind": "all"}, http.StatusForbidden)
		c.do(admin, http.MethodPost, path, map[string]any{"role": "viewer", "scope_kind": "all"}, http.StatusCreated)
		c.do(admin, http.MethodPost, path, map[string]any{"role": operatorID, "scope_kind": "all"}, http.StatusCreated)
	}

	// A grant by uuid stores the role the guard measured.
	c.do(admin, http.MethodPost, "/users", map[string]string{"username": "fran", "password": "orange-boat-42x"}, http.StatusCreated)
	c.do(admin, http.MethodPost, "/users/fran/grants", map[string]any{"role": viewerID, "scope_kind": "all"}, http.StatusCreated)
	if got := grantRoles(t, c.do(admin, http.MethodGet, "/users/fran", nil, http.StatusOK)); len(got) != 1 || got[0] != "viewer" {
		t.Fatalf("a grant naming viewer by uuid stored roles %v, want [viewer]", got)
	}
	// A uuid or a name naming no role is an unknown role, never measured as a
	// role that confers nothing.
	for _, ref := range []string{"00000000-0000-4000-8000-000000000000", "no-such-role"} {
		c.do(admin, http.MethodPost, "/users/erin/grants", map[string]any{"role": ref, "scope_kind": "all"}, http.StatusUnprocessableEntity)
		c.do(admin, http.MethodPost, "/user-groups/day-shift/grants", map[string]any{"role": ref, "scope_kind": "all"}, http.StatusUnprocessableEntity)
	}
}

// A uuid is its exact row even where its bare name is one both the operator's
// local and the platform's builtin namespace hold, a name no bare reference
// reaches: the guard measures the row the uuid names, so the wider of the two
// is still held to the granter's cover and the narrower still grants.
func TestAGrantNamingAShadowedRoleByUUIDIsHeldToTheGrantersCover(t *testing.T) {
	t.Parallel()
	c, dsn, admin := grantGuardServer(t)
	// The shadow arises as it does in the field: the operator's local row
	// first, then a release shipping builtin's own row of that name.
	wideID := roleRowID(t, dsn, `insert into role (name, namespace, official, permissions) values ('duty-lead', 'local', false, '{>}') returning id::text`)
	narrowID := roleRowID(t, dsn, `insert into role (name, namespace, official, permissions) values ('duty-lead', 'builtin', true, '{component:read}') returning id::text`)
	c.do(admin, http.MethodPost, "/users", map[string]string{"username": "gale", "password": "orange-boat-42x"}, http.StatusCreated)
	c.do(admin, http.MethodPost, "/user-groups", map[string]string{"name": "swing-shift"}, http.StatusCreated)

	for _, path := range []string{"/users/gale/grants", "/user-groups/swing-shift/grants"} {
		c.do(admin, http.MethodPost, path, map[string]any{"role": wideID, "scope_kind": "all"}, http.StatusForbidden)
		c.do(admin, http.MethodPost, path, map[string]any{"role": narrowID, "scope_kind": "all"}, http.StatusCreated)
	}
}
