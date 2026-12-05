package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestVendorsAPI drives the vendor catalog over HTTP: a
// viewer reads the seeded official rows under the vendor:read floor but cannot
// create, an admin (owner) creates a custom row, an official row is
// read-only (422 on patch), and the admin deletes the custom row. Vendor is a flat
// catalog, so the vendor:* permission is wired exactly like type:*.
func TestVendorsAPI(t *testing.T) {
	t.Parallel()
	dsn := labSeededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	ownerTok := bootstrapOwnerTok(t, ctx, gw)

	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	// A plain viewer (read everywhere, write nothing) reads the seeded
	// official makes via the vendor:read floor (*:read).
	viewerTok := userWithGrants(t, ctx, dsn, "make-viewer", []grant{{role: "viewer", scopeKind: "all"}})
	out := c.do(viewerTok, http.MethodGet, "/vendors", nil, http.StatusOK)
	var listed struct {
		Vendors []struct {
			ID       string `json:"id"`
			Official bool   `json:"official"`
		} `json:"vendors"`
	}
	if err := json.Unmarshal(out, &listed); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(listed.Vendors) == 0 {
		t.Fatalf("vendors empty, want seeded rows")
	}

	// The viewer cannot create (403, capability fast-reject).
	c.do(viewerTok, http.MethodPost, "/vendors",
		map[string]any{"name": "nope", "label": "Nope"}, http.StatusForbidden)

	// Admin (owner) creates a custom make.
	var created struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Official bool   `json:"official"`
	}
	if err := json.Unmarshal(c.do(ownerTok, http.MethodPost, "/vendors",
		map[string]any{"name": "acme", "label": "Acme"}, http.StatusCreated), &created); err != nil {
		t.Fatalf("decode create: %v", err)
	}
	// The body carries BOTH: the uuid that survives a rename and the handle an
	// operator typed.
	if created.Name != "acme" || created.Official {
		t.Fatalf("created = %+v, want name=acme official=false", created)
	}
	if !strings.Contains(created.ID, "-") || created.ID == "acme" {
		t.Fatalf("created id = %q, want a uuid distinct from the handle", created.ID)
	}

	// Duplicate id is a 409, exercising the shared mapTypeErr ErrTypeExists branch.
	c.do(ownerTok, http.MethodPost, "/vendors",
		map[string]any{"name": "acme", "label": "Dup"}, http.StatusConflict)

	// The custom row is fully mutable.
	c.do(ownerTok, http.MethodPatch, "/vendors/local/acme",
		map[string]any{"label": "Acme Corp"}, http.StatusOK)
	c.do(ownerTok, http.MethodGet, "/vendors/local/acme", nil, http.StatusOK)

	// A non-http(s) website scheme is refused server-side (defense-in-depth
	// against a stored javascript:/data: href reaching a non-browser caller
	// that bypasses the client's own scheme check), on both create and update.
	// A normal https:// website succeeds.
	c.do(ownerTok, http.MethodPost, "/vendors",
		map[string]any{"name": "evil", "label": "Evil", "website": "javascript:alert(1)"}, http.StatusUnprocessableEntity)
	c.do(ownerTok, http.MethodPost, "/vendors",
		map[string]any{"name": "acme2", "label": "Acme 2", "website": "https://acme.example"}, http.StatusCreated)
	c.do(ownerTok, http.MethodPatch, "/vendors/local/acme",
		map[string]any{"website": "javascript:alert(1)"}, http.StatusUnprocessableEntity)
	c.do(ownerTok, http.MethodPatch, "/vendors/local/acme",
		map[string]any{"website": "https://acme.example"}, http.StatusOK)
	c.do(ownerTok, http.MethodDelete, "/vendors/local/acme2", nil, http.StatusNoContent)

	// The seeded official row (omniglass) is read-only: 422 on patch and delete.
	c.do(ownerTok, http.MethodPatch, "/vendors/builtin/omniglass",
		map[string]any{"label": "X"}, http.StatusUnprocessableEntity)
	c.do(ownerTok, http.MethodDelete, "/vendors/builtin/omniglass", nil, http.StatusUnprocessableEntity)

	// Admin deletes the custom row.
	c.do(ownerTok, http.MethodDelete, "/vendors/local/acme", nil, http.StatusNoContent)
	c.do(ownerTok, http.MethodGet, "/vendors/local/acme", nil, http.StatusNotFound)

	// Unknown id is a 404.
	c.do(ownerTok, http.MethodDelete, "/vendors/local/nope", nil, http.StatusNotFound)
}
