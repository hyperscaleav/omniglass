package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestEndpointCreateRefusalDependsOnlyOnTheCallersReadScope is #3022 over
// HTTP: POST /endpoints answers a component outside the caller's component:read
// exactly as it answers one that does not exist (status and body), and a
// component the caller may read but not attach to with a 403 naming
// endpoint:create (the three-way split of ADR-1964).
func TestEndpointCreateRefusalDependsOnlyOnTheCallersReadScope(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := seededDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	srv := httptest.NewServer(api.NewHandler(gw))
	t.Cleanup(srv.Close)
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	owner := userWithGrants(t, ctx, dsn, "owner-all", []grant{{role: "owner", scopeKind: "all"}})
	for _, name := range []string{"comp-a", "comp-b"} {
		c.do(owner, http.MethodPost, "/components", map[string]any{"name": name, "product": "generic-device"}, http.StatusCreated)
	}
	onB := grant{role: "operator", scopeKind: "component", scopeID: entityID(t, c, owner, "/components", "comp-b")}
	scoped := userWithGrants(t, ctx, dsn, "op-b", []grant{onB})
	floored := userWithGrants(t, ctx, dsn, "op-b-floored", []grant{onB, {role: "viewer", scopeKind: "all"}})
	body := func(component string) map[string]any {
		return map[string]any{"transport": "http", "component": component, "params": map[string]any{"target": "127.0.0.1:1"}}
	}

	c.do(scoped, http.MethodGet, "/components/comp-a", nil, http.StatusNotFound)
	missing := c.do(scoped, http.MethodPost, "/endpoints", body("comp-nowhere"), http.StatusUnprocessableEntity)
	hidden := c.do(scoped, http.MethodPost, "/endpoints", body("comp-a"), http.StatusUnprocessableEntity)
	if string(hidden) != string(missing) {
		t.Errorf("a component outside read answers %s, a missing one %s: they must be one answer", hidden, missing)
	}

	c.do(floored, http.MethodGet, "/components/comp-a", nil, http.StatusOK)
	named := c.do(floored, http.MethodPost, "/endpoints", body("comp-a"), http.StatusForbidden)
	if !strings.Contains(string(named), "endpoint:create") {
		t.Errorf("a readable component outside create answers %s, want a 403 naming endpoint:create", named)
	}

	// Inside the create scope it is served, so each refusal above is the scope
	// boundary rather than a broken route.
	c.do(scoped, http.MethodPost, "/endpoints", body("comp-b"), http.StatusCreated)
}
