package api_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Every read that says where a thing is names the locations above it, even the
// ones its reader may not open (#4029, ADR-3888): a component's, an alarm's and
// an outpost's. A location they may not open is its name and its label and
// nothing else, and nothing in the answer says what else is in it. The MCP
// tools give the same answers.
func TestEveryReadThatSaysWhereAThingIsNamesTheLocationsAbove(t *testing.T) {
	t.Parallel()
	s := newMCPStack(t)
	c, ctx, dsn := s.c, s.ctx, s.dsn
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	// Every shipped role that reads outposts also reads every location, so the
	// one who reads outposts and no location holds a role of their own.
	if _, err := conn.Exec(ctx, `insert into role (name, official, permissions, inherits) values ('outposts-only', false, '{outpost:read,outpost:update}', '{}')`); err != nil {
		t.Fatalf("role: %v", err)
	}

	ids := map[string]string{}
	create := func(base, name, label string, more map[string]any) {
		t.Helper()
		body := map[string]any{"name": name, "label": label}
		for k, v := range more {
			body[k] = v
		}
		var made struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(c.do(s.owner, http.MethodPost, base, body, http.StatusCreated), &made); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		ids[name] = made.ID
	}
	create("/locations", "hq", "Headquarters", map[string]any{"location_type": "campus"})
	create("/locations", "hq-main", "Main", map[string]any{"location_type": "building", "parent": "hq"})
	create("/locations", "hq-annex", "Secret Annex", map[string]any{"location_type": "building", "parent": "hq"})
	create("/locations", "hq-floor", "Floor 3", map[string]any{"location_type": "floor", "parent": "hq-main"})
	create("/locations", "hq-room", "Room 301", map[string]any{"location_type": "room", "parent": "hq-floor"})
	create("/locations", "hq-vault", "Secret Vault", map[string]any{"location_type": "room", "parent": "hq-floor"})
	create("/systems", "boardroom", "Boardroom AV", map[string]any{"location": "hq-room"})
	create("/systems", "other", "Secret System", map[string]any{"location": "hq-room"})
	device := func(name, label string, more map[string]any) {
		t.Helper()
		body := map[string]any{"product": "generic-device"}
		for k, v := range more {
			body[k] = v
		}
		create("/components", name, label, body)
	}
	device("mic", "Table Mic", map[string]any{"location": "hq-room"})
	device("rack", "Rack", map[string]any{"location": "hq-room"})
	// A module in the rack has no location of its own: it sits where the rack does.
	device("module", "Rack Module", map[string]any{"parent": "rack"})
	// A card in the rack with a location of its own is there, not at the rack.
	device("card", "Rack Card", map[string]any{"parent": "rack", "location": "hq-floor"})
	device("loose", "Loose Mic", map[string]any{"system": "boardroom"})
	// In two systems: the first by name takes its location from a system around it,
	// the second has its own.
	create("/systems", "outer", "Secret Outer", map[string]any{"location": "hq-vault"})
	create("/systems", "a-inner", "Inner", map[string]any{"member_of": "outer"})
	device("shared", "Shared Mic", map[string]any{"system": "a-inner"})
	c.do(s.owner, http.MethodPut, "/systems/boardroom/members/shared", nil, http.StatusNoContent)
	device("spare", "Secret Spare", map[string]any{"location": "hq-vault"})
	for _, name := range []string{"mic", "module", "card", "shared", "loose", "spare"} {
		c.do(s.owner, http.MethodPost, "/components/"+name+"/alarms", map[string]any{"severity": "high", "message": name + " is down"}, http.StatusCreated)
	}
	if _, err := conn.Exec(ctx, `insert into alarm (owner_kind, system_id, severity, message, dedup_key) values ('system', $1::uuid, 'high', 'boardroom is down', 'boardroom')`, ids["boardroom"]); err != nil {
		t.Fatalf("system alarm: %v", err)
	}
	c.do(s.owner, http.MethodPost, "/outposts", map[string]any{"name": "edge", "label": "Edge", "location": "hq-room"}, http.StatusCreated)
	c.do(s.owner, http.MethodPost, "/outposts", map[string]any{"name": "adrift", "label": "Adrift"}, http.StatusCreated)
	c.do(s.owner, http.MethodPost, "/tags", map[string]any{"name": "above-key", "propagates": false}, http.StatusCreated)
	c.do(s.owner, http.MethodPost, "/locations/hq:setTag", map[string]any{"key": "above-key", "value": "hidden-tag"}, http.StatusOK)
	tick(t, ctx, gw)

	ref := func(name, label string) map[string]any { return map[string]any{"name": name, "label": label} }
	open := func(name, label string) map[string]any {
		return map[string]any{"name": name, "label": label, "id": ids[name]}
	}
	closed := []map[string]any{ref("hq", "Headquarters"), ref("hq-main", "Main"), ref("hq-floor", "Floor 3"), ref("hq-room", "Room 301")}
	partway := []map[string]any{ref("hq", "Headquarters"), ref("hq-main", "Main"), open("hq-floor", "Floor 3"), open("hq-room", "Room 301")}
	all := []map[string]any{open("hq", "Headquarters"), open("hq-main", "Main"), open("hq-floor", "Floor 3"), open("hq-room", "Room 301")}
	// The room alone is one this reader may open.
	inRoom := append(closed[:3:3], open("hq-room", "Room 301"))
	inVault := append(closed[:3:3], ref("hq-vault", "Secret Vault"))
	at := func(kind, name string) grant { return grant{role: "viewer", scopeKind: kind, scopeID: ids[name]} }
	// just is a role on the system and on none of the components in it.
	just := func(name string) grant {
		return grant{role: "viewer", scopeKind: "system", scopeID: ids[name], scopeOp: "self"}
	}

	type places map[string][]map[string]any
	for _, tc := range []struct {
		who    string
		grants []grant
		// The rows each read holds, and the locations above each.
		components, alarms, outposts places
		// refused are the locations the reader may not open.
		refused []string
		// The components the fleet view places by itself: in no system the reader
		// sees, at a location that is hidden or not the component's own.
		fleet places
		// outer are the components the reader is told nothing new about.
		outer []string
		// words of a sibling, a type, a tag or a health no answer may hold.
		words bool
		// told are the words among those that name a location above a row.
		told []string
	}{
		{
			who: "one-system", grants: []grant{just("boardroom")},
			components: places{}, alarms: places{"boardroom": closed},
			refused: []string{"hq", "hq-main", "hq-floor", "hq-room", "hq-annex", "hq-vault"}, words: true,
		},
		{
			who: "one-component", grants: []grant{at("component", "mic")},
			components: places{"mic": closed}, alarms: places{"mic": closed},
			refused: []string{"hq", "hq-main", "hq-floor", "hq-room", "hq-annex", "hq-vault"}, words: true,
		},
		{
			// The module has no location of its own: it sits where the rack does.
			who: "a-rack", grants: []grant{at("component", "rack")},
			components: places{"rack": closed, "module": closed, "card": closed[:3]}, alarms: places{"module": closed, "card": closed[:3]},
			fleet:   places{"rack": closed, "module": closed, "card": closed[:3]},
			refused: []string{"hq", "hq-main", "hq-floor", "hq-room"}, words: true,
		},
		{
			// Whoever may open the module is told where it is, and nothing new about
			// the rack (the architect, 2026-12-26).
			who: "a-module", grants: []grant{at("component", "module")},
			components: places{"module": closed}, alarms: places{"module": closed},
			fleet: places{"module": closed}, outer: []string{"rack", "card"},
			refused: []string{"hq", "hq-main", "hq-floor", "hq-room"}, words: true,
		},
		{
			// A location this reader may open carries its id, wherever it was found.
			who: "a-module-and-the-room-alone", grants: []grant{at("component", "module"), {role: "viewer", scopeKind: "location", scopeID: ids["hq-room"], scopeOp: "self"}},
			components: places{"module": inRoom}, alarms: places{"module": inRoom},
			fleet: places{"module": {open("hq-room", "Room 301")}}, outer: []string{"rack", "card"},
			refused: []string{"hq", "hq-main", "hq-floor"}, words: true,
		},
		{
			// The card says its own location on its row and on its alarm alike.
			who: "a-card", grants: []grant{at("component", "card")},
			components: places{"card": closed[:3]}, alarms: places{"card": closed[:3]},
			refused: []string{"hq", "hq-main", "hq-floor", "hq-room"}, words: true,
		},
		{
			// A role on a system reaches the components in it (ADR-4464), and says
			// where each is by the same rule.
			who: "a-system-and-what-is-in-it", grants: []grant{at("system", "boardroom")},
			components: places{"loose": nil, "shared": nil}, alarms: places{"loose": closed, "shared": closed, "boardroom": closed},
			refused: []string{"hq", "hq-main", "hq-floor", "hq-room", "hq-annex", "hq-vault"}, words: true,
		},
		{
			// The first system by name has no location of its own: it is where the
			// system around it is, which this reader may not open (#4030).
			who: "shared-and-its-systems", grants: []grant{at("component", "shared"), just("a-inner"), just("boardroom")},
			components: places{"shared": nil}, alarms: places{"shared": inVault, "boardroom": closed, "a-inner": inVault},
			told:    []string{"Secret Vault", "hq-vault"},
			refused: []string{"hq", "hq-main", "hq-floor", "hq-room", "hq-vault"}, words: true,
		},
		{
			// Placed only through a system this reader may not read.
			who: "loose-alone", grants: []grant{at("component", "loose")},
			components: places{"loose": nil}, alarms: places{"loose": nil}, fleet: places{},
			refused: []string{"hq", "hq-main", "hq-floor", "hq-room"}, words: true,
		},
		{
			who: "loose-and-its-system", grants: []grant{at("component", "loose"), just("boardroom")},
			components: places{"loose": nil}, alarms: places{"loose": closed, "boardroom": closed},
			refused: []string{"hq", "hq-main", "hq-floor", "hq-room"}, words: true,
		},
		{
			// Whoever may read a component's location gets no more on its row than
			// before: the location's own row places it. The card in the rack has a
			// location of its own, outside this one, so it is not theirs.
			who: "partway", grants: []grant{at("location", "hq-room")},
			components: places{"mic": nil, "rack": nil, "module": inRoom, "loose": nil, "shared": nil},
			alarms:     nil,
			refused:    []string{"hq", "hq-main", "hq-floor", "hq-annex", "hq-vault"}, words: true,
		},
		{
			who: "floor", grants: []grant{at("location", "hq-floor")},
			alarms:  places{"mic": partway, "module": partway, "loose": partway, "boardroom": partway, "card": partway[:3], "shared": append(partway[:3:3], open("hq-vault", "Secret Vault")), "a-inner": append(partway[:3:3], open("hq-vault", "Secret Vault")), "spare": append(partway[:3:3], open("hq-vault", "Secret Vault"))},
			refused: []string{"hq", "hq-main", "hq-annex"},
		},
		{
			who: "outposts-only", grants: []grant{{role: "outposts-only", scopeKind: "all"}},
			outposts: places{"edge": closed, "adrift": nil},
			refused:  []string{"hq", "hq-main", "hq-floor", "hq-room", "hq-annex", "hq-vault"}, words: true,
		},
		{
			who: "outposts-and-the-floor", grants: []grant{{role: "outposts-only", scopeKind: "all"}, at("location", "hq-floor")},
			outposts: places{"edge": partway, "adrift": nil},
			refused:  []string{"hq", "hq-main", "hq-annex"},
		},
		{
			who: "an-owner", grants: []grant{{role: "owner", scopeKind: "all"}},
			alarms:   places{"mic": all, "module": all, "loose": all, "boardroom": all, "card": all[:3], "shared": append(all[:3:3], open("hq-vault", "Secret Vault")), "a-inner": append(all[:3:3], open("hq-vault", "Secret Vault")), "spare": append(all[:3:3], open("hq-vault", "Secret Vault"))},
			outposts: places{"edge": all, "adrift": nil},
			fleet:    places{"module": {open("hq-room", "Room 301")}},
		},
	} {
		t.Run(tc.who, func(t *testing.T) {
			tok := userWithGrants(t, ctx, dsn, tc.who, tc.grants)
			cs := s.session(t, tok, tc.who)
			check := func(what string, raw []byte, list string, want places) {
				t.Helper()
				got := rowsAbove(t, raw, list)
				if len(got) != len(want) {
					t.Errorf("%s: rows %v, want %v", what, got, want)
				}
				for name, above := range want {
					row, ok := got[name]
					if !ok || !reflect.DeepEqual(row.Above, above) {
						t.Errorf("%s: above %s = %v (present %v), want %v", what, name, row.Above, ok, above)
					}
					if above == nil && (row.LocationID != "" || row.LocationPath != "") && list == "alarms" {
						t.Errorf("%s: %s says its location is %q %q, want none", what, name, row.LocationID, row.LocationPath)
					}
					// The older fields keep their rule: an id, a name or a path of names
					// for a location the reader may open.
					mayOpen := above != nil && above[len(above)-1]["id"] != nil
					if inherited := list != "alarms" && name == "module"; row.LocationInherited != inherited {
						t.Errorf("%s: %s location_inherited = %v, want %v", what, name, row.LocationInherited, inherited)
					} else if inherited {
						// location and location_id stay the component's own.
						mayOpen = false
						if row.Location != "" {
							t.Errorf("%s: %s says %q is its own location", what, name, row.Location)
						}
					}
					if above != nil && (row.LocationID != "") != (mayOpen) {
						t.Errorf("%s: %s location_id = %q, want one only where the reader may open it", what, name, row.LocationID)
					}
				}
				for _, name := range tc.refused {
					if strings.Contains(string(raw), ids[name]) {
						t.Errorf("%s: the answer holds the id of %s, which its reader may not open: %s", what, name, raw)
					}
				}
				for _, name := range tc.outer {
					if strings.Contains(string(raw), ids[name]) {
						t.Errorf("%s: the answer holds the id of %s, a component its reader may not open: %s", what, name, raw)
					}
				}
				if tc.words {
					said := string(raw)
					for _, name := range tc.told {
						said = strings.ReplaceAll(said, name, "")
					}
					for _, word := range []string{"Secret", "hq-annex", "hq-vault", "campus", "building", "hidden-tag", "above-key", `"health"`, "location_type"} {
						if strings.Contains(said, word) {
							t.Errorf("%s: the answer says %q, a fact of a location its reader may not open: %s", what, word, raw)
						}
					}
				}
			}
			tool := func(name string, args map[string]any) []byte {
				t.Helper()
				res, text := callTool(t, cs, name, args)
				if res.IsError {
					t.Fatalf("%s: %s", name, text)
				}
				return []byte(text)
			}
			if tc.components != nil {
				if len(tc.components) > 0 {
					check("GET /components", c.do(tok, http.MethodGet, "/components", nil, http.StatusOK), "components", tc.components)
					check("list-components", tool("list-components", nil), "components", tc.components)
				}
				for name, above := range tc.components {
					check("GET /components/"+name, c.do(tok, http.MethodGet, "/components/"+name, nil, http.StatusOK), "", places{name: above})
					check("get-component "+name, tool("get-component", map[string]any{"name": name}), "", places{name: above})
				}
			}
			if tc.fleet != nil {
				checkFleet(t, c.do(tok, http.MethodGet, "/views/fleet", nil, http.StatusOK), ids, tc.fleet, append(tc.outer, tc.refused...))
			}
			if tc.alarms != nil {
				check("GET /alarms", c.do(tok, http.MethodGet, "/alarms", nil, http.StatusOK), "alarms", tc.alarms)
				check("list-alarms", tool("list-alarms", nil), "alarms", tc.alarms)
			}
			if tc.outposts != nil {
				check("GET /outposts", c.do(tok, http.MethodGet, "/outposts", nil, http.StatusOK), "outposts", tc.outposts)
				check("list-outposts", tool("list-outposts", nil), "outposts", tc.outposts)
				edge := places{"edge": tc.outposts["edge"]}
				check("GET /outposts/edge", c.do(tok, http.MethodGet, "/outposts/edge", nil, http.StatusOK), "", edge)
				check("get-outpost", tool("get-outpost", map[string]any{"name": "edge"}), "", edge)
				check("PATCH /outposts/edge", c.do(tok, http.MethodPatch, "/outposts/edge", map[string]any{"description": "moved"}, http.StatusOK), "", edge)
			}
			for _, name := range tc.refused {
				for _, by := range []string{name, ids[name]} {
					if st, body := c.send(tok, http.MethodGet, "/locations/"+by, nil); st != http.StatusNotFound && st != http.StatusForbidden {
						t.Errorf("GET /locations/%s = %d %s, want it refused", by, st, body)
					}
				}
			}
		})
	}

	// An owner's component list grows by the one row whose own fields do not say
	// where it is.
	for name, row := range rowsAbove(t, c.do(s.owner, http.MethodGet, "/components", nil, http.StatusOK), "components") {
		if want := name == "module"; (row.Above != nil) != want || row.LocationInherited != want {
			t.Errorf("the owner's row of %s = %+v, want the locations above it: %v", name, row, want)
		}
	}
}

