package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A reader of a component or a system sees the name and label of everything
// its fields point at, and nothing else of a row they cannot open (#3869,
// ADR-3869). The readers here hold one grant each, on the thing they read, so
// its systems, its location and its parent are all closed to them.
func TestAReaderSeesTheNamesOfWhatTheyCannotOpen(t *testing.T) {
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

	create := func(base, name, label string, more map[string]any) string {
		t.Helper()
		body := map[string]any{"name": name, "label": label}
		for k, v := range more {
			body[k] = v
		}
		c.do(owner, http.MethodPost, base, body, http.StatusCreated)
		return entityID(t, c, owner, base, name)
	}
	site := create("/locations", "hq", "Headquarters", map[string]any{"location_type": "building"})
	campus := create("/systems", "campus-av", "Campus AV", nil)
	boardroom := create("/systems", "boardroom", "Boardroom", map[string]any{"parent": "campus-av", "location": "hq"})
	huddle := create("/systems", "huddle", "Huddle Space", map[string]any{"location": "hq"})
	rack := create("/components", "rack", "Equipment Rack", map[string]any{"product": "generic-device", "location": "hq"})
	dsp := create("/components", "dsp", "Shared DSP", map[string]any{"product": "generic-device", "parent": "rack", "location": "hq", "system": "boardroom"})
	c.do(owner, http.MethodPut, "/systems/huddle/members/dsp", nil, http.StatusNoContent)
	// The boardroom is a member of the campus system, and of the huddle's, where
	// the dsp is too: the dsp's memberships still name each system it is in once.
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	if _, err := conn.Exec(ctx, `insert into membership_relationship (upstream_system_id, downstream_system_id, by)
		select $1::uuid, id, 'hand' from system where id = any($2::uuid[])`, boardroom, []string{campus, huddle}); err != nil {
		t.Fatal(err)
	}

	on := func(name, kind, id string) string {
		return userWithGrants(t, ctx, dsn, name, []grant{{role: "viewer", scopeKind: kind, scopeID: id}})
	}
	dspReader := on("dsp-reader", "component", dsp)
	boardroomReader := on("boardroom-reader", "system", boardroom)

	read := func(tok, path string) (map[string]any, string) {
		t.Helper()
		raw := c.do(tok, http.MethodGet, path, nil, http.StatusOK)
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		return m, string(raw)
	}
	wants := func(what string, got map[string]any, want map[string]any) {
		t.Helper()
		for k, v := range want {
			if g, ok := got[k]; g != v || (v == nil) == ok {
				t.Errorf("%s: %s = %v, want %v", what, k, g, v)
			}
		}
	}
	holdsNone := func(what, raw string, ids ...string) {
		t.Helper()
		for _, id := range ids {
			if strings.Contains(raw, id) {
				t.Errorf("%s holds the id %s of a row its reader cannot open: %s", what, id, raw)
			}
		}
	}
	keysOf := func(m map[string]any) string {
		out := make([]string, 0, len(m))
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return strings.Join(out, ",")
	}

	named := map[string]any{
		"system": "boardroom", "system_label": "Boardroom", "system_id": nil,
		"location": "hq", "location_label": "Headquarters", "location_id": nil, "location_withheld": true,
		"parent": "rack", "parent_label": "Equipment Rack", "parent_id": nil,
	}
	got, raw := read(dspReader, "/components/dsp")
	wants("the component", got, named)
	holdsNone("the component", raw, site, boardroom, huddle, campus, rack)

	list, raw := read(dspReader, "/components")
	rows, _ := list["components"].([]any)
	if len(rows) != 1 {
		t.Fatalf("the component list = %s, want the dsp alone", raw)
	}
	wants("the listed component", rows[0].(map[string]any), named)
	holdsNone("the component list", raw, site, boardroom, huddle, campus, rack)

	// Every system it is in, each by its name and label. The other fields of a
	// membership are the component's own.
	ms, raw := read(dspReader, "/components/dsp/memberships")
	memberships, _ := ms["memberships"].([]any)
	if len(memberships) != 2 {
		t.Fatalf("memberships = %s, want both systems named", raw)
	}
	for i, want := range []map[string]any{
		{"system": "boardroom", "system_label": "Boardroom", "primary": true},
		{"system": "huddle", "system_label": "Huddle Space", "primary": false},
	} {
		m := memberships[i].(map[string]any)
		wants("a hidden membership", m, want)
		if k := keysOf(m); k != "component,component_health,component_id,component_label,primary,system,system_count,system_label" {
			t.Errorf("a hidden membership carries %s, want the system's name and label and the component's own fields", k)
		}
	}
	holdsNone("the memberships", raw, site, boardroom, huddle, campus, rack)

	// A reader who may open one of the two sees that one whole, and the other named.
	both := userWithGrants(t, ctx, dsn, "one-of-two-reader", []grant{
		{role: "viewer", scopeKind: "component", scopeID: dsp}, {role: "viewer", scopeKind: "system", scopeID: huddle}})
	ms, raw = read(both, "/components/dsp/memberships")
	memberships, _ = ms["memberships"].([]any)
	if len(memberships) != 2 {
		t.Fatalf("memberships = %s, want both systems", raw)
	}
	wants("the hidden one", memberships[0].(map[string]any), map[string]any{"system": "boardroom", "system_label": "Boardroom", "system_id": nil})
	wants("the open one", memberships[1].(map[string]any), map[string]any{"system": "huddle", "system_label": "Huddle Space", "system_id": huddle})
	holdsNone("the memberships", raw, boardroom)

	// The system's own fields hold the same rule.
	got, raw = read(boardroomReader, "/systems/boardroom")
	wants("the system", got, map[string]any{
		"location": "hq", "location_label": "Headquarters", "location_id": nil,
		"parent": "campus-av", "parent_label": "Campus AV", "parent_id": nil,
	})
	holdsNone("the system", raw, site, campus)

	// The owner reads the same names, and the ids that open them.
	got, _ = read(owner, "/components/dsp")
	wants("the owner's component", got, map[string]any{
		"system": "boardroom", "system_label": "Boardroom", "system_id": boardroom,
		"location": "hq", "location_label": "Headquarters", "location_id": site, "location_withheld": nil,
		"parent": "rack", "parent_label": "Equipment Rack", "parent_id": rack,
	})

	// Naming a row opens nothing: each is still the 404 a missing one is.
	for _, path := range []string{"/systems/boardroom", "/locations/hq", "/components/rack"} {
		if st, body := c.send(dspReader, http.MethodGet, path, nil); st != http.StatusNotFound {
			t.Errorf("GET %s = %d %s, want 404", path, st, body)
		}
	}
}
