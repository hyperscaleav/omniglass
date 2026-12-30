package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/jackc/pgx/v5"
)

// TestLocationAPI drives the location surface over HTTP as the user would: an
// owner builds a tree and runs full CRUD, and a location-scoped viewer sees only
// its subtree, gets a non-disclosing 404 outside it, and is forbidden a write.
// The fine-grained scope-403 backstop (readable but outside the action scope) is
// proven at the gateway in TestLocationScopeCRUD; here the viewer's write 403 is
// the capability fast-reject. Skipped under -short.
func TestLocationAPI(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()

	ownerTok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatalf("mint owner: %v", err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}

	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	// Owner builds the tree: hq (campus) > hq-b1 (building) > hq-r1 (room); lab.
	c.create(ownerTok, locReq{Name: "hq", LocationType: "campus"}, http.StatusCreated)
	c.create(ownerTok, locReq{Name: "hq-b1", LocationType: "building", Parent: ptr("hq")}, http.StatusCreated)
	c.create(ownerTok, locReq{Name: "hq-r1", LocationType: "room", Parent: ptr("hq-b1")}, http.StatusCreated)
	c.create(ownerTok, locReq{Name: "lab", LocationType: "campus"}, http.StatusCreated)

	// A root creation by the owner works; an unknown type is a 422.
	c.create(ownerTok, locReq{Name: "bad", LocationType: "galaxy"}, http.StatusUnprocessableEntity)

	// Owner sees all four.
	if got := c.list(ownerTok); len(got) != 4 {
		t.Fatalf("owner list = %d, want 4", len(got))
	}

	// A viewer scoped to hq: reads only the hq subtree.
	hqID := c.list(ownerTok)[mustIndex(t, c.list(ownerTok), "hq")].ID
	viewerTok := setupScopedViewer(t, ctx, dsn, "viewer-hq", "viewer", "location", hqID)

	got := c.list(viewerTok)
	if len(got) != 3 {
		t.Fatalf("viewer-hq list = %d, want 3 (hq subtree)", len(got))
	}
	for _, l := range got {
		if l.Name == "lab" {
			t.Fatal("viewer-hq leaked lab")
		}
	}

	// Non-disclosing 404 for a location outside the read scope; 200 inside it.
	c.get(viewerTok, "lab", http.StatusNotFound)
	c.get(viewerTok, "hq-b1", http.StatusOK)

	// The viewer cannot write: PATCH is a 403 at the capability fast-reject.
	c.patch(viewerTok, "hq-b1", patchReq{Label: ptr("nope")}, http.StatusForbidden)

	// Owner full CRUD: patch, then delete-occupied 409, then leaf delete, then 404.
	c.patch(ownerTok, "hq-b1", patchReq{Label: ptr("Building One")}, http.StatusOK)
	if l := c.getBody(ownerTok, "hq-b1"); l.Label != "Building One" {
		t.Errorf("patched label = %q, want Building One", l.Label)
	}
	c.delete(ownerTok, "hq", http.StatusConflict) // has children
	c.delete(ownerTok, "hq-r1", http.StatusNoContent)
	c.get(ownerTok, "hq-r1", http.StatusNotFound)
}

