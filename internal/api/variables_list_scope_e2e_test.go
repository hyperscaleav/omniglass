package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/jackc/pgx/v5"
)

// Someone whose role covers one location lists the variables of that location
// and the locations below it (#4228), and of the systems and components there
// (ADR-4464): none from elsewhere, none from the platform, and no owner they may
// not read. They create one on the same rows.
func TestVariablesListForOneLocation(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	owner := bootstrapOwnerTok(t, ctx, gw)
	// Made before the server reads its roles: variables, and not locations.
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `insert into role (name, official, permissions, inherits) values ('only-variables', false, '{variable:read}', '{}')`); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	location := func(name, kind, parent string) string {
		body := map[string]any{"name": name, "location_type": kind}
		if parent != "" {
			body["parent"] = parent
		}
		var out struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(c.do(owner, http.MethodPost, "/locations", body, http.StatusCreated), &out); err != nil {
			t.Fatal(err)
		}
		return out.ID
	}
	location("campus", "campus", "")
	bldg := location("bldg", "building", "campus")
	location("room", "room", "bldg")
	annex := location("annex", "building", "campus")
	c.do(owner, http.MethodPost, "/systems", map[string]any{"name": "av-here", "location": "room"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/components", map[string]any{"name": "codec-here", "product": "generic-device", "location": "room"}, http.StatusCreated)
	// Placed elsewhere, though its system is here.
	c.do(owner, http.MethodPost, "/components", map[string]any{"name": "codec-away", "product": "generic-device", "location": "annex", "system": "av-here"}, http.StatusCreated)

	for _, v := range [][3]string{
		{"at-bldg", "location", "bldg"}, {"at-room", "location", "room"}, {"at-annex", "location", "annex"},
		{"at-campus", "location", "campus"}, {"on-system", "system", "av-here"},
		{"on-codec", "component", "codec-here"}, {"on-away", "component", "codec-away"}, {"everywhere", "platform", ""},
	} {
		c.do(owner, http.MethodPost, "/variables", varReq(v[0], "int", v[1], v[2], 1), http.StatusCreated)
	}

	list := func(tok string) (names []string, raw string) {
		t.Helper()
		body := c.do(tok, http.MethodGet, "/variables", nil, http.StatusOK)
		var out struct {
			Variables []struct {
				Name string `json:"name"`
			} `json:"variables"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		for _, v := range out.Variables {
			if !strings.HasPrefix(v.Name, "capacity-") { // the seeded platform settings
				names = append(names, v.Name)
			}
		}
		slices.Sort(names)
		return names, string(body)
	}

	admin := setupScopedViewer(t, ctx, dsn, "bldg-admin", "admin", "location", bldg)
	got, raw := list(admin)
	if want := []string{"at-bldg", "at-room", "on-away", "on-codec", "on-system"}; !slices.Equal(got, want) {
		t.Errorf("a location admin lists %v, want %v", got, want)
	}
	for _, hidden := range []string{"annex", `"platform"`, "capacity-"} {
		if strings.Contains(raw, hidden) {
			t.Errorf("the list names %q: %s", hidden, raw)
		}
	}
	c.do(admin, http.MethodPost, "/variables", varReq("theirs", "int", "component", "codec-here", 1), http.StatusCreated)
	c.do(admin, http.MethodPost, "/variables", varReq("mine", "int", "location", "annex", 1), http.StatusUnprocessableEntity)
	c.do(admin, http.MethodPost, "/variables", varReq("mine", "int", "location", "room", 1), http.StatusCreated)

	two := setupScopedUser(t, ctx, dsn, "two-places",
		grantSpec{role: "viewer", scopeKind: "location", scopeID: bldg},
		grantSpec{role: "viewer", scopeKind: "location", scopeID: annex})
	if got, _ := list(two); !slices.Equal(got, []string{"at-annex", "at-bldg", "at-room", "mine", "on-away", "on-codec", "on-system", "theirs"}) {
		t.Errorf("two grants list %v", got)
	}

	all, _ := list(owner)
	want := []string{"at-annex", "at-bldg", "at-campus", "at-room", "everywhere", "mine", "on-away", "on-codec", "on-system", "theirs"}
	if !slices.Equal(all, want) {
		t.Errorf("the owner lists %v, want %v", all, want)
	}

	// A role that reads variables and not locations: the row, never its owner.
	blind := setupScopedViewer(t, ctx, dsn, "only-variables", "only-variables", "location", annex)
	got, raw = list(blind)
	if !slices.Equal(got, []string{"at-annex", "on-away"}) {
		t.Errorf("only-variables lists %v", got)
	}
	if strings.Contains(raw, "owner_id") || strings.Contains(raw, `"annex"`) {
		t.Errorf("the list names an owner the caller may not read: %s", raw)
	}

	// A role on a system: that system, the systems inside it, and its own
	// components, not those of an inner system.
	c.do(owner, http.MethodPost, "/systems", map[string]any{"name": "av-inner", "parent": "av-here", "location": "annex"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/components", map[string]any{"name": "codec-inner", "product": "generic-device", "location": "annex", "system": "av-inner"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/variables", varReq("on-inner", "int", "system", "av-inner", 1), http.StatusCreated)
	c.do(owner, http.MethodPost, "/variables", varReq("on-inner-codec", "int", "component", "codec-inner", 1), http.StatusCreated)
	if got, _ := list(setupScopedViewer(t, ctx, dsn, "av-viewer", "viewer", "system", entityID(t, c, owner, "/systems", "av-here"))); !slices.Equal(got, []string{"on-away", "on-inner", "on-system"}) {
		t.Errorf("a role on a system lists %v", got)
	}
}
