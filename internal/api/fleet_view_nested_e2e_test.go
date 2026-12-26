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

// A system with no location of its own, inside another system, is where the
// nearest system above it with a location is (#4030). The answer says the
// location is not its own, and a reader given only the inner system learns the
// names of the places above and nothing else.
func TestTheFleetViewPlacesASystemInsideAnother(t *testing.T) {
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
		body := map[string]any{"name": name, "label": label}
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
	create("/locations", "hq", "Headquarters", map[string]any{"location_type": "campus"})
	create("/locations", "hq-main", "Main", map[string]any{"location_type": "building", "parent": "hq"})
	create("/locations", "hq-annex", "Secret Annex", map[string]any{"location_type": "building", "parent": "hq"})
	// hall is placed; stage sits in it and lights in stage, neither with a
	// location of its own. moved sits in hall too, with its own location.
	create("/systems", "hall", "Hidden Hall", map[string]any{"location": "hq-main"})
	create("/systems", "stage", "Stage AV", map[string]any{"parent": "hall"})
	create("/systems", "lights", "Stage Lights", map[string]any{"parent": "stage"})
	create("/systems", "moved", "Moved AV", map[string]any{"parent": "hall", "location": "hq-annex"})
	// drifting is placed nowhere, and so is what sits in it.
	create("/systems", "drifting", "Hidden Drifting", nil)
	create("/systems", "raft", "Raft AV", map[string]any{"parent": "drifting"})
	create("/components", "mic", "Stage Mic", map[string]any{"product": "generic-device", "system": "stage"})
	create("/components", "amp", "Hidden Amp", map[string]any{"product": "generic-device", "system": "hall"})
	c.do(owner, http.MethodPost, "/tags", map[string]any{"name": "place-key"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/locations/hq:setTag", map[string]any{"key": "place-key", "value": "secret-tag"}, http.StatusOK)
	c.do(owner, http.MethodPost, "/components/amp/alarms", map[string]any{"severity": "high", "message": "Hidden alarm"}, http.StatusCreated)
	tick(t, ctx, gw)

	type row = map[string]any
	read := func(tok string) (raw string, systems map[string]row) {
		t.Helper()
		b := c.do(tok, http.MethodGet, "/views/fleet", nil, http.StatusOK)
		var body struct {
			Systems []row `json:"systems"`
		}
		if err := json.Unmarshal(b, &body); err != nil {
			t.Fatalf("decode the fleet view: %v", err)
		}
		systems = map[string]row{}
		for _, s := range body.Systems {
			systems[s["name"].(string)] = s
		}
		return string(b), systems
	}
	places := func(names ...[2]string) []any {
		out := []any{}
		for _, n := range names {
			out = append(out, row{"name": n[0], "label": n[1]})
		}
		return out
	}
	hq, hqMain := [2]string{"hq", "Headquarters"}, [2]string{"hq-main", "Main"}
	holds := func(s row, component string) bool {
		dots, _ := s["dots"].([]any)
		for _, d := range dots {
			if d.(row)["component"] == ids[component] {
				return true
			}
		}
		return false
	}

	// Whoever reads everything gets a location on each, and no other field.
	raw, all := read(owner)
	for name, want := range map[string]struct {
		location  any
		inherited any
	}{
		"hall":     {location: ids["hq-main"]},
		"stage":    {location: ids["hq-main"], inherited: true},
		"lights":   {location: ids["hq-main"], inherited: true},
		"moved":    {location: ids["hq-annex"]},
		"drifting": {},
		"raft":     {},
	} {
		if s := all[name]; s["location"] != want.location || s["location_inherited"] != want.inherited {
			t.Errorf("the owner's %s: location %v, inherited %v, want %v, %v", name, s["location"], s["location_inherited"], want.location, want.inherited)
		}
	}
	if !holds(all["stage"], "mic") {
		t.Errorf("stage's own component is not beneath it: %v", all["stage"])
	}
	if strings.Contains(raw, `"above"`) || strings.Contains(raw, `"components"`) {
		t.Errorf("the owner's answer grew: %s", raw)
	}

	for _, tc := range []struct {
		name  string
		above any
	}{
		{"stage", places(hq, hqMain)},
		{"lights", places(hq, hqMain)},
		{"raft", nil},
	} {
		self := grant{role: "viewer", scopeKind: "system", scopeID: ids[tc.name], scopeOp: "self"}
		grants := []grant{self}
		if tc.name == "stage" {
			grants = append(grants, grant{role: "viewer", scopeKind: "component", scopeID: ids["mic"]})
		}
		tok := userWithGrants(t, ctx, dsn, tc.name+"-reader", grants)
		raw, got := read(tok)
		s := got[tc.name]
		if len(got) != 1 || s == nil {
			t.Fatalf("%s: systems = %v, want it alone", tc.name, got)
		}
		if !reflect.DeepEqual(s["above"], tc.above) {
			t.Errorf("%s: above = %v, want %v", tc.name, s["above"], tc.above)
		}
		if s["location"] != nil {
			t.Errorf("%s: location = %v, the id of one its reader may not open", tc.name, s["location"])
		}
		// The whole row, so a field added later has to be weighed here.
		allowed := map[string]bool{"id": true, "name": true, "label": true, "health": true, "dots": true, "above": tc.above != nil, "location_inherited": tc.above != nil}
		for k := range s {
			if !allowed[k] {
				t.Errorf("%s: the row says %s = %v", tc.name, k, s[k])
			}
		}
		if tc.name == "stage" && (!holds(s, "mic") || strings.Contains(raw, `"components"`)) {
			t.Errorf("stage's component is not beneath it alone: %s", raw)
		}
		// Nothing of any other row, in the whole answer: no id, and no word of the
		// outer system, a neighbor or a tag.
		for name, id := range ids {
			if name != tc.name && name != "mic" && strings.Contains(raw, id) {
				t.Errorf("%s: the answer holds the id of %s: %s", tc.name, name, raw)
			}
		}
		for _, word := range []string{"Hidden", "Secret", "secret", "hall", "drifting", "outage", "campus", "building", "Moved"} {
			if strings.Contains(raw, word) {
				t.Errorf("%s: the answer says %q: %s", tc.name, word, raw)
			}
		}
		for _, at := range []string{"/locations/hq-main", "/locations/" + ids["hq-main"], "/systems/hall", "/systems/" + ids["hall"]} {
			if st, body := c.send(tok, http.MethodGet, at, nil); st != http.StatusNotFound {
				t.Errorf("%s: GET %s = %d %s, want 404", tc.name, at, st, body)
			}
		}
		t.Logf("%s: %s", tc.name, raw)
	}

	// The stored location is the system's own, so its own read still has none.
	var stage row
	if err := json.Unmarshal(c.do(owner, http.MethodGet, "/systems/stage", nil, http.StatusOK), &stage); err != nil || stage["location_id"] != nil || stage["location"] != nil {
		t.Errorf("stage's own read has a location: %v, %v", stage["location"], err)
	}
}