// TestLocationRenameAndCheckName drives the :rename custom method and the
// collection-level :checkName advisory over HTTP: checkName reports valid +
// available (against the root bucket here), :rename moves the name, a rename onto a taken name is a
// 409, and a bad slug is rejected at the edge by the Huma pattern (422). Skipped
// under -short.
func TestLocationRenameAndCheckName(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()

	ownerTok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatalf("mint owner: %v", err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}

	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	// Seed a location.
	c.do(ownerTok, http.MethodPost, "/locations", map[string]any{"name": "hq-one", "location_type": "campus"}, http.StatusCreated)

	type nameCheck struct {
		Valid     bool   `json:"valid"`
		Available bool   `json:"available"`
		Reason    string `json:"reason"`
	}
	check := func(name string) nameCheck {
		out := c.do(ownerTok, http.MethodPost, "/locations:checkName", map[string]any{"name": name}, http.StatusOK)
		var nc nameCheck
		if err := json.Unmarshal(out, &nc); err != nil {
			t.Fatalf("decode checkName: %v", err)
		}
		return nc
	}

	// checkName: taken.
	if nc := check("hq-one"); !nc.Valid || nc.Available {
		t.Fatalf("checkName(hq-one) = %+v, want valid=true available=false", nc)
	}
	// checkName: available.
	if nc := check("hq-free"); !nc.Valid || !nc.Available {
		t.Fatalf("checkName(hq-free) = %+v, want valid=true available=true", nc)
	}
	// checkName: bad format -> valid:false, still 200.
	if nc := check("Bad Name"); nc.Valid {
		t.Fatalf("checkName(Bad Name) = %+v, want valid=false", nc)
	}

	// Rename via the custom method. It is not a PATCH: a rename breaks stored
	// external references, so it is an explicit act with its own permission.
	out := c.do(ownerTok, http.MethodPost, "/locations/hq-one:rename", map[string]any{"name": "hq-renamed"}, http.StatusOK)
	var renamed struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(out, &renamed); err != nil {
		t.Fatalf("decode rename: %v", err)
	}
	if renamed.Name != "hq-renamed" {
		t.Fatalf("name = %q, want hq-renamed", renamed.Name)
	}

	// Afterwards the location answers to the new name and to its uuid, and the old
	// name is gone.
	c.do(ownerTok, http.MethodGet, "/locations/hq-renamed", nil, http.StatusOK)
	c.do(ownerTok, http.MethodGet, "/locations/"+renamed.ID, nil, http.StatusOK)
	c.do(ownerTok, http.MethodGet, "/locations/hq-one", nil, http.StatusNotFound)

	// The name is no longer patchable: two ways to rename is what this method removed.
	c.do(ownerTok, http.MethodPatch, "/locations/hq-renamed", map[string]any{"name": "hq-sneaky"}, http.StatusUnprocessableEntity)

	// Dup rename -> 409.
	c.do(ownerTok, http.MethodPost, "/locations", map[string]any{"name": "hq-two", "location_type": "campus"}, http.StatusCreated)
	c.do(ownerTok, http.MethodPost, "/locations/hq-two:rename", map[string]any{"name": "hq-renamed"}, http.StatusConflict)

	// Bad format -> 422 (Huma pattern rejects at the edge).
	c.do(ownerTok, http.MethodPost, "/locations/hq-two:rename", map[string]any{"name": "Bad Name"}, http.StatusUnprocessableEntity)

	// A uuid-shaped name passes the slug pattern and is refused by the gateway, so
	// the name and the id can never be the same shape.
	c.do(ownerTok, http.MethodPost, "/locations/hq-two:rename",
		map[string]any{"name": "019f8754-461f-7b82-b5f2-fc4bbe1c3765"}, http.StatusUnprocessableEntity)

	// Create-tightening: a bad name is rejected at create too, not just rename.
	c.do(ownerTok, http.MethodPost, "/locations", map[string]any{"name": "Bad Name", "location_type": "campus"}, http.StatusUnprocessableEntity)
}

