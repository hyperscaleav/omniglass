package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// outpostChoice is two locations, each with an outpost bound to it and a panel
// placed in it, and a person for each shipped role at each reach.
//
//	hq (edge-1)
//	  hq-room    panel-hq, with an unpinned icmp endpoint
//	annex (edge-2)
//	             panel-annex
type outpostChoice struct {
	*instFixture
	tok        map[string]string
	outpostIDs map[string]string
	endpoint   string
	// product is one whose driver attaches, for the systems made with components.
	product    string
	components map[string]string
}

const noSuchOutpost = "edge-nowhere"

var shippedRoles = []string{"guest", "viewer", "operator", "deploy", "admin", "owner"}

func newOutpostChoice(t *testing.T) *outpostChoice {
	t.Helper()
	f := &outpostChoice{instFixture: newInstFixture(t), tok: map[string]string{}, outpostIDs: map[string]string{}, components: map[string]string{}}
	all := scope.Set{All: true}
	f.c.do(f.owner, http.MethodPost, "/outposts", map[string]any{"name": "edge-2"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/locations", map[string]any{"name": "hq-room", "location_type": "room", "parent": "hq"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPut, "/locations/hq/outpost-binding", map[string]any{"outpost": "edge-1"}, http.StatusOK)
	f.c.do(f.owner, http.MethodPut, "/locations/annex/outpost-binding", map[string]any{"outpost": "edge-2"}, http.StatusOK)
	for name, at := range map[string]string{"panel-hq": "hq.hq-room", "panel-annex": "annex"} {
		at := at
		cmp, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: name, LocationName: &at}, all, all, all, all, all)
		if err != nil {
			t.Fatal(err)
		}
		f.components[name] = cmp.ID
	}
	var ep struct {
		ID string `json:"id"`
	}
	decodeBinding(t, f.c.do(f.owner, http.MethodPost, "/endpoints", map[string]any{"component": f.components["panel-hq"], "transport": "icmp",
		"params": map[string]any{"target": "10.30.0.5"}}, http.StatusCreated), &ep)
	f.endpoint = ep.ID
	for _, name := range []string{"edge-1", "edge-2"} {
		var id string
		if err := f.conn.QueryRow(f.ctx, `select user_id::text from outpost where name = $1`, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		f.outpostIDs[name] = id
	}
	f.product, _ = lineProtocolProduct(t, f.ctx, f.gw.(*storage.PG))
	f.c.do(f.owner, http.MethodPost, "/standards", map[string]any{"name": "huddle", "label": "Huddle"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPatch, "/standards/local/huddle/slots/touch", map[string]any{
		"label": "Touch", "quorum": 1, "accepted_types": []string{"touch-panel"}, "pinned_products": []string{f.product},
	}, http.StatusOK)

	hq := f.locationID("hq")
	for _, role := range shippedRoles {
		f.tok[role+" everywhere"] = userWithGrants(t, f.ctx, f.dsn, "choice-all-"+role, []grant{{role: role, scopeKind: "all"}})
		if role == "owner" {
			continue // an owner grant is always the whole install
		}
		f.tok[role+" on the location"] = userWithGrants(t, f.ctx, f.dsn, "choice-loc-"+role, []grant{{role: role, scopeKind: "location", scopeID: hq}})
		f.tok[role+" on the component"] = userWithGrants(t, f.ctx, f.dsn, "choice-comp-"+role, []grant{{role: role, scopeKind: "component", scopeID: f.components["panel-hq"]}})
	}
	return f
}

// outpostRoute is one route that takes an outpost, asked to use ref.
type outpostRoute struct {
	name         string
	method, path string
	body         func(ref string) map[string]any
	// ok is the status when the choice is taken.
	ok int
}

func (f *outpostChoice) routes() []outpostRoute {
	system := func(ref string) map[string]any {
		return map[string]any{"standard_id": "huddle", "location": "hq", "system_type_id": "meeting", "outpost": ref,
			"slots": map[string]any{"touch": map[string]any{"product": f.product, "attach": []map[string]string{{"host": "10.30.0.9"}}}}}
	}
	binding := func(ref string) map[string]any { return map[string]any{"outpost": ref} }
	return []outpostRoute{
		{"create an endpoint", http.MethodPost, "/endpoints", func(ref string) map[string]any {
			return map[string]any{"component": f.components["panel-hq"], "transport": "tcp", "outpost": ref, "params": map[string]any{"target": "10.30.0.5:22"}}
		}, http.StatusCreated},
		{"edit an endpoint", http.MethodPatch, "/endpoints/" + f.endpoint, binding, http.StatusOK},
		{"create a system", http.MethodPost, "/systems", system, http.StatusCreated},
		{"create systems", http.MethodPost, "/systems:batchCreate", func(ref string) map[string]any {
			return map[string]any{"requests": []map[string]any{system(ref)}}
		}, http.StatusCreated},
		{"bind a location", http.MethodPut, "/locations/hq/outpost-binding", binding, http.StatusOK},
		{"bind a component", http.MethodPut, "/components/" + f.components["panel-hq"] + "/outpost-binding", binding, http.StatusOK},
		{"bind the platform", http.MethodPut, "/platform/outpost-binding", binding, http.StatusOK},
	}
}

// reset puts the placement back as the set-up left it.
func (f *outpostChoice) reset() {
	f.t.Helper()
	for _, q := range []string{
		`delete from outpost_binding where owner_kind <> 'location'`,
		`update outpost_binding set outpost_id = (select user_id from outpost where name = 'edge-1') where location_id = (select id from location where name = 'hq')`,
		`delete from task where endpoint_id in (select id from endpoint where id <> '` + f.endpoint + `')`,
		`delete from endpoint where id <> '` + f.endpoint + `'`,
		`update endpoint set outpost_id = null, pinned_to_server = false`,
	} {
		if _, err := f.conn.Exec(f.ctx, q); err != nil {
			f.t.Fatalf("%s: %v", q, err)
		}
	}
}

// TestAnOutpostIsChosenFromThoseThatServeYourPlaces holds ADR-4190 on every
// route that takes an outpost, for every shipped role: a person names an outpost
// that serves a place they can open, any other name answers word for word as one
// that does not exist, and someone who reads outposts fleet-wide names any.
func TestAnOutpostIsChosenFromThoseThatServeYourPlaces(t *testing.T) {
	t.Parallel()
	f := newOutpostChoice(t)
	const (
		no    = "refused by permission" // a 403 whatever the name
		gone  = "not theirs to open"    // a 404 for the location, whatever the name
		yours = "one that serves you"
		any   = "any"
	)
	// What each person may do, in the order of routes(): create an endpoint, edit
	// one, create a system, create systems, bind a location, a component, the
	// platform.
	want := map[string][]string{
		"guest on the location":     {no, no, no, no, no, no, no},
		"guest on the component":    {no, no, no, no, no, no, no},
		"guest everywhere":          {no, no, no, no, no, no, no},
		"viewer on the location":    {no, no, no, no, no, no, no},
		"viewer on the component":   {no, no, no, no, no, no, no},
		"viewer everywhere":         {no, no, no, no, no, no, no},
		"operator on the location":  {yours, yours, no, no, no, yours, no},
		"operator on the component": {yours, yours, no, no, no, yours, no},
		"operator everywhere":       {any, any, no, no, no, any, no},
		"deploy on the location":    {yours, yours, yours, yours, yours, yours, no},
		"deploy on the component":   {yours, yours, no, no, gone, yours, no},
		"deploy everywhere":         {any, any, any, any, any, any, no},
		"admin on the location":     {yours, yours, yours, yours, yours, yours, no},
		"admin on the component":    {yours, yours, no, no, gone, yours, no},
		"admin everywhere":          {any, any, any, any, any, any, any},
		"owner everywhere":          {any, any, any, any, any, any, any},
	}
	if len(want) != len(f.tok) {
		t.Fatalf("%d people have an expectation, %d exist", len(want), len(f.tok))
	}
	stored := func() string {
		t.Helper()
		var s string
		if err := f.conn.QueryRow(f.ctx, `select concat_ws(' ', (select count(*) from endpoint), (select count(*) from system), (select count(*) from component),
			(select count(*) from audit_log where resource in ('endpoint', 'outpost_binding', 'system', 'component')),
			(select string_agg(concat_ws(':', owner_kind, outpost_id), ',' order by id) from outpost_binding),
			(select string_agg(concat_ws(':', id, outpost_id), ',' order by id) from endpoint))`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	for who, expect := range want {
		for i, r := range f.routes() {
			t.Run(who+"/"+r.name, func(t *testing.T) {
				f.t, f.c.t = t, t
				f.reset()
				before := stored()
				missCode, miss := f.c.send(f.tok[who], r.method, r.path, r.body(noSuchOutpost))
				wantMiss := http.StatusUnprocessableEntity
				switch expect[i] {
				case no:
					wantMiss = http.StatusForbidden
				case gone:
					wantMiss = http.StatusNotFound
				}
				if missCode != wantMiss {
					t.Fatalf("an outpost that does not exist = %d %s, want %d", missCode, miss, wantMiss)
				}
				if expect[i] != any {
					// By name and by id, the other outpost is no outpost.
					for _, ref := range []string{"edge-2", f.outpostIDs["edge-2"]} {
						if code, raw := f.c.send(f.tok[who], r.method, r.path, r.body(ref)); code != missCode || string(raw) != string(miss) {
							t.Errorf("an outpost that serves none of their places = %d %s, want the answer for one that does not exist: %d %s", code, raw, missCode, miss)
						}
					}
				}
				if after := stored(); after != before {
					t.Errorf("a refusal changed what is stored:\n%s\n%s", before, after)
				}
				if expect[i] == no || expect[i] == gone {
					if code, raw := f.c.send(f.tok[who], r.method, r.path, r.body("edge-1")); code != wantMiss {
						t.Errorf("without the right to change it = %d %s, want %d", code, raw, wantMiss)
					}
					return
				}
				if code, raw := f.c.send(f.tok[who], r.method, r.path, r.body("edge-1")); code != r.ok {
					t.Errorf("the outpost that serves their place = %d %s, want %d", code, raw, r.ok)
				}
				if expect[i] == any {
					f.reset()
					if code, raw := f.c.send(f.tok[who], r.method, r.path, r.body("edge-2")); code != r.ok {
						t.Errorf("any outpost, for a fleet-wide reader = %d %s, want %d", code, raw, r.ok)
					}
				}
			})
		}
	}
}

// TestWhatServesAPlace holds what counts as serving (ADR-4190): the outpost a
// location or a component resolves to, a binding above it included, and one an
// endpoint there is pinned to. The server serving a place offers no outpost.
func TestWhatServesAPlace(t *testing.T) {
	t.Parallel()
	f := newOutpostChoice(t)
	room := userWithGrants(t, f.ctx, f.dsn, "choice-room", []grant{{role: "deploy", scopeKind: "location", scopeID: entityID(t, f.c, f.owner, "/locations", "hq-room")}})
	onPanel := f.tok["operator on the component"]
	binds := func(tok, path, ref string, want int) {
		t.Helper()
		f.c.do(tok, http.MethodPut, path, map[string]any{"outpost": ref}, want)
	}
	const refused = http.StatusUnprocessableEntity
	roomBinding, panelBinding := "/locations/hq-room/outpost-binding", "/components/"+f.components["panel-hq"]+"/outpost-binding"

	// Bound on the location above, which this person cannot open.
	binds(room, roomBinding, "edge-2", refused)
	binds(room, roomBinding, "edge-1", http.StatusOK)
	f.c.do(room, http.MethodDelete, roomBinding, nil, http.StatusNoContent)

	// An endpoint in the place pinned to it.
	f.c.do(f.owner, http.MethodPatch, "/endpoints/"+f.endpoint, map[string]any{"outpost": "edge-2"}, http.StatusOK)
	binds(room, roomBinding, "edge-2", http.StatusOK)
	f.c.do(room, http.MethodDelete, roomBinding, nil, http.StatusNoContent)
	// Leaving a pin as it is chooses nothing, and taking it off is always allowed.
	f.c.do(onPanel, http.MethodPatch, "/endpoints/"+f.endpoint, map[string]any{"outpost": "edge-2", "label": "Panel"}, http.StatusOK)
	f.c.do(onPanel, http.MethodPatch, "/endpoints/"+f.endpoint, map[string]any{"outpost": ""}, http.StatusOK)
	f.c.do(onPanel, http.MethodPatch, "/endpoints/"+f.endpoint, map[string]any{"outpost": "edge-2"}, refused)
	binds(room, roomBinding, "edge-2", refused)

	// The component's own binding, which covers the location's.
	binds(f.owner, panelBinding, "edge-2", http.StatusOK)
	f.c.do(onPanel, http.MethodPatch, "/endpoints/"+f.endpoint, map[string]any{"outpost": "edge-1"}, refused)
	f.c.do(onPanel, http.MethodPatch, "/endpoints/"+f.endpoint, map[string]any{"outpost": "edge-2"}, http.StatusOK)
	f.reset()

	// The platform's, where nothing nearer is bound.
	f.c.do(f.owner, http.MethodDelete, "/locations/hq/outpost-binding", nil, http.StatusNoContent)
	binds(room, roomBinding, "edge-1", refused)
	binds(room, roomBinding, "edge-2", refused)
	binds(f.owner, "/platform/outpost-binding", "edge-2", http.StatusOK)
	binds(room, roomBinding, "edge-1", refused)
	binds(room, roomBinding, "edge-2", http.StatusOK)

	// The server is not an outpost, and saying it collects takes no choice.
	f.c.do(room, http.MethodPut, roomBinding, map[string]any{"server_collects": true}, http.StatusOK)
	binds(room, roomBinding, "edge-2", refused)

	// The binding already there, sent again, is no new choice, even where it
	// serves none of the caller's places. This role may change the platform's
	// value and reads no outpost.
	setter := userWithGrants(t, f.ctx, f.dsn, "choice-setter", []grant{{role: "platform-setter", scopeKind: "all"}})
	binds(setter, "/platform/outpost-binding", "edge-2", http.StatusOK)
	binds(setter, "/platform/outpost-binding", "edge-1", refused)
}

// TestOutpostToolsTakeAFleetWideOutpostRead: running a driver preview through an
// outpost and adding a simulated component or system beside one take an
// outpost:read over the whole fleet, so anyone else gets one answer whatever
// outpost they name.
func TestOutpostToolsTakeAFleetWideOutpostRead(t *testing.T) {
	t.Parallel()
	s := newSimScopeStack(t)
	panel, _ := lineProtocolProduct(t, s.c.ctx, s.gw)
	paths := func(outpost string) []outpostRoute {
		is := func(b map[string]any) func(string) map[string]any { return func(string) map[string]any { return b } }
		return []outpostRoute{
			{"add a component", http.MethodPost, "/outposts/" + outpost + "/simulation/components", is(map[string]any{"name": "one-more", "product": panel, "location": "tower"}), 0},
			{"plan a component", http.MethodGet, "/outposts/" + outpost + "/simulation/components:plan?product=" + panel, is(nil), 0},
			{"add a system", http.MethodPost, "/outposts/" + outpost + "/simulation/systems", is(map[string]any{"standard": "meeting-room", "system_type": "meeting", "location": "tower"}), 0},
		}
	}
	for _, who := range []string{"operator on the location", "deploy on the location", "admin on the location", "operator on the component"} {
		for i, r := range paths("site-a") {
			missing := paths(noSuchOutpost)[i]
			code, raw := s.c.send(s.tok[who], r.method, r.path, r.body(""))
			missCode, miss := s.c.send(s.tok[who], missing.method, missing.path, missing.body(""))
			if code != http.StatusForbidden || missCode != code || string(raw) != string(miss) {
				t.Errorf("%s, %s: an outpost there = %d %s, one that does not exist = %d %s, want the same 403", who, r.name, code, raw, missCode, miss)
			}
		}
	}

	run := newOutpostRunStack(t)
	run.c.do(run.owner, http.MethodPost, "/locations", map[string]any{"name": "tower", "location_type": "building"}, http.StatusCreated)
	run.c.do(run.owner, http.MethodPut, "/locations/tower/outpost-binding", map[string]any{"outpost": "edge-api"}, http.StatusOK)
	tower := entityID(t, run.c, run.owner, "/locations", "tower")
	for _, role := range []string{"operator", "admin"} {
		tok := userWithGrants(t, run.ctx, run.dsn, "preview-"+role, []grant{{role: role, scopeKind: "location", scopeID: tower}})
		answer := func(outpost string) string {
			var body map[string]any
			raw, err := json.Marshal(previewBody)
			if err != nil {
				t.Fatal(err)
			}
			decodeBinding(t, raw, &body)
			body["outpost"] = outpost
			code, out := run.c.send(tok, http.MethodPost, "/drivers:preview", body)
			if code != http.StatusForbidden {
				t.Errorf("%s on the location previews through %s = %d %s, want 403", role, outpost, code, out)
			}
			return fmt.Sprint(code, string(out))
		}
		if there, missing := answer("edge-api"), answer(noSuchOutpost); there != missing {
			t.Errorf("%s: an outpost there answers %s, one that does not exist %s", role, there, missing)
		}
	}
}

// TestEveryRouteThatTakesAnOutpostIsHeld reads the routes that take an outpost
// out of the spec: an outpost field anywhere in a request body, or an outpost in
// the path of a route on something else. A new one fails here until it takes the
// shared check and joins the tests above.
func TestEveryRouteThatTakesAnOutpostIsHeld(t *testing.T) {
	t.Parallel()
	const shared, fleetWide = "the shared check", "an outpost read over the whole fleet"
	want := map[string]string{
		"POST /endpoints":                                    shared,
		"PATCH /endpoints/{endpoint}":                        shared,
		"POST /systems":                                      shared,
		"POST /systems:batchCreate":                          shared,
		"PUT /locations/{name}/outpost-binding":              shared,
		"PUT /components/{name}/outpost-binding":             shared,
		"PUT /platform/outpost-binding":                      shared,
		"POST /drivers:preview":                              fleetWide,
		"POST /outposts/{outpost}/simulation/components":     fleetWide,
		"GET /outposts/{outpost}/simulation/components:plan": fleetWide,
		"POST /outposts/{outpost}/simulation/systems":        fleetWide,
	}
	raw, err := api.OpenAPIJSON(nil)
	if err != nil {
		t.Fatal(err)
	}
	type schema struct {
		Ref        string                     `json:"$ref"`
		Properties map[string]json.RawMessage `json:"properties"`
		Items      json.RawMessage            `json:"items"`
		Additional json.RawMessage            `json:"additionalProperties"`
	}
	var doc struct {
		Paths map[string]map[string]struct {
			Parameters []struct {
				Name string `json:"name"`
			} `json:"parameters"`
			RequestBody struct {
				Content map[string]struct {
					Schema json.RawMessage `json:"schema"`
				} `json:"content"`
			} `json:"requestBody"`
		} `json:"paths"`
		Components struct {
			Schemas map[string]json.RawMessage `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	var takes func(raw json.RawMessage, seen map[string]bool) bool
	takes = func(raw json.RawMessage, seen map[string]bool) bool {
		var s schema
		// additionalProperties is a schema or a boolean; a boolean names nothing.
		if len(raw) == 0 || json.Unmarshal(raw, &s) != nil {
			return false
		}
		if name := s.Ref[strings.LastIndex(s.Ref, "/")+1:]; name != "" {
			if seen[name] {
				return false
			}
			seen[name] = true
			return takes(doc.Components.Schemas[name], seen)
		}
		for field, p := range s.Properties {
			if strings.Contains(field, "outpost") || takes(p, seen) {
				return true
			}
		}
		return takes(s.Items, seen) || takes(s.Additional, seen)
	}
	found := map[string]bool{}
	for path, methods := range doc.Paths {
		for method, op := range methods {
			hit := false
			for _, p := range op.Parameters {
				hit = hit || strings.Contains(p.Name, "outpost")
			}
			for _, c := range op.RequestBody.Content {
				hit = hit || takes(c.Schema, map[string]bool{})
			}
			if hit {
				found[strings.ToUpper(method)+" "+path] = true
			}
		}
	}
	for route := range found {
		if want[route] == "" {
			t.Errorf("%s takes an outpost and is not held to the outposts its caller may choose: take the shared check (chooseOutpost) and add it to the tests here", route)
		}
	}
	for route, by := range want {
		if !found[route] {
			t.Errorf("%s (held by %s) no longer takes an outpost: take it off the list", route, by)
		}
	}
}
