package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/sim/simhub"
)

// simScopeStack is a lab with one simulated panel in each of two locations, an
// outpost serving both, and the people #4066 is about.
type simScopeStack struct {
	c   *apiClient
	hub *fakeHub
	// surface is the panels' line-protocol surface, one the console can fire on.
	surface string
	// ids are the components' uuids, by name.
	ids map[string]string
	// tok is each person's token, by who they are.
	tok map[string]string
	// changes counts what a refused write must leave alone: impairments
	// stored, and audit rows on a component since the set-up ended.
	changes func() (impairments, audits int)
}

func newSimScopeStack(t *testing.T) *simScopeStack {
	t.Helper()
	dsn := labSeededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	// Roles are read once per process, so these land before the server starts.
	if _, err := conn.Exec(ctx, `insert into role (name, permissions) values ('no-simulation', '{"component:read"}')`); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	outpost := "site-a"
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: outpost}, all, all); err != nil {
		t.Fatal(err)
	}
	s := &simScopeStack{hub: &fakeHub{Registry: simhub.New()}, ids: map[string]string{}, tok: map[string]string{}}
	srv := httptest.NewServer(api.NewHandler(gw, api.WithSimHub(s.hub)))
	t.Cleanup(srv.Close)
	s.c = &apiClient{t: t, ctx: ctx, base: srv.URL}
	owner := userWithGrants(t, ctx, dsn, "sim-scope-owner", []grant{{role: "owner", scopeKind: "all"}})
	s.tok["owner"] = owner

	panel, prof := lineProtocolProduct(t, ctx, gw)
	for _, i := range prof.Surfaces() {
		if i.Protocol == "tcp" && len(i.Commands) > 0 {
			s.surface = i.Name
		}
	}
	locs := map[string]string{}
	for _, d := range []struct{ name, location, target string }{
		{"panel-in", "tower", "127.60.0.1:51325"},
		{"panel-out", "annex", "127.60.0.2:51325"},
		// aimed's endpoint targets panel-out's address, so panel-out's
		// simulation answers for it (#2461).
		{"aimed", "tower", "127.60.0.2:8080"},
	} {
		name, loc := d.name, d.location
		if locs[loc] == "" {
			s.c.do(owner, http.MethodPost, "/locations", map[string]any{"name": loc, "location_type": "building"}, http.StatusCreated)
			locs[loc] = entityID(t, s.c, owner, "/locations", loc)
		}
		cmp, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: name, ProductName: &panel, LocationName: &loc}, all, all, all, all, all)
		if err != nil {
			t.Fatal(err)
		}
		s.ids[name] = cmp.ID
		if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: "tcp", Component: &cmp.ID, Outpost: &outpost,
			Params: []byte(`{"target":"` + d.target + `"}`)}, all); err != nil {
			t.Fatal(err)
		}
	}
	for who, g := range map[string][]grant{
		"viewer on the component":        {{role: "viewer", scopeKind: "component", scopeID: s.ids["panel-in"]}},
		"viewer on the location":         {{role: "viewer", scopeKind: "location", scopeID: locs["tower"]}},
		"viewer on aimed":                {{role: "viewer", scopeKind: "component", scopeID: s.ids["aimed"]}},
		"operator on the component":      {{role: "operator", scopeKind: "component", scopeID: s.ids["panel-in"]}},
		"operator on the location":       {{role: "operator", scopeKind: "location", scopeID: locs["tower"]}},
		"viewer everywhere, operator on": {{role: "viewer", scopeKind: "all"}, {role: "operator", scopeKind: "component", scopeID: s.ids["panel-in"]}},
		"operator everywhere":            {{role: "operator", scopeKind: "all"}},
		"no simulation permission":       {{role: "no-simulation", scopeKind: "component", scopeID: s.ids["panel-in"]}},
	} {
		s.tok[who] = userWithGrants(t, ctx, dsn, "sim-scope-"+strings.NewReplacer(" ", "-", ",", "").Replace(who), g)
	}
	count := func(sql string) int {
		t.Helper()
		var n int
		if err := conn.QueryRow(ctx, sql).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	const audits = `select count(*) from audit_log`
	before := count(audits)
	s.changes = func() (int, int) {
		return count(`select count(*) from sim_impairment`), count(audits) - before
	}
	return s
}

