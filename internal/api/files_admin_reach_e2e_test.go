package api_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A file belongs to no place, so the admin right on a sensitive file counts
// only from a grant over everything, for every action on it (#4527).
func TestTheAdminRightOnAFileNeedsAGrantOverEverything(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := seededDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	srv := httptest.NewServer(api.NewHandler(gw))
	t.Cleanup(srv.Close)
	base := &apiClient{t: t, ctx: ctx, base: srv.URL}
	owner := bootstrapOwnerTok(t, ctx, gw)
	var loc struct {
		ID string `json:"id"`
	}
	mustJSON(t, base.do(owner, http.MethodPost, "/locations", map[string]any{"name": "hq", "location_type": "building"}, http.StatusCreated), &loc)

	everywhere := func(role string) grant { return grant{role: role, scopeKind: "all"} }
	atHQ := func(role string) grant { return grant{role: role, scopeKind: "location", scopeID: loc.ID} }
	person := func(label string, grants ...grant) string { return userWithGrants(t, ctx, dsn, label, grants) }
	// agent is a token minted by a person for an agent, narrowed to roles if any.
	agent := func(tok, name string, roles ...string) string {
		body := map[string]any{"description": name, "agent": name, "ttl_days": 1}
		if len(roles) > 0 {
			body["roles"] = roles
		}
		return mintAgent(t, base, tok, body).Token
	}
	// human is a person signed in with a password: only a person mints agent tokens.
	human := func(username string, grant map[string]any) string {
		var u struct {
			ID string `json:"id"`
		}
		mustJSON(t, base.do(owner, http.MethodPost, "/users", map[string]string{"username": username, "password": "orange-boat-42x"}, http.StatusCreated), &u)
		base.do(owner, http.MethodPost, "/users/"+u.ID+"/grants", grant, http.StatusCreated)
		return loginBearer(t, base, username, "orange-boat-42x")
	}
	adminAll := human("admin-all", map[string]any{"role": "admin", "scope_kind": "all"})
	adminHQ := human("admin-hq", map[string]any{"role": "admin", "scope_kind": "location", "scope_id": loc.ID})

	people := []struct {
		name  string
		tok   string
		opens bool
	}{
		{"admin of the whole platform", adminAll, true},
		{"admin of one location", adminHQ, false},
		{"operator everywhere and admin of one location", person("mixed", everywhere("operator"), atHQ("admin")), false},
		{"operator", person("operator", everywhere("operator")), false},
		{"agent of a platform admin", agent(adminAll, "full"), true},
		{"agent of a platform admin, held to operator", agent(adminAll, "narrow", "operator"), false},
		{"agent of a location admin", agent(adminHQ, "placed"), false},
	}

	body := func(name string, sensitive bool) map[string]any {
		return map[string]any{"name": name, "content_type": "text/plain",
			"content": base64.StdEncoding.EncodeToString([]byte(name)), "sensitive": sensitive}
	}
	upload := func(name string, sensitive bool) string {
		var f fileResp
		mustJSON(t, base.do(owner, http.MethodPost, "/files", body(name, sensitive), http.StatusCreated), &f)
		return f.ID
	}
	listed := func(c *apiClient, tok, id string) bool {
		var out struct {
			Files []fileResp `json:"files"`
		}
		if err := json.Unmarshal(c.do(tok, http.MethodGet, "/files", nil, http.StatusOK), &out); err != nil {
			c.t.Fatal(err)
		}
		return slices.ContainsFunc(out.Files, func(f fileResp) bool { return f.ID == id })
	}

	for i, p := range people {
		n := string(rune('a' + i))
		id := upload("sealed-"+n+".txt", true)
		when := func(yes, no int) int {
			if p.opens {
				return yes
			}
			return no
		}
		run := func(action string, check func(c *apiClient)) {
			t.Run(p.name+"/"+action, func(t *testing.T) {
				check(&apiClient{t: t, ctx: ctx, base: srv.URL})
			})
		}
		run("list", func(c *apiClient) {
			if got := listed(c, p.tok, id); got != p.opens {
				c.t.Errorf("listed %v, want %v", got, p.opens)
			}
		})
		run("get", func(c *apiClient) {
			for _, ref := range []string{id, "sealed-" + n + ".txt"} {
				c.do(p.tok, http.MethodGet, "/files/"+ref, nil, when(http.StatusOK, http.StatusNotFound))
			}
		})
		run("download", func(c *apiClient) {
			c.do(p.tok, http.MethodGet, "/files/"+id+":download", nil, when(http.StatusOK, http.StatusNotFound))
		})
		run("create sensitive", func(c *apiClient) {
			c.do(p.tok, http.MethodPost, "/files", body("new-sealed-"+n+".txt", true), when(http.StatusCreated, http.StatusForbidden))
		})
		run("delete", func(c *apiClient) {
			c.do(p.tok, http.MethodDelete, "/files/"+id, nil, when(http.StatusNoContent, http.StatusNotFound))
			c.do(owner, http.MethodGet, "/files/"+id, nil, when(http.StatusNotFound, http.StatusOK))
		})
		// A file that is not sensitive works as before for all of them.
		run("ordinary file", func(c *apiClient) {
			plain := upload("plain-"+n+".txt", false)
			c.do(p.tok, http.MethodPost, "/files", body("new-plain-"+n+".txt", false), http.StatusCreated)
			if !listed(c, p.tok, plain) {
				c.t.Error("an ordinary file is not listed")
			}
			c.do(p.tok, http.MethodGet, "/files/"+plain, nil, http.StatusOK)
			c.do(p.tok, http.MethodGet, "/files/"+plain+":download", nil, http.StatusOK)
			c.do(p.tok, http.MethodDelete, "/files/"+plain, nil, http.StatusNoContent)
		})
	}
}