// TestLocationCheckNameIsScopedToPlacement drives the #627 fix over HTTP:
// checkName now reports availability against the SAME placement bucket a
// create would land in, named by the Parent field, not a single global fact.
// A name taken under one parent is reported free under another (the exact
// false-positive that used to block a legal create). The availability stays
// blind to the caller's OWN grant scope, because it predicts a constraint that
// is, but the parent that names the bucket resolves within the caller's
// location:read (#3008): a parent it cannot GET answers exactly what a parent
// that does not exist answers. Skipped under -short.
func TestLocationCheckNameIsScopedToPlacement(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()

	ownerTok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatalf("mint owner: %v", err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}

	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	// Two root locations, and a "room-1" child under scope-hq only.
	var hq struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(c.do(ownerTok, http.MethodPost, "/locations", map[string]any{"name": "scope-hq", "location_type": "campus"}, http.StatusCreated), &hq); err != nil {
		t.Fatalf("decode create: %v", err)
	}
	c.do(ownerTok, http.MethodPost, "/locations", map[string]any{"name": "scope-lab", "location_type": "campus"}, http.StatusCreated)
	c.do(ownerTok, http.MethodPost, "/locations", map[string]any{"name": "room-1", "location_type": "room", "parent": "scope-hq"}, http.StatusCreated)
	c.do(ownerTok, http.MethodPost, "/locations", map[string]any{"name": "wing", "location_type": "building", "parent": "scope-hq"}, http.StatusCreated)

	// A deploy user (location:update) scoped ONLY to scope-hq.
	deployTok := setupScopedViewer(t, ctx, dsn, "deploy-hq", "deploy", "location", hq.ID)
	// It cannot read scope-lab (out of scope -> non-disclosing 404).
	c.do(deployTok, http.MethodGet, "/locations/scope-lab", nil, http.StatusNotFound)

	check := func(body map[string]any) (valid, available bool) {
		out := c.do(deployTok, http.MethodPost, "/locations:checkName", body, http.StatusOK)
		var nc struct {
			Valid     bool `json:"valid"`
			Available bool `json:"available"`
		}
		if err := json.Unmarshal(out, &nc); err != nil {
			t.Fatalf("decode checkName: %v", err)
		}
		return nc.Valid, nc.Available
	}

	// room-1 is taken under scope-hq, the same placement it was created at.
	if valid, available := check(map[string]any{"name": "room-1", "parent": "scope-hq"}); !valid || available {
		t.Fatalf("checkName(room-1, parent=scope-hq) = valid=%v available=%v, want true,false", valid, available)
	}
	// The identical name is FREE under wing: this is the false positive #627
	// fixes, a name taken in one bucket reported free in another.
	if valid, available := check(map[string]any{"name": "room-1", "parent": "wing"}); !valid || !available {
		t.Fatalf("checkName(room-1, parent=wing) = valid=%v available=%v, want true,true", valid, available)
	}
	// scope-lab exists but the caller cannot GET it, so naming it as the
	// parent answers what naming nothing answers, byte for byte (#3008).
	unreadStatus, unreadBody := c.send(deployTok, http.MethodPost, "/locations:checkName", map[string]any{"name": "room-1", "parent": "scope-lab"})
	missingStatus, missingBody := c.send(deployTok, http.MethodPost, "/locations:checkName", map[string]any{"name": "room-1", "parent": "nowhere"})
	if unreadStatus != http.StatusNotFound || missingStatus != http.StatusNotFound || problemDetail(t, unreadBody) != problemDetail(t, missingBody) {
		t.Fatalf("checkName under an unreadable parent = %d %s, under a nonexistent one = %d %s, want the same 404",
			unreadStatus, unreadBody, missingStatus, missingBody)
	}
	// scope-lab is taken at ROOT (no parent field): no reference names the
	// root bucket, so its availability stays blind to the caller's grant.
	if valid, available := check(map[string]any{"name": "scope-lab"}); !valid || available {
		t.Fatalf("checkName(scope-lab, root) = valid=%v available=%v, want true,false", valid, available)
	}
}

// --- tiny HTTP client over the location surface -----------------------------

type locReq struct {
	Name         string  `json:"name"`
	Label        string  `json:"label,omitempty"`
	LocationType string  `json:"location_type"`
	Parent       *string `json:"parent,omitempty"`
}

type patchReq struct {
	Label        *string `json:"label,omitempty"`
	LocationType *string `json:"location_type,omitempty"`
}

type locResp struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Label        string `json:"label"`
	LocationType string `json:"location_type"`
}

type apiClient struct {
	t    *testing.T
	ctx  context.Context
	base string
}

