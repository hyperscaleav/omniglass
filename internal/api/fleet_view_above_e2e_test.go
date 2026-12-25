package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The fleet view says where a thing is, with every location above it, even the
// ones its reader may not open (#3888, ADR-3888). A location they may not open
// is its name and its label and nothing else, and nothing in the answer says
// what else is in it.
func TestTheFleetViewNamesEveryLocationAboveWhatItsReaderSees(t *testing.T) {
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

	ids := map[string]string{}
	create := func(base, name, label string, more map[string]any) {
		t.Helper()
		body := map[string]any{"name": name}
		if label != "" {
			body["label"] = label
		}
		for k, v := range more {
			body[k] = v
		}
		var made struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(c.do(owner, http.MethodPost, base, body, http.StatusCreated), &made); err != nil || made.ID == "" {
			t.Fatalf("create %s: %v", name, err)
		}
		ids[name] = made.ID
	}
	// Two campuses, each with a building labelled Main: hq > hq-main > hq-floor >
	// hq-room and a sibling of each level, and north > north-main.
	create("/locations", "hq", "Headquarters", map[string]any{"location_type": "campus"})
	create("/locations", "hq-main", "Main", map[string]any{"location_type": "building", "parent": "hq"})
	create("/locations", "hq-annex", "Secret Annex", map[string]any{"location_type": "building", "parent": "hq"})
	create("/locations", "hq-floor", "Floor 3", map[string]any{"location_type": "floor", "parent": "hq-main"})
	create("/locations", "hq-attic", "Secret Attic", map[string]any{"location_type": "floor", "parent": "hq-main"})
	create("/locations", "hq-room", "Room 301", map[string]any{"location_type": "room", "parent": "hq-floor"})
	create("/locations", "hq-vault", "Secret Vault", map[string]any{"location_type": "room", "parent": "hq-floor"})
	create("/locations", "north", "North Campus", map[string]any{"location_type": "campus"})
	create("/locations", "north-main", "Main", map[string]any{"location_type": "building", "parent": "north"})
	create("/systems", "boardroom", "Boardroom AV", map[string]any{"location": "hq-room"})
	create("/systems", "other", "Secret System", map[string]any{"location": "hq-room"})
	create("/systems", "lobby", "Lobby AV", map[string]any{"location": "north-main"})
	create("/systems", "floating", "Floating AV", nil)
	create("/components", "mic", "Table Mic", map[string]any{"product": "generic-device", "location": "hq-room", "system": "other"})
	create("/components", "spare", "Secret Spare", map[string]any{"product": "generic-device", "location": "hq-room"})
	c.do(owner, http.MethodPost, "/tags", map[string]any{"name": "above-key"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/locations/hq:setTag", map[string]any{"key": "above-key", "value": "secret-tag"}, http.StatusOK)
	c.do(owner, http.MethodPost, "/components/spare/alarms", map[string]any{"severity": "high", "message": "Secret alarm"}, http.StatusCreated)
	tick(t, ctx, gw)

	ref := func(name, label string) map[string]any { return map[string]any{"name": name, "label": label} }
	open := func(name, label string) map[string]any {
		return map[string]any{"name": name, "label": label, "id": ids[name]}
	}
	hq, hqMain, floor, room := ref("hq", "Headquarters"), ref("hq-main", "Main"), ref("hq-floor", "Floor 3"), ref("hq-room", "Room 301")
	on := func(name string, grants ...grant) string { return userWithGrants(t, ctx, dsn, name, grants) }
	at := func(kind, name string) grant { return grant{role: "viewer", scopeKind: kind, scopeID: ids[name]} }

	for _, tc := range []struct {
		who, tok string
		// above, by the name of the row it stands beside; the rows are all the
		// answer holds of each kind.
		locations, systems, components map[string][]map[string]any
		// refused are the locations named above, still refused by their own read.
		refused []string
	}{
		{
			who: "one system", tok: on("system-reader", at("system", "boardroom")),
			systems: map[string][]map[string]any{"boardroom": {hq, hqMain, floor, room}},
			refused: []string{"hq", "hq-main", "hq-floor", "hq-room"},
		},
		{
			who: "one component", tok: on("component-reader", at("component", "mic")),
			components: map[string][]map[string]any{"mic": {hq, hqMain, floor, room}},
			refused:    []string{"hq", "hq-main", "hq-floor", "hq-room"},
		},
		{
			who: "a location partway down", tok: on("location-reader", at("location", "hq-floor")),
			locations:  map[string][]map[string]any{"hq-floor": {hq, hqMain}, "hq-room": nil, "hq-vault": nil},
			systems:    map[string][]map[string]any{"boardroom": nil, "other": nil},
			components: map[string][]map[string]any{"spare": nil},
			refused:    []string{"hq", "hq-main"},
		},
		{
			who: "two systems whose buildings share a label", tok: on("two-systems", at("system", "boardroom"), at("system", "lobby")),
			systems: map[string][]map[string]any{
				"boardroom": {hq, hqMain, floor, room},
				"lobby":     {ref("north", "North Campus"), ref("north-main", "Main")},
			},
			refused: []string{"hq-main", "north-main"},
		},
		{
			// The top alone and a system far below it: the run between the two is
			// closed, and it starts at the one they can open.
			who: "the campus alone and a system below", tok: on("gap-reader", grant{role: "viewer", scopeKind: "location", scopeID: ids["hq"], scopeOp: "self"}, at("system", "boardroom")),
			locations: map[string][]map[string]any{"hq": nil},
			systems:   map[string][]map[string]any{"boardroom": {open("hq", "Headquarters"), hqMain, floor, room}},
			refused:   []string{"hq-main", "hq-floor", "hq-room"},
		},
	} {
		raw := c.do(tc.tok, http.MethodGet, "/views/fleet", nil, http.StatusOK)
		got := fleetAbove(t, raw)
		for kind, want := range map[string]map[string][]map[string]any{"locations": tc.locations, "systems": tc.systems, "components": tc.components} {
			if len(got[kind]) != len(want) {
				t.Errorf("%s: %s = %v, want exactly %v", tc.who, kind, got[kind], want)
			}
			for name, above := range want {
				id := ids[name]
				if g, ok := got[kind][id]; !ok || !reflect.DeepEqual(g, above) {
					t.Errorf("%s: %s %s above = %v (present %v), want %v", tc.who, kind, name, g, ok, above)
				}
			}
		}
		// Nothing else of a closed location, in the whole answer: its id, the
		// words of a sibling, its tags, or what else it holds.
		for _, name := range tc.refused {
			if strings.Contains(string(raw), ids[name]) {
				t.Errorf("%s: the answer holds the id of %s, which its reader may not open: %s", tc.who, name, raw)
			}
			for _, by := range []string{name, ids[name]} {
				if st, body := c.send(tc.tok, http.MethodGet, "/locations/"+by, nil); st != http.StatusNotFound {
					t.Errorf("%s: GET /locations/%s = %d %s, want 404", tc.who, by, st, body)
				}
			}
		}
		if tc.locations == nil {
			for _, word := range []string{"Secret", "secret", "hq-annex", "hq-attic", "hq-vault", "campus", "outage"} {
				if strings.Contains(string(raw), word) {
					t.Errorf("%s: the answer says %q, a fact of a location its reader may not open: %s", tc.who, word, raw)
				}
			}
		}
		// The other readers of a location list say no more than they did.
		var l struct {
			Locations []struct {
				ID string `json:"id"`
			} `json:"locations"`
		}
		if err := json.Unmarshal(c.do(tc.tok, http.MethodGet, "/locations", nil, http.StatusOK), &l); err != nil || len(l.Locations) != len(tc.locations) {
			t.Errorf("%s: GET /locations = %+v, %v, want %d", tc.who, l, err, len(tc.locations))
		}
		var s struct {
			Locations []any `json:"locations"`
		}
		if err := json.Unmarshal(c.do(tc.tok, http.MethodGet, "/search?q=main", nil, http.StatusOK), &s); err != nil || len(s.Locations) != 0 {
			t.Errorf("%s: a search for a location they may not open = %+v, %v, want none", tc.who, s, err)
		}
	}

	// Whoever reads every location is told of no location above anything. A system
	// placed nowhere says nothing, which is how a client tells it from one at a
	// location the reader may not open. The one component in no system is there for its
	// health (#4036), which no dot says.
	raw := c.do(owner, http.MethodGet, "/views/fleet", nil, http.StatusOK)
	if strings.Contains(string(raw), `"above"`) || !strings.Contains(string(raw), `"components":[{"component":"`+ids["spare"]+`","health":"`) || strings.Count(string(raw), ids["mic"]) != 1 {
		t.Errorf("the owner's answer: %s, want the spare with its health and nothing above anything", raw)
	}
	floating := fleetAbove(t, c.do(on("floating-reader", at("system", "floating")), http.MethodGet, "/views/fleet", nil, http.StatusOK))
	if above, ok := floating["systems"][ids["floating"]]; !ok || above != nil {
		t.Errorf("a system placed nowhere: above = %v (present %v), want the system with none", above, ok)
	}
}

// fleetAbove is what each row of a fleet view says is above it, by kind and id.
func fleetAbove(t *testing.T, raw []byte) map[string]map[string][]map[string]any {
	t.Helper()
	type row struct {
		ID        string           `json:"id"`
		Component string           `json:"component"`
		Above     []map[string]any `json:"above"`
	}
	var body struct {
		Locations  []row `json:"locations"`
		Systems    []row `json:"systems"`
		Components []row `json:"components"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode the fleet view: %v", err)
	}
	out := map[string]map[string][]map[string]any{}
	for kind, rows := range map[string][]row{"locations": body.Locations, "systems": body.Systems, "components": body.Components} {
		out[kind] = map[string][]map[string]any{}
		for _, r := range rows {
			out[kind][r.ID+r.Component] = r.Above
		}
	}
	return out
}
