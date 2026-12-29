package api_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A platform binding applies a system event rule to every system (#4250), so
// creating, changing or removing one takes rule:update from a grant over
// everything, beside system:update. A refused person writes nothing, down to
// the audit trail, and the console's view of the bindings offers them nothing
// there. A binding to one system asks for no more than it did.
func TestAPlatformBindingTakesTheRightToEditRules(t *testing.T) {
	t.Parallel()
	f := newStaffingFixture(t)
	// Makes rules everywhere, but may not change one. In place before the first
	// request, when the server reads the roles.
	insertRole(t, f.ctx, f.dsn, "rule-maker", []string{"*:read", "rule:create", "system:update"})
	all := scope.Set{All: true}
	loc, err := f.gw.CreateLocation(f.ctx, "", storage.LocationSpec{Name: "wide-site", LocationType: "campus"}, all, all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: "wide-room"}, all, all, all); err != nil {
		t.Fatal(err)
	}
	// Bound at the platform already, for the changes and removals to aim at.
	const held, free = "/system-event-rules/local/wide-held/bindings", "/system-event-rules/local/wide-free/bindings"
	rule := func(name string) map[string]any {
		return map[string]any{"name": name, "fire_criteria": map[string]any{"expr": `any(members, .alarm_effect == "outage")`}, "fire_event_type": "rule-fired"}
	}
	for _, name := range []string{"wide-held", "wide-free"} {
		f.c.do(f.owner, http.MethodPost, "/system-event-rules", rule(name), http.StatusCreated)
	}
	f.c.do(f.owner, http.MethodPost, held, map[string]any{"platform": true}, http.StatusCreated)

	everything := func(role string) grantSpec { return grantSpec{role: role, scopeKind: "all"} }
	bound := rule("wide-made")
	bound["platform"] = true
	type write struct {
		method, path string
		body         any
		ok           int
	}
	// In an order an allowed person can run: the last leaves things as they were.
	bindings := []write{
		{http.MethodPost, free, map[string]any{"platform": true}, http.StatusCreated},
		{http.MethodPatch, held + "/platform", map[string]any{"enabled": false}, http.StatusOK},
		{http.MethodDelete, free + "/platform", nil, http.StatusNoContent},
	}
	for _, p := range []struct {
		name    string
		grants  []grantSpec
		writes  []write
		allowed bool
	}{
		{"deploy over everything", []grantSpec{everything("deploy")}, bindings, false},
		{"rule:update over one location only", []grantSpec{everything("deploy"), {role: "admin", scopeKind: "location", scopeID: loc.ID}}, bindings, false},
		{"a new rule bound at the platform", []grantSpec{everything("rule-maker")}, []write{{http.MethodPost, "/system-event-rules", bound, http.StatusCreated}}, false},
		{"admin over everything", []grantSpec{everything("admin")}, bindings, true},
	} {
		tok := setupScopedUser(t, f.ctx, f.dsn, p.name, p.grants...)
		for _, w := range p.writes {
			// The removal aims at a binding that is there for whoever may not make one.
			path := w.path
			if !p.allowed && w.method == http.MethodDelete {
				path = held + "/platform"
			}
			if p.allowed {
				f.c.do(tok, w.method, path, w.body, w.ok)
				continue
			}
			before := tableDigests(t, f.ctx, f.dsn)
			code, out := f.c.send(tok, w.method, path, w.body)
			if code != http.StatusForbidden || !strings.Contains(string(out), "rule:update from a grant over the whole install") {
				t.Errorf("%s: %s %s = %d %s, want a 403 naming rule:update", p.name, w.method, path, code, out)
			}
			for table, sum := range tableDigests(t, f.ctx, f.dsn) {
				if sum != before[table] {
					t.Errorf("%s: a refused %s %s changed %s", p.name, w.method, path, table)
				}
			}
		}

		// The view offers what the writes take.
		var view struct {
			Bindings []struct {
				Actions []string `json:"actions"`
			} `json:"bindings"`
		}
		if err := json.Unmarshal(f.c.do(tok, http.MethodGet, "/views"+held, nil, http.StatusOK), &view); err != nil {
			t.Fatal(err)
		}
		want := []string{}
		if p.allowed {
			want = []string{"update", "delete"}
		}
		if len(view.Bindings) != 1 || !slices.Equal(view.Bindings[0].Actions, want) {
			t.Errorf("%s: the view offers %+v on the platform binding, want one binding with %v", p.name, view.Bindings, want)
		}
	}

	// One system is as it was: system:update binds, changes and removes there.
	deployer := setupScopedUser(t, f.ctx, f.dsn, "one-system", everything("deploy"))
	f.c.do(deployer, http.MethodPost, free, map[string]any{"system": "wide-room"}, http.StatusCreated)
	f.c.do(deployer, http.MethodPatch, free+"/system:wide-room", map[string]any{"enabled": false}, http.StatusOK)
	f.c.do(deployer, http.MethodDelete, free+"/system:wide-room", nil, http.StatusNoContent)
}