// send issues a request and returns the status and body without asserting, for
// callers that test the status itself (the route-gating guard).
func (c *apiClient) send(tok, method, path string, body any) (int, []byte) {
	c.t.Helper()
	var rdr *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req, err := http.NewRequestWithContext(c.ctx, method, c.base+"/api/v1"+path, rdr)
	if err != nil {
		c.t.Fatalf("request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatalf("send %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	assertMarkedProblem(c.t, resp, out)
	return resp.StatusCode, out
}

func (c *apiClient) do(tok, method, path string, body any, want int) []byte {
	c.t.Helper()
	var rdr *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req, err := http.NewRequestWithContext(c.ctx, method, c.base+"/api/v1"+path, rdr)
	if err != nil {
		c.t.Fatalf("request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatalf("do %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatalf("read body %s %s: %v", method, path, err)
	}
	if resp.StatusCode != want {
		c.t.Fatalf("%s %s = %d, want %d (body %s)", method, path, resp.StatusCode, want, out)
	}
	assertMarkedProblem(c.t, resp, out)
	return out
}

// assertMarkedProblem holds every refusal a test provokes to the one shape the
// console takes as the server's (#4398): a JSON problem answer with the schema
// mark and the status. Any other reads there as a lost answer.
func assertMarkedProblem(t *testing.T, resp *http.Response, body []byte) {
	t.Helper()
	if resp.StatusCode < http.StatusBadRequest {
		return
	}
	var got struct {
		Schema string `json:"$schema"`
		Status int    `json:"status"`
	}
	_ = json.Unmarshal(body, &got)
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/problem+json") || got.Status != resp.StatusCode || !strings.Contains(got.Schema, "/api/v1/schemas/") {
		t.Errorf("%s %s: %d %q %s, want a marked problem", resp.Request.Method, resp.Request.URL.Path, resp.StatusCode, resp.Header.Get("Content-Type"), body)
	}
}

func (c *apiClient) create(tok string, r locReq, want int) {
	c.do(tok, http.MethodPost, "/locations", r, want)
}
func (c *apiClient) patch(tok, name string, r patchReq, want int) {
	c.do(tok, http.MethodPatch, "/locations/"+name, r, want)
}
func (c *apiClient) get(tok, name string, want int) {
	c.do(tok, http.MethodGet, "/locations/"+name, nil, want)
}
func (c *apiClient) delete(tok, name string, want int) {
	c.do(tok, http.MethodDelete, "/locations/"+name, nil, want)
}

func (c *apiClient) getBody(tok, name string) locResp {
	c.t.Helper()
	out := c.do(tok, http.MethodGet, "/locations/"+name, nil, http.StatusOK)
	var l locResp
	if err := json.Unmarshal(out, &l); err != nil {
		c.t.Fatalf("decode location: %v", err)
	}
	return l
}

func (c *apiClient) list(tok string) []locResp {
	c.t.Helper()
	out := c.do(tok, http.MethodGet, "/locations", nil, http.StatusOK)
	var body struct {
		Locations []locResp `json:"locations"`
	}
	if err := json.Unmarshal(out, &body); err != nil {
		c.t.Fatalf("decode list: %v", err)
	}
	return body.Locations
}

func ptr(s string) *string { return &s }

func mustIndex(t *testing.T, locs []locResp, name string) int {
	t.Helper()
	for i, l := range locs {
		if l.Name == name {
			return i
		}
	}
	t.Fatalf("location %q not in list", name)
	return -1
}

// setupScopedViewer inserts a service user with a single (role @ scope)
// grant and returns its bearer token, so the test can drive a scoped identity.
func setupScopedViewer(t *testing.T, ctx context.Context, dsn, label, role, scopeKind, scopeID string) string {
	t.Helper()
	return setupScopedUser(t, ctx, dsn, label, grantSpec{role: role, scopeKind: scopeKind, scopeID: scopeID})
}

// grantSpec is one (role @ scope) grant for setupScopedUser.
type grantSpec struct {
	role      string
	scopeKind string
	scopeID   string
}

// setupScopedUser inserts a service user with one or more (role @ scope)
// grants and returns its bearer token, so a test can drive an identity whose read
// and action scopes differ (e.g. reads one subtree but may only modify another).
func setupScopedUser(t *testing.T, ctx context.Context, dsn, label string, grants ...grantSpec) string {
	t.Helper()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)
	var pid string
	if err := conn.QueryRow(ctx, `insert into users (kind) values ('machine') returning id`).Scan(&pid); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	if _, err := conn.Exec(ctx, `insert into machine (user_id, name) values ($1, $2)`, pid, label); err != nil {
		t.Fatalf("insert service: %v", err)
	}
	tok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatalf("mint token: %v", err)
	}
	if _, err := conn.Exec(ctx,
		`insert into credential (user_id, kind, secret_hash, prefix) values ($1, 'bearer', $2, $3)`,
		pid, hash, prefix); err != nil {
		t.Fatalf("insert credential: %v", err)
	}
	for _, g := range grants {
		if _, err := conn.Exec(ctx,
			`insert into user_grant (user_id, role_id, scope_kind, scope_id) values ($1, (select id from role where name = $2), $3, $4)`,
			pid, g.role, g.scopeKind, g.scopeID); err != nil {
			t.Fatalf("insert grant: %v", err)
		}
	}
	return tok
}
