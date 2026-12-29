package api_test

import (
	"net/http"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestStartingAnImpersonationTakesOneFleetWideGrant holds both modes to a grant
// that carries user:impersonate over the whole fleet: every shipped role at each
// reach, and people whose fleet-wide grant is another role. A person without one
// gets one answer, whoever they name and whether or not that user exists.
func TestStartingAnImpersonationTakesOneFleetWideGrant(t *testing.T) {
	t.Parallel()
	f, dana := newPeopleReads(t)
	hq := f.locationID("hq")
	all := scope.Set{All: true}
	panel, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "panel-hq"}, all, all, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	adminTok := userWithGrants(t, f.ctx, f.dsn, "target-admin", []grant{{role: "admin", scopeKind: "all"}})
	ownerID, adminID := meID(t, f.c, f.owner), meID(t, f.c, adminTok)
	const nobody = "00000000-0000-4000-8000-000000000001"

	start := func(who string, grants []grant, allowed bool) {
		t.Helper()
		tok := userWithGrants(t, f.ctx, f.dsn, "imp-"+who, grants)
		for _, mode := range []string{"view_as", "act_as"} {
			var refusal string
			for _, c := range []struct {
				ref  string
				want int
			}{
				{dana, http.StatusCreated}, {"dana", http.StatusCreated}, {adminID, http.StatusCreated},
				{ownerID, http.StatusForbidden},
				{nobody, http.StatusNotFound}, {"nobody-here", http.StatusNotFound},
			} {
				want := c.want
				if !allowed {
					want = http.StatusForbidden
				}
				got, raw := f.c.send(tok, http.MethodPost, "/users/"+c.ref+":impersonate", map[string]any{"mode": mode})
				if got != want {
					t.Errorf("%s: %s %s = %d, want %d", who, mode, c.ref, got, want)
					continue
				}
				if allowed {
					continue
				}
				if refusal == "" {
					refusal = string(raw)
				} else if string(raw) != refusal {
					t.Errorf("%s: %s %s answered %s, want the one refusal %s", who, mode, c.ref, raw, refusal)
				}
			}
		}
	}
	for _, role := range []string{"guest", "viewer", "operator", "deploy", "admin", "owner"} {
		start(role+"-everywhere", []grant{{role: role, scopeKind: "all"}}, role == "admin" || role == "owner")
		if role == "owner" {
			continue // an owner grant is always the whole install
		}
		start(role+"-location", []grant{{role: role, scopeKind: "location", scopeID: hq}}, false)
		start(role+"-component", []grant{{role: role, scopeKind: "component", scopeID: panel.ID}}, false)
	}
	for _, role := range []string{"viewer", "operator", "deploy"} {
		start(role+"-everywhere-admin-location", []grant{{role: role, scopeKind: "all"}, {role: "admin", scopeKind: "location", scopeID: hq}}, false)
		start(role+"-everywhere-admin-component", []grant{{role: role, scopeKind: "all"}, {role: "admin", scopeKind: "component", scopeID: panel.ID}}, false)
	}
}
