package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestUserLifecycleAPI drives the removal vocabulary on users (ADR-2916)
// against the real binary: DELETE soft-deletes, :undelete brings a user back,
// :purge removes a soft-deleted one permanently. It holds the capability split
// (an operator can do none of it, an admin all of it, purge is
// admin-sensitive), the delete-before-purge gate, the soft-delete visibility
// (a deleted user leaves the directory but is still gettable by id and listed
// with include_archived), and the audit rows each step writes. Skipped under
// -short.
func TestUserLifecycleAPI(t *testing.T) {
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

	ownerTok := userWithGrants(t, ctx, dsn, "owner-all", []grant{{role: "owner", scopeKind: "all"}})
	adminTok := userWithGrants(t, ctx, dsn, "admin-all", []grant{{role: "admin", scopeKind: "all"}})
	opTok := userWithGrants(t, ctx, dsn, "op-all", []grant{{role: "operator", scopeKind: "all"}})
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	newID := func(tok, username string) string {
		body := c.do(tok, "POST", "/users", map[string]string{"username": username}, http.StatusCreated)
		var made struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(body, &made); err != nil || made.ID == "" {
			t.Fatalf("create %s: %v (%s)", username, err, body)
		}
		return made.ID
	}
	audits := func(id, verb string) int {
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		defer conn.Close(ctx)
		var n int
		if err := conn.QueryRow(ctx, `select count(*) from audit_log where resource = 'user' and resource_id = $1 and verb = $2`, id, verb).Scan(&n); err != nil {
			t.Fatalf("count audit: %v", err)
		}
		return n
	}
	alice := newID(ownerTok, "alice")
	bob := newID(ownerTok, "bob")

	// Capability: an operator (no user:archive, no user:purge:admin) is
	// refused every removal.
	c.do(opTok, "DELETE", "/users/"+alice, nil, http.StatusForbidden)
	c.do(opTok, "POST", "/users/"+alice+":undelete", nil, http.StatusForbidden)
	c.do(opTok, "POST", "/users/"+bob+":purge", nil, http.StatusForbidden)

	// Purge is gated on the soft delete: bob is live, so an admin's purge is a 409.
	c.do(adminTok, "POST", "/users/"+bob+":purge", nil, http.StatusConflict)

	// Admin deletes alice: she leaves the directory but is still gettable by id,
	// carrying archived_at and inactive, and include_archived lists her.
	c.do(adminTok, "DELETE", "/users/"+alice, nil, http.StatusNoContent)
	if _, body := c.send(ownerTok, "GET", "/users", nil); bytes.Contains(body, []byte(`"alice"`)) {
		t.Fatalf("deleted alice should be hidden from the directory: %s", body)
	}
	if _, body := c.send(ownerTok, "GET", "/users?include_archived=true", nil); !bytes.Contains(body, []byte(`"alice"`)) {
		t.Fatalf("deleted alice should list with include_archived: %s", body)
	}
	code, body := c.send(ownerTok, "GET", "/users/"+alice, nil)
	var got struct {
		Active     bool    `json:"active"`
		ArchivedAt *string `json:"archived_at"`
	}
	if err := json.Unmarshal(body, &got); code != 200 || err != nil || got.ArchivedAt == nil || got.Active {
		t.Fatalf("get deleted alice: code %d body %s, want archived_at set and inactive", code, body)
	}
	if n := audits(alice, "archive"); n != 1 {
		t.Fatalf("audit rows for the delete = %d, want 1", n)
	}

	// Undelete returns her to the directory, active again.
	c.do(adminTok, "POST", "/users/"+alice+":undelete", nil, http.StatusNoContent)
	if _, body := c.send(ownerTok, "GET", "/users", nil); !bytes.Contains(body, []byte(`"alice"`)) {
		t.Fatalf("undeleted alice should be back in the directory: %s", body)
	}
	if n := audits(alice, "restore"); n != 1 {
		t.Fatalf("audit rows for the undelete = %d, want 1", n)
	}

	// Admin deletes then purges alice: gone, a get is a 404.
	c.do(adminTok, "DELETE", "/users/"+alice, nil, http.StatusNoContent)
	c.do(adminTok, "POST", "/users/"+alice+":purge", nil, http.StatusNoContent)
	if code, _ := c.send(ownerTok, "GET", "/users/"+alice, nil); code != http.StatusNotFound {
		t.Fatalf("purged alice: want 404, got %d", code)
	}
	if n := audits(alice, "purge"); n != 1 {
		t.Fatalf("audit rows for the purge = %d, want 1", n)
	}
}

// TestUserArchiveRestoreAliasesStillWork holds the compatibility promise of
// #2916: the released :archive and :restore keep working, with the same gate,
// as deprecated aliases of DELETE and :undelete. Skipped under -short.
func TestUserArchiveRestoreAliasesStillWork(t *testing.T) {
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

	ownerTok := userWithGrants(t, ctx, dsn, "owner-all", []grant{{role: "owner", scopeKind: "all"}})
	opTok := userWithGrants(t, ctx, dsn, "op-all", []grant{{role: "operator", scopeKind: "all"}})
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	c.do(ownerTok, "POST", "/users", map[string]string{"username": "carol"}, http.StatusCreated)

	c.do(opTok, "POST", "/users/carol:archive", nil, http.StatusForbidden)
	c.do(ownerTok, "POST", "/users/carol:archive", nil, http.StatusNoContent)
	if _, body := c.send(ownerTok, "GET", "/users", nil); bytes.Contains(body, []byte(`"carol"`)) {
		t.Fatalf("archived carol should be hidden from the directory: %s", body)
	}
	c.do(opTok, "POST", "/users/carol:restore", nil, http.StatusForbidden)
	c.do(ownerTok, "POST", "/users/carol:restore", nil, http.StatusNoContent)
	if _, body := c.send(ownerTok, "GET", "/users", nil); !bytes.Contains(body, []byte(`"carol"`)) {
		t.Fatalf("restored carol should be back in the directory: %s", body)
	}
}
