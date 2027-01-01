package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/jackc/pgx/v5"
)

// TestRowActionsAPI proves the read side computes per-row `actions` from the same
// per-action scope the gateway enforces: a viewer sees rows but no write actions,
// an owner gets every action on every row, and an exclude_root deploy grant gets
// create on the root (placement) but only create+update on descendants, never on
// the root itself. This is what lets the console hide the buttons the server would
// reject. Skipped under -short.
func TestRowActionsAPI(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	ownerTok := userWithGrants(t, ctx, dsn, "owner-all", []grant{{role: "owner", scopeKind: "all"}})
	body := func(name, parent string) map[string]any {
		// A child needs a type placement-compatible with a campus parent
		// (allowed_parent_types constrains same-type nesting); campus at root,
		// building under it, since only the tree shape matters here.
		lt := "campus"
		if parent != "" {
			lt = "building"
		}
		b := map[string]any{"name": name, "location_type": lt}
		if parent != "" {
			b["parent"] = parent
		}
		return b
	}
	c.do(ownerTok, "POST", "/locations", body("root", ""), http.StatusCreated)
	c.do(ownerTok, "POST", "/locations", body("child", "root"), http.StatusCreated)
	c.do(ownerTok, "POST", "/locations", body("other", ""), http.StatusCreated)
	rootID := entityID(t, c, ownerTok, "/locations", "root")

	listActions := func(tok string) map[string][]string {
		_, b := c.send(tok, "GET", "/locations", nil)
		var env struct {
			Locations []struct {
				Name    string   `json:"name"`
				Actions []string `json:"actions"`
			} `json:"locations"`
		}
		if err := json.Unmarshal(b, &env); err != nil {
			t.Fatalf("decode locations: %v (%s)", err, b)
		}
		m := make(map[string][]string, len(env.Locations))
		for _, l := range env.Locations {
			m[l.Name] = l.Actions
		}
		return m
	}

	// Owner: every row, every action.
	oa := listActions(ownerTok)
	if len(oa) != 3 {
		t.Fatalf("owner should see 3 rows, got %v", oa)
	}
	for name, acts := range oa {
		if !reflect.DeepEqual(acts, []string{"create", "update", "delete"}) {
			t.Fatalf("owner %s actions = %v, want all three", name, acts)
		}
	}

	// Viewer@all: sees every row, but no write actions (read-only).
	viewerTok := userWithGrants(t, ctx, dsn, "viewer-all", []grant{{role: "viewer", scopeKind: "all"}})
	va := listActions(viewerTok)
	if len(va) != 3 {
		t.Fatalf("viewer should see 3 rows, got %v", va)
	}
	for name, acts := range va {
		if len(acts) != 0 {
			t.Fatalf("viewer %s should have no actions, got %v", name, acts)
		}
	}

	// Deploy @ root with subtree_excl_root: root gets create only (placement keeps
	// the root, but update/delete exclude it, and deploy has no delete); the child
	// gets create+update; "other" is out of scope entirely.
	deployTok := userWithGrants(t, ctx, dsn, "integrator",
		[]grant{{role: "deploy", scopeKind: "location", scopeID: rootID, scopeOp: "subtree_excl_root"}})
	da := listActions(deployTok)
	if _, ok := da["other"]; ok {
		t.Fatalf("deploy should not see 'other', got %v", da)
	}
	if !reflect.DeepEqual(da["root"], []string{"create"}) {
		t.Fatalf("deploy root actions = %v, want [create] (placement only, root not modifiable)", da["root"])
	}
	if !reflect.DeepEqual(da["child"], []string{"create", "update"}) {
		t.Fatalf("deploy child actions = %v, want [create update] (no delete in the role)", da["child"])
	}
}

// A system's row says move where the caller holds system:move, which the move
// route asks for and update does not give (#4569).
func TestASystemRowSaysWhereItMayBeMoved(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := seededDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	// The server reads the roles when it is built, so they go in first.
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)
	for name, perms := range map[string][]string{"row-mover": {"system:read,move"}, "row-updater": {"system:read,update"}} {
		if _, err := conn.Exec(ctx, `insert into role (name, official, permissions, inherits) values ($1, false, $2, '{}')`, name, perms); err != nil {
			t.Fatalf("insert role %s: %v", name, err)
		}
	}
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	ownerTok := userWithGrants(t, ctx, dsn, "owner-move", []grant{{role: "owner", scopeKind: "all"}})
	c.do(ownerTok, "POST", "/systems", map[string]any{"name": "hall"}, http.StatusCreated)
	actions := func(tok, name string) []string {
		t.Helper()
		_, b := c.send(tok, "GET", "/systems", nil)
		var env struct {
			Systems []struct {
				Name    string   `json:"name"`
				Actions []string `json:"actions"`
			} `json:"systems"`
		}
		if err := json.Unmarshal(b, &env); err != nil {
			t.Fatalf("list systems: %v (%s)", err, b)
		}
		for _, s := range env.Systems {
			if s.Name == name {
				return s.Actions
			}
		}
		t.Fatalf("no %s in %s", name, b)
		return nil
	}
	if got := actions(ownerTok, "hall"); !slices.Contains(got, "move") {
		t.Errorf("owner actions = %v, want move among them", got)
	}
	// Move on one system and only update on another: each row says its own.
	c.do(ownerTok, "POST", "/systems", map[string]any{"name": "booth"}, http.StatusCreated)
	tok := userWithGrants(t, ctx, dsn, "split", []grant{
		{role: "row-mover", scopeKind: "system", scopeID: entityID(t, c, ownerTok, "/systems", "hall")},
		{role: "row-updater", scopeKind: "system", scopeID: entityID(t, c, ownerTok, "/systems", "booth")},
	})
	if got := actions(tok, "hall"); !reflect.DeepEqual(got, []string{"move"}) {
		t.Errorf("hall actions = %v, want move alone", got)
	}
	if got := actions(tok, "booth"); !reflect.DeepEqual(got, []string{"update"}) {
		t.Errorf("booth actions = %v, want update and no move", got)
	}
}