// checkFleet reads the components the fleet view places by itself. A location
// its reader may open is the uuid, any other the run of names above it.
func checkFleet(t *testing.T, raw []byte, ids map[string]string, want map[string][]map[string]any, hidden []string) {
	t.Helper()
	var view struct {
		Components []struct {
			Component         string           `json:"component"`
			Location          string           `json:"location"`
			LocationInherited bool             `json:"location_inherited"`
			Above             []map[string]any `json:"above"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &view); err != nil {
		t.Fatalf("decode the fleet view: %v: %s", err, raw)
	}
	if len(view.Components) != len(want) {
		t.Errorf("fleet view places %+v, want %v", view.Components, want)
	}
	for name, above := range want {
		found := false
		for _, got := range view.Components {
			if got.Component != ids[name] {
				continue
			}
			found = true
			location, _ := above[len(above)-1]["id"].(string)
			if location != "" {
				above = nil
			}
			if got.Location != location || !reflect.DeepEqual(got.Above, above) || got.LocationInherited != (name == "module") {
				t.Errorf("fleet view: %s = %+v, want location %q above %v", name, got, location, above)
			}
		}
		if !found {
			t.Errorf("fleet view does not place %s: %s", name, raw)
		}
	}
	for _, name := range hidden {
		if strings.Contains(string(raw), ids[name]) {
			t.Errorf("the fleet view holds the id of %s, which its reader may not open: %s", name, raw)
		}
	}
}

type placedRow struct {
	Name              string           `json:"name"`
	ComponentName     string           `json:"component"`
	SystemName        string           `json:"system"`
	Location          string           `json:"location"`
	LocationID        string           `json:"location_id"`
	LocationInherited bool             `json:"location_inherited"`
	LocationPath      string           `json:"location_path"`
	Above             []map[string]any `json:"above"`
}

// rowsAbove is what each row of an answer says is above it, by the name of the
// row, or by the name of the component or the system an alarm is on. list is the
// key the rows sit under, or empty for an answer that is one row.
func rowsAbove(t *testing.T, raw []byte, list string) map[string]placedRow {
	t.Helper()
	var rows []placedRow
	if list == "" {
		rows = make([]placedRow, 1)
		if err := json.Unmarshal(raw, &rows[0]); err != nil {
			t.Fatalf("decode a row: %v: %s", err, raw)
		}
	} else {
		var body map[string]json.RawMessage
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatalf("decode %s: %v: %s", list, err, raw)
		}
		if err := json.Unmarshal(body[list], &rows); err != nil {
			t.Fatalf("decode %s: %v: %s", list, err, raw)
		}
	}
	out := map[string]placedRow{}
	for _, r := range rows {
		name := r.Name
		if name == "" {
			name = r.ComponentName
		}
		if name == "" {
			name = r.SystemName
		}
		out[name] = r
	}
	return out
}
