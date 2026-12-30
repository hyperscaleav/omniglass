package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/sim/impair"
	"github.com/hyperscaleav/omniglass/sim/simhub"
)

// simScopeStack is a lab with one simulated panel in each of two locations, an
// outpost serving both, and the people #4066 is about.
type simScopeStack struct {
	gw  *storage.PG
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
	// audited counts the audit rows for one verb on one resource.
	audited func(verb, resource, id string) int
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
	if _, err := conn.Exec(ctx, `insert into role (name, permissions) values
		('no-simulation', '{"component:read","outpost:read"}'), ('only-simulation', '{"simulation:read","simulation:update","outpost:read"}'),
		('only-endpoints', '{"component:read","outpost:read","endpoint:read","endpoint:create","endpoint:update"}')`); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	outpost := "site-a"
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: outpost}, all, all); err != nil {
		t.Fatal(err)
	}
	s := &simScopeStack{gw: gw, hub: &fakeHub{Registry: simhub.New()}, ids: map[string]string{}, tok: map[string]string{}}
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
		cmp, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: name, Label: simLabel(name), ProductName: &panel, LocationName: &loc}, all, all, all, all, all)
		if err != nil {
			t.Fatal(err)
		}
		s.ids[name] = cmp.ID
		if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: "tcp", Component: &cmp.ID, Outpost: &outpost, Choice: storage.AnyOutpost,
			Params: []byte(`{"target":"` + d.target + `"}`)}, all); err != nil {
			t.Fatal(err)
		}
	}
	// panel-out is shared: two systems use it. A grant on one of them reaches
	// no component today, so neither does it reach this one's simulation.
	systems := map[string]string{}
	for _, name := range []string{"av-one", "av-two"} {
		sys, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: name}, all, all, all)
		if err != nil {
			t.Fatal(err)
		}
		systems[name] = sys.ID
		if err := gw.AddMember(ctx, "", sys.ID, s.ids["panel-out"], all, all, all, all); err != nil {
			t.Fatal(err)
		}
	}
	on := func(role, kind, id string) grant { return grant{role: role, scopeKind: kind, scopeID: id} }
	for who, g := range map[string][]grant{
		"viewer on the component":        {on("viewer", "component", s.ids["panel-in"])},
		"viewer on the location":         {on("viewer", "location", locs["tower"])},
		"viewer on the system":           {on("viewer", "system", systems["av-one"])},
		"viewer everywhere":              {on("viewer", "all", "")},
		"guest everywhere":               {on("guest", "all", "")},
		"deploy on the location":         {on("deploy", "location", locs["tower"])},
		"operator on the component":      {on("operator", "component", s.ids["panel-in"])},
		"operator on the location":       {on("operator", "location", locs["tower"])},
		"operator on the system":         {on("operator", "system", systems["av-one"])},
		"operator under the location":    {{role: "operator", scopeKind: "location", scopeID: locs["tower"], scopeOp: scope.OpSubtreeExclRoot}},
		"operator on the location alone": {{role: "operator", scopeKind: "location", scopeID: locs["tower"], scopeOp: scope.OpSelf}},
		"operator under the component":   {{role: "operator", scopeKind: "component", scopeID: s.ids["panel-in"], scopeOp: scope.OpSubtreeExclRoot}},
		"operator on aimed":              {on("operator", "component", s.ids["aimed"])},
		"operator on aimed and its host": {on("operator", "component", s.ids["aimed"]), on("operator", "component", s.ids["panel-out"])},
		"viewer everywhere, operator on": {on("viewer", "all", ""), on("operator", "component", s.ids["panel-in"])},
		"viewer everywhere, on the host": {on("viewer", "all", ""), on("operator", "component", s.ids["panel-out"])},
		"operator everywhere":            {on("operator", "all", "")},
		"admin on the location":          {on("admin", "location", locs["tower"])},
		"no simulation permission":       {on("no-simulation", "component", s.ids["panel-in"])},
		// #4089: neither grant alone shows another component's simulation.
		"sees everything, simulation on one": {on("no-simulation", "all", ""), on("viewer", "component", s.ids["panel-in"])},
		"endpoints everywhere, operator on":  {on("only-endpoints", "all", ""), on("operator", "component", s.ids["panel-in"])},
		// The other way round: the action everywhere shows no component the
		// person cannot open, not even its name.
		"simulation everywhere, sees one": {on("only-simulation", "all", ""), on("no-simulation", "component", s.ids["panel-in"])},
	} {
		s.tok[who] = userWithGrants(t, ctx, dsn, "sim-scope-"+strings.NewReplacer(" ", "-", ",", "").Replace(who), g)
	}
	// The simulator serves both panels, impairs both, and its last apply failed
	// on panel-out's address.
	s.hub.Pulled(outpost, collection.SimCapabilities{NetAdmin: true}, []string{s.ids["panel-in"], s.ids["panel-out"]})
	s.hub.Report(outpost, collection.SimHitBatch{Serving: []string{s.ids["panel-in"], s.ids["panel-out"]},
		Impairments: &collection.SimImpairmentStatus{Available: true, Error: "class toward 127.60.0.2: no such device", Impaired: []string{s.ids["panel-in"], s.ids["panel-out"]}}})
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
	s.audited = func(verb, resource, id string) int {
		t.Helper()
		var n int
		if err := conn.QueryRow(ctx, `select count(*) from audit_log where verb = $1 and resource = $2 and resource_id = $3`, verb, resource, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	return s
}

// simLabel is the label a component of the stack carries.
func simLabel(name string) string { return "The " + name + " screen" }

// simReach is what one person may do with each component's simulation: the
// status a read answers and the status a change answers.
type simReach struct{ read, write int }

// simPeople is who may do what, over the three components: panel-in, which the
// narrow grants cover; panel-out, which they do not; and aimed, which stands in
// the same location as panel-in and is answered for by panel-out.
var simPeople = map[string]map[string]simReach{
	"viewer on the component":            {"panel-in": {200, 403}, "panel-out": {404, 403}, "aimed": {404, 403}},
	"viewer on the location":             {"panel-in": {200, 403}, "panel-out": {404, 403}, "aimed": {200, 403}},
	"viewer on the system":               {"panel-in": {404, 403}, "panel-out": {404, 403}, "aimed": {404, 403}},
	"viewer everywhere":                  {"panel-in": {200, 403}, "panel-out": {200, 403}, "aimed": {200, 403}},
	"guest everywhere":                   {"panel-in": {200, 403}, "panel-out": {200, 403}, "aimed": {200, 403}},
	"deploy on the location":             {"panel-in": {200, 403}, "panel-out": {404, 403}, "aimed": {200, 403}},
	"operator on the component":          {"panel-in": {200, 200}, "panel-out": {404, 404}, "aimed": {404, 404}},
	"operator on the location":           {"panel-in": {200, 200}, "panel-out": {404, 404}, "aimed": {200, 403}},
	"operator under the location":        {"panel-in": {200, 200}, "panel-out": {404, 404}, "aimed": {200, 403}},
	"operator on the location alone":     {"panel-in": {404, 404}, "panel-out": {404, 404}, "aimed": {404, 404}},
	"operator under the component":       {"panel-in": {200, 403}, "panel-out": {404, 404}, "aimed": {404, 404}},
	"operator on the system":             {"panel-in": {404, 404}, "panel-out": {404, 404}, "aimed": {404, 404}},
	"operator on aimed":                  {"panel-in": {404, 404}, "panel-out": {404, 404}, "aimed": {200, 403}},
	"operator on aimed and its host":     {"panel-in": {404, 404}, "panel-out": {200, 200}, "aimed": {200, 200}},
	"viewer everywhere, operator on":     {"panel-in": {200, 200}, "panel-out": {200, 403}, "aimed": {200, 403}},
	"viewer everywhere, on the host":     {"panel-in": {200, 403}, "panel-out": {200, 200}, "aimed": {200, 403}},
	"operator everywhere":                {"panel-in": {200, 200}, "panel-out": {200, 200}, "aimed": {200, 200}},
	"admin on the location":              {"panel-in": {200, 200}, "panel-out": {404, 404}, "aimed": {200, 403}},
	"owner":                              {"panel-in": {200, 200}, "panel-out": {200, 200}, "aimed": {200, 200}},
	"no simulation permission":           {"panel-in": {403, 403}, "panel-out": {403, 403}, "aimed": {403, 403}},
	"sees everything, simulation on one": {"panel-in": {200, 403}, "panel-out": {403, 403}, "aimed": {403, 403}},
	"simulation everywhere, sees one":    {"panel-in": {200, 200}, "panel-out": {404, 404}, "aimed": {404, 404}},
}

// hidden is what an answer to who may not hold of a component they cannot
// open: its name, its label, its id and its address.
func (s *simScopeStack) hidden(who string) []string {
	var out []string
	addr := map[string]string{"panel-in": "127.60.0.1", "panel-out": "127.60.0.2"}
	for name, r := range simPeople[who] {
		if r.read == http.StatusOK || who == "sees everything, simulation on one" {
			continue
		}
		out = append(out, s.ids[name])
		// A person who reads aimed is told which component answers for it, by its
		// name and label and nothing else (#4077).
		if !(name == "panel-out" && simPeople[who]["aimed"].read == http.StatusOK) {
			out = append(out, `"`+name+`"`, simLabel(name))
		}
		// aimed shares panel-out's address, so a person who may open it reads it.
		if a := addr[name]; a != "" && !(name == "panel-out" && simPeople[who]["aimed"].read == http.StatusOK) {
			out = append(out, a)
		}
	}
	return out
}

// TestSimulationOfOneComponentHoldsToScope holds #4076 and #4089: each route
// that opens one component's simulation answers by the reach of the grants that
// carry that very action. A person's operator role breaks and drives what it
// covers and nothing else; a component another one's simulation answers for
// changes only for a person who may change that other one too; a read shows
// only what a grant carrying simulation:read covers. A component they cannot
// open is the 404 a missing one is, and one they can open is a 403.
func TestSimulationOfOneComponentHoldsToScope(t *testing.T) {
	t.Parallel()
	s := newSimScopeStack(t)

	fire := map[string]any{"surface": s.surface, "command": "GET INPUT"}
	unplug := map[string]any{"unplugged": true}
	routes := []struct {
		method, suffix string
		body           any
		write          bool
	}{
		{http.MethodGet, "/simulation", nil, false},
		{http.MethodGet, "/impairment", nil, false},
		{http.MethodPost, "/simulation:fire", fire, true},
		{http.MethodPut, "/impairment", unplug, true},
	}
	// The refusals first, so whatever is stored, sent or audited after them is
	// one of theirs.
	for _, refused := range []bool{true, false} {
		for who, reach := range simPeople {
			for name, r := range reach {
				for _, rt := range routes {
					want := r.read
					if rt.write {
						want = r.write
					}
					if (want != http.StatusOK) != refused {
						continue
					}
					// By id as the console asks, and by name as the CLI does.
					for _, ref := range []string{s.ids[name], name} {
						got, body := s.c.send(s.tok[who], rt.method, "/components/"+ref+rt.suffix, rt.body)
						if got != want {
							t.Errorf("%s: %s %s%s = %d, want %d: %s", who, rt.method, name, rt.suffix, got, want, body)
						}
						for _, h := range s.hidden(who) {
							if ref != name && ref != h && strings.Contains(string(body), h) {
								t.Errorf("%s: %s %s%s tells of %s, which they cannot open: %s", who, rt.method, name, rt.suffix, h, body)
							}
						}
						// One they may not open answers as one that is not there.
						if want == http.StatusNotFound {
							code, absent := s.c.send(s.tok[who], rt.method, "/components/ghost"+rt.suffix, rt.body)
							if code != want || string(body) != string(absent) {
								t.Errorf("%s: %s %s tells a hidden component (%s) from a missing one (%d %s)", who, rt.method, rt.suffix, body, code, absent)
							}
						}
					}
				}
			}
		}
		if refused {
			if imp, audits := s.changes(); len(s.hub.fired) != 0 || imp != 0 || audits != 0 {
				t.Fatalf("after only refused writes: %d operations fired, %d impairments, %d audit rows, want none", len(s.hub.fired), imp, audits)
			}
		}
	}

	// Each read says whether they may change it, as the change routes decide.
	for who, reach := range simPeople {
		for name, r := range reach {
			if r.read != http.StatusOK {
				continue
			}
			var sim struct {
				Activity struct {
					Actions []string `json:"actions"`
				} `json:"activity"`
			}
			if err := json.Unmarshal(s.c.do(s.tok[who], http.MethodGet, "/components/"+name+"/simulation", nil, http.StatusOK), &sim); err != nil {
				t.Fatal(err)
			}
			if got := slices.Contains(sim.Activity.Actions, "update"); got != (r.write == http.StatusOK) {
				t.Errorf("%s: %s's simulation offers a change: %v, and the change answers %d", who, name, got, r.write)
			}
		}
	}

	// What they read is the component's own simulation.
	for _, who := range []string{"owner", "viewer on the component", "viewer on the location"} {
		var sim componentSimBody
		if err := json.Unmarshal(s.c.do(s.tok[who], http.MethodGet, "/components/panel-in/simulation", nil, http.StatusOK), &sim); err != nil {
			t.Fatal(err)
		}
		if !sim.Simulated || sim.Outpost != "site-a" || sim.Address != "127.60.0.1" || sim.Activity == nil || sim.Activity.Component != "panel-in" || len(sim.Surface) == 0 {
			t.Errorf("%s reads %+v, want panel-in's simulation", who, sim)
		}
	}
	// The one that answers is named to someone who may open it.
	var served componentSimBody
	if err := json.Unmarshal(s.c.do(s.tok["owner"], http.MethodGet, "/components/aimed/simulation", nil, http.StatusOK), &served); err != nil {
		t.Fatal(err)
	}
	if served.ServedBy != "panel-out" || served.ServedByID != s.ids["panel-out"] {
		t.Fatalf("the owner reads aimed as %+v, want it served by panel-out", served)
	}
}

// TestAnAllowedChangeLandsOnceAndIsAudited holds the other half of #4076: an
// operator of one location drives and breaks a component there, each change
// lands on that component, and each leaves its audit row naming it.
func TestAnAllowedChangeLandsOnceAndIsAudited(t *testing.T) {
	t.Parallel()
	s := newSimScopeStack(t)
	fire := map[string]any{"surface": s.surface, "command": "GET INPUT"}
	s.c.do(s.tok["operator on the location"], http.MethodPost, "/components/panel-in/simulation:fire", fire, http.StatusOK)
	s.c.do(s.tok["operator on the location"], http.MethodPut, "/components/panel-in/impairment", map[string]any{"unplugged": true}, http.StatusOK)
	if imp, audits := s.changes(); len(s.hub.fired) != 1 || s.hub.fired[0].op.ComponentID != s.ids["panel-in"] || imp != 1 || audits != 2 {
		t.Fatalf("fired %+v, %d impairments, %d audit rows, want one on panel-in, one and two", s.hub.fired, imp, audits)
	}
	// Through the component aimed at it, the operation runs on the one that answers.
	s.c.do(s.tok["operator on aimed and its host"], http.MethodPost, "/components/aimed/simulation:fire", fire, http.StatusOK)
	if len(s.hub.fired) != 2 || s.hub.fired[1].op.ComponentID != s.ids["panel-out"] {
		t.Fatalf("fired %+v, want the second on panel-out", s.hub.fired)
	}
	// And a fault set through it is stored on, and read back from, the one that
	// answers: on aimed itself it would break nothing.
	s.c.do(s.tok["operator on aimed and its host"], http.MethodPut, "/components/aimed/impairment", map[string]any{"latency_ms": 40}, http.StatusOK)
	for _, name := range []string{"aimed", "panel-out"} {
		if body := s.c.do(s.tok["owner"], http.MethodGet, "/components/"+name+"/impairment", nil, http.StatusOK); !strings.Contains(string(body), `"latency_ms":40`) {
			t.Errorf("%s reads %s, want panel-out's 40 ms", name, body)
		}
	}
	for _, q := range []struct{ verb, resource, id string }{
		{"update", "sim_impairment", s.ids["panel-out"]},
		{"fire", "sim_operation", s.ids["panel-in"]}, {"update", "sim_impairment", s.ids["panel-in"]}, {"fire", "sim_operation", s.ids["panel-out"]},
	} {
		if n := s.audited(q.verb, q.resource, q.id); n != 1 {
			t.Errorf("%d audit rows say %s %s on %s, want one", n, q.verb, q.resource, q.id)
		}
	}
}

// TestSimulationListsShowOnlyTheReachersPart holds the lists: the fleet-wide
// read and the outpost's own show a person the simulated components they can
// open and hold simulation:read on a grant covering, and nothing that gives away
// the rest: no name, id, address, count or error naming another. Each row says
// whether they may change it, as the change routes decide.
func TestSimulationListsShowOnlyTheReachersPart(t *testing.T) {
	t.Parallel()
	s := newSimScopeStack(t)
	type row struct {
		Component string   `json:"component"`
		Actions   []string `json:"actions"`
	}
	for who, reach := range simPeople {
		want := map[string]bool{}
		for name, r := range reach {
			// aimed is no row beside the one that answers for it; without that one
			// it has a row that says who answers (#4077).
			if r.read == http.StatusOK && !(name == "aimed" && reach["panel-out"].read == http.StatusOK) {
				want[name] = r.write == http.StatusOK
			}
		}
		check := func(path string, raw []byte, rows []row) {
			t.Helper()
			got := map[string]bool{}
			for _, r := range rows {
				got[r.Component] = slices.Contains(r.Actions, "update")
			}
			if !maps.Equal(got, want) {
				t.Errorf("%s: %s lists %v (may change), want %v", who, path, got, want)
			}
			for _, name := range []string{"panel-in", "panel-out"} {
				if _, in := want[name]; !in {
					bad := []string{s.ids[name]}
					if !(name == "panel-out" && reach["aimed"].read == http.StatusOK) {
						bad = append(bad, `"`+name+`"`, simLabel(name), map[string]string{"panel-in": "127.60.0.1", "panel-out": "127.60.0.2"}[name])
					}
					for _, h := range bad {
						if strings.Contains(string(raw), h) {
							t.Errorf("%s: %s tells of %s: %s", who, path, h, raw)
						}
					}
				}
			}
		}
		code, raw := s.c.send(s.tok[who], http.MethodGet, "/simulation", nil)
		if who == "no simulation permission" {
			if code != http.StatusForbidden {
				t.Errorf("%s: GET /simulation = %d, want 403", who, code)
			}
			continue
		}
		var fleet struct {
			Outposts []struct {
				Components []row `json:"components"`
			} `json:"outposts"`
		}
		if err := json.Unmarshal(raw, &fleet); code != http.StatusOK || err != nil {
			t.Fatalf("%s: GET /simulation = %d %v: %s", who, code, err, raw)
		}
		var rows []row
		for _, o := range fleet.Outposts {
			rows = append(rows, o.Components...)
		}
		if len(want) == 0 && len(fleet.Outposts) != 0 {
			t.Errorf("%s: GET /simulation names an outpost whose simulated components they cannot see: %s", who, raw)
		}
		check("GET /simulation", raw, rows)

		// The outpost's own view also takes an outpost read over the whole fleet.
		code, raw = s.c.send(s.tok[who], http.MethodGet, "/outposts/site-a/simulation", nil)
		if code != http.StatusOK {
			if code != http.StatusForbidden || !strings.Contains(who, " on ") && !strings.Contains(who, " under ") {
				t.Errorf("%s: GET /outposts/site-a/simulation = %d: %s", who, code, raw)
			}
			continue
		}
		var one struct {
			Devices []row `json:"devices"`
		}
		if err := json.Unmarshal(raw, &one); err != nil {
			t.Fatal(err)
		}
		check("GET /outposts/site-a/simulation", raw, one.Devices)
	}
}

// TestFleetWideSimulationReadsTakeOneFleetWideGrant holds #4089 for the two
// reads whose totals span every simulated component: seeing every component
// through one grant and the simulation of one through another adds up to neither.
func TestFleetWideSimulationReadsTakeOneFleetWideGrant(t *testing.T) {
	t.Parallel()
	s := newSimScopeStack(t)
	s.hub.observation = map[string]collection.EndpointObservation{"site-a": {}}
	for who, want := range map[string][2]int{
		"viewer everywhere":                  {200, 200},
		"operator everywhere":                {200, 200},
		"viewer on the location":             {403, 404},
		"sees everything, simulation on one": {403, 404},
		"simulation everywhere, sees one":    {403, 404},
	} {
		for i, path := range []string{"/outposts/site-a/simulation/observation", "/views/platform/simulation"} {
			if got, body := s.c.send(s.tok[who], http.MethodGet, path, nil); got != want[i] {
				t.Errorf("%s: GET %s = %d, want %d: %s", who, path, got, want[i], body)
			}
		}
	}
}

// TestAComponentAnotherAnswersForNamesIt holds #4077: a person who can see a
// component, and not the one whose simulation answers for it, is told that one's
// name and label and nothing else of it, and the component they see never reads
// as a simulation of its own: no status, hits, fault or surface.
func TestAComponentAnotherAnswersForNamesIt(t *testing.T) {
	t.Parallel()
	s := newSimScopeStack(t)
	// panel-out is broken, is reached and is held off its defaults: none of it
	// is theirs to see.
	s.c.do(s.tok["owner"], http.MethodPut, "/components/panel-out/impairment", map[string]any{"unplugged": true}, http.StatusOK)
	for _, who := range []string{"operator on aimed", "viewer on the location", "operator on the location"} {
		raw := s.c.do(s.tok[who], http.MethodGet, "/components/aimed/simulation", nil, http.StatusOK)
		var got map[string]any
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		delete(got, "$schema")
		for k, want := range map[string]any{"simulated": true, "outpost": "site-a", "address": "127.60.0.2", "served_by": "panel-out", "served_by_label": simLabel("panel-out")} {
			if got[k] != want {
				t.Errorf("%s: aimed's %s = %v, want %v: %s", who, k, got[k], want, raw)
			}
		}
		for _, k := range []string{"served_by_id", "activity", "surface", "behaviors", "variants", "profile", "summary"} {
			if v, ok := got[k]; ok {
				t.Errorf("%s: aimed's simulation carries %s = %v, want none: another component answers", who, k, v)
			}
		}
		if strings.Contains(string(raw), s.ids["panel-out"]) {
			t.Errorf("%s: aimed's simulation gives panel-out's id: %s", who, raw)
		}

		raw = s.c.do(s.tok[who], http.MethodGet, "/simulation", nil, http.StatusOK)
		var fleet struct {
			Outposts []struct {
				Components []map[string]any `json:"components"`
			} `json:"outposts"`
		}
		if err := json.Unmarshal(raw, &fleet); err != nil {
			t.Fatal(err)
		}
		var row map[string]any
		for _, o := range fleet.Outposts {
			for _, c := range o.Components {
				if c["component"] == "aimed" {
					row = c
				}
			}
		}
		if row["status"] != "elsewhere" || row["served_by"] != "panel-out" || row["served_by_label"] != simLabel("panel-out") || row["serving"] != false || row["impairment"] != nil || row["fault_choices"] != nil || row["actions"] != nil {
			t.Errorf("%s: GET /simulation has aimed as %v, want only that panel-out answers", who, row)
		}
	}
	// Someone who can open the one that answers still gets its id and its state,
	// and one row for the two.
	var served struct {
		ServedBy, ServedByID, ServedByLabel string
		Activity                            *struct{ Component string }
	}
	raw := s.c.do(s.tok["owner"], http.MethodGet, "/components/aimed/simulation", nil, http.StatusOK)
	if err := json.Unmarshal([]byte(strings.NewReplacer("served_by_id", "ServedByID", "served_by_label", "ServedByLabel", "served_by", "ServedBy").Replace(string(raw))), &served); err != nil {
		t.Fatal(err)
	}
	if served.ServedBy != "panel-out" || served.ServedByLabel != simLabel("panel-out") || served.ServedByID != s.ids["panel-out"] || served.Activity == nil || served.Activity.Component != "panel-out" {
		t.Errorf("the owner reads aimed as %s, want panel-out's own simulation", raw)
	}
}

// TestOnePersonCannotFloodASimulator: a person holds only so many operations open
// at once (#4076). Past it they get a 429, and nothing more is sent or audited;
// someone else still fires, and so do they once theirs are answered.
func TestOnePersonCannotFloodASimulator(t *testing.T) {
	t.Parallel()
	s := newSimScopeStack(t)
	const inFlight = 2
	hold := make(chan struct{})
	answer := sync.OnceFunc(func() { close(hold) })
	t.Cleanup(answer) // before the server closes, which waits for what is held
	s.hub.mu.Lock()
	s.hub.hold = hold
	s.hub.mu.Unlock()
	fire := func(who string) int {
		code, _ := s.c.send(s.tok[who], http.MethodPost, "/components/panel-in/simulation:fire", map[string]any{"surface": s.surface, "command": "GET INPUT"})
		return code
	}
	got := make(chan int, inFlight)
	for range inFlight {
		go func() { got <- fire("operator on the location") }()
	}
	deadline := time.Now().Add(20 * time.Second)
	for s.hub.count() < inFlight {
		if time.Now().After(deadline) {
			t.Fatalf("%d operations reached the simulator, want %d", s.hub.count(), inFlight)
		}
		time.Sleep(20 * time.Millisecond)
	}
	s.hub.mu.Lock()
	s.hub.hold = nil
	s.hub.mu.Unlock()
	if code := fire("operator on the location"); code != http.StatusTooManyRequests {
		t.Errorf("operation %d at once = %d, want 429", inFlight+1, code)
	}
	if n := s.hub.count(); n != inFlight {
		t.Errorf("%d operations sent, want %d", n, inFlight)
	}
	if n := s.audited("fire", "sim_operation", s.ids["panel-in"]); n != inFlight {
		t.Errorf("%d operations audited, want %d", n, inFlight)
	}
	if code := fire("operator on the component"); code != http.StatusOK {
		t.Errorf("someone else's operation = %d, want 200", code)
	}
	answer()
	for range inFlight {
		if code := <-got; code != http.StatusOK {
			t.Errorf("a held operation = %d, want 200", code)
		}
	}
	if code := fire("operator on the location"); code != http.StatusOK {
		t.Errorf("an operation once theirs were answered = %d, want 200", code)
	}
}

// TestAnEndpointIsAimedOnlyAtASimulationInReach holds the last point of
// ADR-4076: an endpoint, new or edited, is not aimed at a simulated address that
// a component outside the caller's reach already uses. The refusal names no
// component and changes nothing. An address off the simulated block is never
// refused, since real components may share one.
func TestAnEndpointIsAimedOnlyAtASimulationInReach(t *testing.T) {
	t.Parallel()
	s := newSimScopeStack(t)
	ctx := context.Background()
	all := scope.Set{All: true}
	outpost, out := "site-a", s.ids["panel-out"]
	// panel-out also has a real address.
	if _, err := s.gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: "http", Component: &out, Outpost: &outpost, Choice: storage.AnyOutpost,
		Params: []byte(`{"target":"10.0.0.5:80"}`)}, all); err != nil {
		t.Fatal(err)
	}
	// panel-out holds its address through a driver too.
	driver, inputs := "telnet-proto", map[string]string{"host": "127.60.0.2"}
	if _, err := s.gw.CreateDriver(ctx, "", storage.Driver{Name: driver, Label: "Telnet Proto", Version: "1.0.0", Spec: []byte(`{"version": 1, "transport": "telnet",
		"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "port", "kind": "number", "default": "23"}],
		"polls": [{"name": "status", "schedule": {"every": "30s"}, "request": {"line": "GET STATUS"},
			"emits": [{"name": "video-input", "extract": {"regex": "^INPUT (\\S+)$"}}]}]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &driver, Component: &out, Outpost: &outpost, Choice: storage.AnyOutpost, Inputs: inputs}, all); err != nil {
		t.Fatal(err)
	}
	target := func(to string) map[string]any { return map[string]any{"target": to} }
	refused := func(who, method, path string, body map[string]any) {
		t.Helper()
		code, raw := s.c.send(s.tok[who], method, path, body)
		var got struct{ Detail string }
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		// Word for word, so the answer is the same whatever the reason is.
		if want := "simulated address 127.60.0.2 is not available to you; choose another"; code != http.StatusForbidden || got.Detail != want {
			t.Errorf("%s: %s %s %v = %d %q, want a 403 %q", who, method, path, body, code, got.Detail, want)
		}
	}
	endpointOf := func(comp string) string { return "/endpoints/" + url.PathEscape(s.ids[comp]+"/tcp") }

	_, before := s.changes()
	for _, who := range []string{"operator on the location", "admin on the location", "deploy on the location", "operator on the component", "viewer everywhere, operator on", "endpoints everywhere, operator on"} {
		for _, to := range []string{"127.60.0.2", "127.60.0.2:8080"} {
			body := map[string]any{"component": s.ids["panel-in"], "transport": "icmp", "outpost": outpost, "params": target(to)}
			if strings.Contains(to, ":") {
				body["transport"] = "ssh"
			}
			refused(who, http.MethodPost, "/endpoints", body)
		}
		// With no outpost it is refused too: a later placement could bring the two together.
		refused(who, http.MethodPost, "/endpoints", map[string]any{"component": s.ids["panel-in"], "transport": "icmp", "params": target("127.60.0.2")})
		// A driver attach gets the same answer, on the same outpost or on none.
		for _, on := range []map[string]any{{"outpost": outpost}, {}} {
			body := map[string]any{"component": s.ids["panel-in"], "driver": driver, "inputs": inputs}
			maps.Copy(body, on)
			refused(who, http.MethodPost, "/endpoints", body)
		}
	}
	for _, who := range []string{"operator on the component", "viewer everywhere, operator on", "endpoints everywhere, operator on"} {
		refused(who, http.MethodPatch, endpointOf("panel-in"), map[string]any{"params": target("127.60.0.2:51325")})
	}
	// A simulated address has one spelling, for everyone.
	for _, to := range []string{"[::ffff:127.60.0.2]:22", "[::FFFF:7f3c:2]:22", "[127.60.0.2]:22"} {
		s.c.do(s.tok["operator everywhere"], http.MethodPost, "/endpoints", map[string]any{"component": s.ids["panel-in"], "transport": "ssh", "outpost": outpost, "params": target(to)}, http.StatusUnprocessableEntity)
		s.c.do(s.tok["operator everywhere"], http.MethodPatch, endpointOf("panel-in"), map[string]any{"params": target(to)}, http.StatusBadRequest)
	}
	if _, after := s.changes(); after != before {
		t.Errorf("the refusals wrote %d audit rows, want none", after-before)
	}

	// What stays allowed. aimed was given the address before, so an edit that
	// leaves the address alone is no new aim.
	s.c.do(s.tok["operator on aimed"], http.MethodPatch, endpointOf("aimed"), map[string]any{"label": "Aimed"}, http.StatusOK)
	s.c.do(s.tok["operator on aimed"], http.MethodPatch, endpointOf("aimed"), map[string]any{"params": map[string]any{"target": "127.60.0.2:8080", "timeout": "2s"}}, http.StatusOK)
	for _, c := range []struct{ who, comp, transport, to string }{
		{"operator on aimed and its host", "aimed", "https", "127.60.0.2:443"},
		{"operator on the location", "panel-in", "icmp", "127.60.0.1"},
		{"operator on the location", "aimed", "icmp", "127.60.0.1"},
		{"deploy on the location", "aimed", "ssh", "127.60.0.1:22"},
		{"operator on the component", "panel-in", "http", "10.0.0.5:80"},
		{"operator on the component", "panel-in", "ssh", "127.60.0.9:22"},
		{"endpoints everywhere, operator on", "panel-out", "icmp", "127.60.0.2"},
		{"operator everywhere", "panel-in", "https", "127.60.0.2:443"},
	} {
		s.c.do(s.tok[c.who], http.MethodPost, "/endpoints", map[string]any{"component": s.ids[c.comp], "transport": c.transport, "outpost": outpost, "params": target(c.to)}, http.StatusCreated)
	}
}

// lateAim is a gateway where one more endpoint takes a simulated address just
// after the addresses in use were read.
type lateAim struct {
	*storage.PG
	take func()
}

func (g *lateAim) SimAddressesInUse(ctx context.Context) (map[string]bool, error) {
	used, err := g.PG.SimAddressesInUse(ctx)
	g.take()
	return used, err
}

// TestAPlannedSimulatedAddressIsCheckedAgain: adding a simulated component or
// system takes an address that was free when it was planned. When it no longer is
// at the write, the add is refused and lands nothing.
func TestAPlannedSimulatedAddressIsCheckedAgain(t *testing.T) {
	t.Parallel()
	s := newSimScopeStack(t)
	storagetest.CreateShippedStandards(t, s.gw)
	ctx, all, outpost, in := context.Background(), scope.Set{All: true}, "site-a", s.ids["panel-in"]
	panel, _ := lineProtocolProduct(t, ctx, s.gw)
	var transport, address string
	gw := &lateAim{PG: s.gw, take: func() {
		if _, err := s.gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: transport, Component: &in, Outpost: &outpost, Choice: storage.AnyOutpost,
			Params: []byte(`{"target":"` + address + `:8080"}`)}, all); err != nil {
			t.Error(err)
		}
	}}
	srv := httptest.NewServer(api.NewHandler(gw, api.WithSimHub(s.hub)))
	t.Cleanup(srv.Close)
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	count := func() int {
		comps, err := s.gw.ListComponents(ctx, all)
		if err != nil {
			t.Fatal(err)
		}
		systems, err := s.gw.ListSystems(ctx, all)
		if err != nil {
			t.Fatal(err)
		}
		return len(comps) + len(systems)
	}
	before := count()
	for _, add := range []struct {
		transport, address, path string
		body                     map[string]any
	}{
		{"http", "127.60.0.3", "/outposts/site-a/simulation/components", map[string]any{"name": "late", "product": panel}},
		{"ssh", "127.60.0.4", "/outposts/site-a/simulation/systems", map[string]any{"standard": "meeting-room", "system_type": "meeting"}},
	} {
		transport, address = add.transport, add.address
		body := string(c.do(s.tok["owner"], http.MethodPost, add.path, add.body, http.StatusConflict))
		if !strings.Contains(body, "simulated address "+add.address+" is not available") {
			t.Errorf("%s = %s, want %s not available", add.path, body, add.address)
		}
		if n := count(); n != before {
			t.Errorf("%s left %d rows", add.path, n-before)
		}
	}
}

// TestAFaultLeftOnAnAimedComponentIsNotShown: a fault stored on a component before
// another one's simulation came to answer for it is applied by nothing, so nobody
// is told it is broken (#4076). It reads broken only where the one that answers is.
func TestAFaultLeftOnAnAimedComponentIsNotShown(t *testing.T) {
	t.Parallel()
	s := newSimScopeStack(t)
	if _, err := s.gw.SetSimImpairment(context.Background(), "", s.ids["aimed"], impair.Impairment{Unplugged: true}); err != nil {
		t.Fatal(err)
	}
	for _, who := range []string{"operator on the location", "operator on aimed", "owner"} {
		for _, path := range []string{"/components/aimed/impairment", "/components/aimed/simulation", "/simulation"} {
			if body := s.c.do(s.tok[who], http.MethodGet, path, nil, http.StatusOK); strings.Contains(string(body), `"unplugged":true`) {
				t.Errorf("%s: GET %s says aimed is unplugged, and nothing applies that: %s", who, path, body)
			}
		}
	}
	// A change made through it clears what was left, so it does not come back
	// broken when it answers for itself again.
	s.c.do(s.tok["viewer everywhere, on the host"], http.MethodPut, "/components/panel-out/impairment", map[string]any{"latency_ms": 5}, http.StatusOK)
	if left, err := s.gw.GetSimImpairment(context.Background(), s.ids["aimed"]); err != nil || !left.Unplugged {
		t.Errorf("a change made to panel-out itself left aimed's own %+v (%v), want it untouched", left, err)
	}
	s.c.do(s.tok["operator on aimed and its host"], http.MethodPut, "/components/aimed/impairment", map[string]any{}, http.StatusOK)
	if left, err := s.gw.GetSimImpairment(context.Background(), s.ids["aimed"]); err != nil || !left.IsZero() {
		t.Errorf("repaired through the one that answers, aimed still holds %+v (%v)", left, err)
	}
	if n := s.audited("update", "sim_impairment", s.ids["aimed"]); n != 2 {
		t.Errorf("%d audit rows on aimed, want its break and its clear", n)
	}

	// On two outposts, both that answer take the change, whichever outpost its
	// first endpoint is on: panel-out answers for each on site-a, and it answers
	// for itself on site-b.
	ctx, all, tower := context.Background(), scope.Set{All: true}, "tower"
	siteA, siteB := "site-a", "site-b"
	if _, err := s.gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: siteB}, all, all); err != nil {
		t.Fatal(err)
	}
	panel, _ := lineProtocolProduct(t, ctx, s.gw)
	for name, first := range map[string]string{"split-a": siteA, "split-b": siteB} {
		split, err := s.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: name, ProductName: &panel, LocationName: &tower}, all, all, all, all, all)
		if err != nil {
			t.Fatal(err)
		}
		own := map[string]string{siteA: "127.60.0.13:51325", siteB: "127.60.0.14:51325"}[first]
		for _, outpost := range []string{siteA, siteB} {
			target, transport := own, "udp"
			if outpost == siteA {
				target = "127.60.0.2:51325"
			}
			if outpost == first {
				transport = "tcp" // named for its transport, so it is the first
			}
			if _, err := s.gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: transport, Component: &split.ID, Outpost: &outpost, Choice: storage.AnyOutpost, Params: []byte(`{"target":"` + target + `"}`)}, all); err != nil {
				t.Fatal(err)
			}
		}
		for _, latency := range []int{7, 0} { // a break, then the repair
			s.c.do(s.tok["owner"], http.MethodPut, "/components/"+name+"/impairment", map[string]any{"latency_ms": latency}, http.StatusOK)
			for _, id := range []string{s.ids["panel-out"], split.ID} {
				if got, err := s.gw.GetSimImpairment(ctx, id); err != nil || !got.Equal(impair.Impairment{LatencyMs: latency}.Normalized()) {
					t.Errorf("latency %d set through %s: %s reads %+v (%v), want the same on both", latency, name, id, got, err)
				}
			}
		}
	}
}

// scopeCounter counts the scope checks a request makes.
type scopeCounter struct {
	*storage.PG
	n atomic.Int64
}

func (c *scopeCounter) InScopeIDs(ctx context.Context, kind string, ids []string, set scope.Set) (map[string]bool, error) {
	c.n.Add(1)
	return c.PG.InScopeIDs(ctx, kind, ids, set)
}

// TestTheSimulationListChecksItsActionsOnce: the console polls the list each
// second, so what each row offers is worked out once for the whole list and not
// again for every outpost.
func TestTheSimulationListChecksItsActionsOnce(t *testing.T) {
	t.Parallel()
	s := newSimScopeStack(t)
	ctx, all, tower := context.Background(), scope.Set{All: true}, "tower"
	outpost := "site-b"
	if _, err := s.gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: outpost}, all, all); err != nil {
		t.Fatal(err)
	}
	panel, _ := lineProtocolProduct(t, ctx, s.gw)
	cmp, err := s.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "panel-b", ProductName: &panel, LocationName: &tower}, all, all, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: "tcp", Component: &cmp.ID, Outpost: &outpost, Choice: storage.AnyOutpost, Params: []byte(`{"target":"127.60.0.9:51325"}`)}, all); err != nil {
		t.Fatal(err)
	}
	// aimed is served by both outposts: panel-out answers for it on site-a, where
	// a change to it lands, and it answers for itself on site-b.
	aimed := s.ids["aimed"]
	if _, err := s.gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: "udp", Component: &aimed, Outpost: &outpost, Choice: storage.AnyOutpost, Params: []byte(`{"target":"127.60.0.8:51325"}`)}, all); err != nil {
		t.Fatal(err)
	}
	s.hub.Pulled(outpost, collection.SimCapabilities{}, []string{cmp.ID, aimed})
	gw := &scopeCounter{PG: s.gw}
	srv := httptest.NewServer(api.NewHandler(gw, api.WithSimHub(s.hub)))
	t.Cleanup(srv.Close)
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	c.do(s.tok["operator on the location"], http.MethodGet, "/simulation", nil, http.StatusOK)
	gw.n.Store(0)
	body := string(c.do(s.tok["operator on the location"], http.MethodGet, "/simulation", nil, http.StatusOK))
	if !strings.Contains(body, `"site-a"`) || !strings.Contains(body, `"site-b"`) || strings.Count(body, `"actions":["update"]`) != 2 {
		t.Errorf("want both outposts, and a change offered on panel-in and panel-b alone: %s", body)
	}
	if n := gw.n.Load(); n != 2 {
		t.Errorf("%d scope checks over two outposts, want 2 however many there are", n)
	}
	c.do(s.tok["operator on the location"], http.MethodPut, "/components/aimed/impairment", map[string]any{"unplugged": true}, http.StatusForbidden)
}

// TestAChangeIsOfferedWhereItIsTaken: a component on two outposts may answer for
// itself on the one a change lands on and be answered for by another component on
// the other. Every list, the component's own read and the change make one check
// over both (#4076), whichever outpost the list is of.
func TestAChangeIsOfferedWhereItIsTaken(t *testing.T) {
	t.Parallel()
	s := newSimScopeStack(t)
	ctx, all, tower := context.Background(), scope.Set{All: true}, "tower"
	siteA, siteB, panelIn := "site-a", "site-b", "panel-in"
	if _, err := s.gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: siteB}, all, all); err != nil {
		t.Fatal(err)
	}
	panel, _ := lineProtocolProduct(t, ctx, s.gw)
	cmp, err := s.gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "panel-both", ProductName: &panel, LocationName: &tower, ParentName: &panelIn}, all, all, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []struct {
		transport, target string
		outpost           *string
	}{{"tcp", "127.60.0.11:51325", &siteB}, {"udp", "127.60.0.2:51325", &siteA}} {
		if _, err := s.gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: e.transport, Component: &cmp.ID, Outpost: e.outpost, Choice: storage.AnyOutpost, Params: []byte(`{"target":"` + e.target + `"}`)}, all); err != nil {
			t.Fatal(err)
		}
	}
	s.hub.Pulled(siteB, collection.SimCapabilities{}, []string{cmp.ID})
	type row struct {
		ComponentID string   `json:"component_id"`
		Actions     []string `json:"actions"`
	}
	for who, may := range map[string]bool{"operator on the location": false, "viewer everywhere, operator on": false, "operator everywhere": true} {
		var list struct {
			Outposts []struct {
				Components []row `json:"components"`
			} `json:"outposts"`
		}
		if err := json.Unmarshal(s.c.do(s.tok[who], http.MethodGet, "/simulation", nil, http.StatusOK), &list); err != nil {
			t.Fatal(err)
		}
		rows := 0
		for _, o := range list.Outposts {
			for _, r := range o.Components {
				if r.ComponentID != cmp.ID {
					continue
				}
				if rows++; (len(r.Actions) > 0) != may {
					t.Errorf("%s: the list offers %v on panel-both, want a change offered: %t", who, r.Actions, may)
				}
			}
		}
		if rows == 0 {
			t.Errorf("%s: panel-both is not in the list", who)
		}
		// One outpost's own list holds a part of what the check reads.
		if who != "operator on the location" {
			var one struct {
				Devices []row `json:"devices"`
			}
			if err := json.Unmarshal(s.c.do(s.tok[who], http.MethodGet, "/outposts/site-b/simulation", nil, http.StatusOK), &one); err != nil {
				t.Fatal(err)
			}
			if len(one.Devices) != 1 || one.Devices[0].ComponentID != cmp.ID || (len(one.Devices[0].Actions) > 0) != may {
				t.Errorf("%s: site-b's list reads %+v, want panel-both with a change offered: %t", who, one.Devices, may)
			}
		}
		var own struct {
			Activity row `json:"activity"`
		}
		if err := json.Unmarshal(s.c.do(s.tok[who], http.MethodGet, "/components/panel-both/simulation", nil, http.StatusOK), &own); err != nil {
			t.Fatal(err)
		}
		if (len(own.Activity.Actions) > 0) != may {
			t.Errorf("%s: panel-both's own read offers %v, want a change offered: %t", who, own.Activity.Actions, may)
		}
		want := http.StatusForbidden
		if may {
			want = http.StatusOK
		}
		s.c.do(s.tok[who], http.MethodPut, "/components/panel-both/impairment", map[string]any{"unplugged": true}, want)
	}
}

// TestAPlannedSystemIsAimedOnlyAtASimulationInReach: a planned system's
// endpoints are held to the same reach rule as POST /endpoints (ADR-4076), with
// the caller's simulation:update, so a person who may create endpoints
// everywhere but change one component's simulation is refused here too.
func TestAPlannedSystemIsAimedOnlyAtASimulationInReach(t *testing.T) {
	t.Parallel()
	s := newSimScopeStack(t)
	ctx, all, outpost := context.Background(), scope.Set{All: true}, "site-a"
	panel, _ := lineProtocolProduct(t, ctx, s.gw)
	tower := "tower"
	plan := func(to, tag string) storage.Plan {
		return storage.Plan{Systems: []storage.PlannedSystem{{
			System: storage.SystemSpec{Name: "planned-" + strings.NewReplacer(".", "-").Replace(to) + tag, LocationName: &tower},
			Components: []storage.PlannedComponent{{
				Component: storage.ComponentSpec{Name: "planned-panel-" + strings.NewReplacer(".", "-").Replace(to) + tag, ProductName: &panel},
				Endpoints: []storage.EndpointSpec{{Transport: "icmp", Outpost: &outpost, Params: []byte(`{"target":"` + to + `"}`)}},
			}},
		}}}
	}
	scopes := func(sim scope.Set) storage.PlanScopes {
		return storage.PlanScopes{LocationCreate: all, LocationRead: all, SystemCreate: all, SystemRead: all, SystemUpdate: all,
			ComponentCreate: all, ComponentRead: all, ComponentUpdate: all, EndpointCreate: all, SecretRead: all, SecretBind: all,
			SecretAdmin: scope.Set{All: true}, SimulationUpdate: sim}
	}
	// Operator on the tower: the new component sits there, panel-out does not.
	own := scope.Set{Resource: "component", LocationIDs: []string{entityID(t, s.c, s.tok["owner"], "/locations", tower)}}
	_, err := s.gw.CreatePlan(ctx, "", plan("127.60.0.2", ""), scopes(own))
	if !errors.Is(err, storage.ErrSimAddressOutOfReach) {
		t.Fatalf("a plan aimed at another component's simulated address, err = %v, want ErrSimAddressOutOfReach", err)
	}
	if _, err := s.gw.CreatePlan(ctx, "", plan("127.60.0.77", ""), scopes(own)); err != nil {
		t.Errorf("a plan aimed at a free simulated address: %v", err)
	}
	if _, err := s.gw.CreatePlan(ctx, "", plan("127.60.0.2", "-b"), scopes(all)); err != nil {
		t.Errorf("a plan by someone whose simulation:update is everywhere: %v", err)
	}
}