// TestSimulationOfOneComponentHoldsToScope holds #4066: the four routes that
// open one component's simulation answer by the caller's reach over that
// component. A person given only that component, or only its location, reads it;
// one they may not read is the 404 a missing one is; and changing it stays with
// a grant over the whole fleet, a 403 and never a 500.
func TestSimulationOfOneComponentHoldsToScope(t *testing.T) {
	t.Parallel()
	s := newSimScopeStack(t)

	fire := map[string]any{"surface": s.surface, "command": "GET INPUT"}
	unplug := map[string]any{"unplugged": true}
	const ok, no, missing = http.StatusOK, http.StatusForbidden, http.StatusNotFound
	for _, r := range []struct {
		method, suffix string
		body           any
		write          bool
	}{
		{http.MethodGet, "/simulation", nil, false},
		{http.MethodGet, "/impairment", nil, false},
		{http.MethodPost, "/simulation:fire", fire, true},
		{http.MethodPut, "/impairment", unplug, true},
	} {
		for _, p := range []struct {
			who string
			// in and out are the answers for the component the person was
			// given and for the one they were not.
			readIn, readOut, writeIn, writeOut int
		}{
			{"viewer on the component", ok, missing, no, no},
			{"viewer on the location", ok, missing, no, no},
			{"operator on the component", ok, missing, no, missing},
			{"operator on the location", ok, missing, no, missing},
			{"viewer everywhere, operator on", ok, ok, no, no},
			{"no simulation permission", no, no, no, no},
		} {
			in, out := p.readIn, p.readOut
			if r.write {
				in, out = p.writeIn, p.writeOut
			}
			for name, want := range map[string]int{"panel-in": in, "panel-out": out} {
				// By id as the console asks, and by name as the CLI does.
				for _, ref := range []string{s.ids[name], name} {
					got, body := s.c.send(s.tok[p.who], r.method, "/components/"+ref+r.suffix, r.body)
					if got != want {
						t.Errorf("%s: %s %s%s = %d, want %d: %s", p.who, r.method, name, r.suffix, got, want, body)
					}
				}
			}
			// One they may not read answers as one that is not there.
			if out == missing {
				_, hidden := s.c.send(s.tok[p.who], r.method, "/components/panel-out"+r.suffix, r.body)
				code, absent := s.c.send(s.tok[p.who], r.method, "/components/ghost"+r.suffix, r.body)
				if code != missing || string(hidden) != string(absent) {
					t.Errorf("%s: %s %s tells a hidden component (%s) from a missing one (%d %s)", p.who, r.method, r.suffix, hidden, code, absent)
				}
			}
		}
	}
	// No refused write did anything.
	if imp, audits := s.changes(); len(s.hub.fired) != 0 || imp != 0 || audits != 0 {
		t.Fatalf("after only refused writes: %d operations fired, %d impairments, %d audit rows, want none", len(s.hub.fired), imp, audits)
	}

	// What they read is the component's own simulation.
	for _, who := range []string{"owner", "viewer on the component", "viewer on the location"} {
		var sim componentSimBody
		if err := json.Unmarshal(s.c.do(s.tok[who], http.MethodGet, "/components/panel-in/simulation", nil, ok), &sim); err != nil {
			t.Fatal(err)
		}
		if !sim.Simulated || sim.Outpost != "site-a" || sim.Address != "127.60.0.1" || sim.Activity == nil || sim.Activity.Component != "panel-in" || len(sim.Surface) == 0 {
			t.Errorf("%s reads %+v, want panel-in's simulation", who, sim)
		}
	}

	// A component another one's simulation answers for says nothing of that
	// one to a person who may not read it, and names it to one who may.
	var served componentSimBody
	if err := json.Unmarshal(s.c.do(s.tok["owner"], http.MethodGet, "/components/aimed/simulation", nil, ok), &served); err != nil {
		t.Fatal(err)
	}
	if served.ServedBy != "panel-out" || served.ServedByID != s.ids["panel-out"] {
		t.Fatalf("the owner reads aimed as %+v, want it served by panel-out", served)
	}
	raw := string(s.c.do(s.tok["viewer on aimed"], http.MethodGet, "/components/aimed/simulation", nil, ok))
	if strings.Contains(raw, "panel-out") || strings.Contains(raw, s.ids["panel-out"]) {
		t.Errorf("a viewer of aimed alone is told of panel-out, which they may not read: %s", raw)
	}

	// A grant over the whole fleet still changes it, as before.
	s.c.do(s.tok["operator everywhere"], http.MethodPost, "/components/panel-in/simulation:fire", fire, ok)
	s.c.do(s.tok["operator everywhere"], http.MethodPut, "/components/panel-in/impairment", unplug, ok)
	if imp, audits := s.changes(); len(s.hub.fired) != 1 || s.hub.fired[0].op.ComponentID != s.ids["panel-in"] || imp != 1 || audits != 2 {
		t.Fatalf("a fleet-wide operator: fired %+v, %d impairments, %d audit rows, want one, one and two", s.hub.fired, imp, audits)
	}
}
